package runtime

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	hconfig "LunarSubsystem/SelenodeRuntime/config"
)

// kvSnapshotArchs 已实现「前缀复用 + 跨标识/跨卸载快照」的模型架构。
//
// 这份名单是 kv_agent_switch / kv_model_switch 两个基准子用例的隐含前提：
// 它们断言 default_reasoning 在换标识、换模型之后仍能拿到 cached 命中。
// 新接入的架构只有在 C++ 侧实现并验证了快照能力后才允许出现在这里；
// 反过来，任何「把主模型换成未实现快照的架构」的配置改动都会在这里被拦下，
// 而不是等到整片基准用例报一个看不出原因的 cached=0。
//
// qwen4exp 是混合循环（Gated DeltaNet）+ 全注意力 + QSA 池表的架构：循环状态是
// 「到某位置为止的摘要」而非按位置可截断的 KV，因此它的复用条件是「状态覆盖的
// token 序列整体是请求前缀」，检查点在 prefill 末尾抓取（见 qwen4exp.cpp
// capture_state / restore_state）。
var kvSnapshotArchs = map[string]bool{
	"qwen3":   true,
	"qwen3vl": true,
	"qwen35":  true,
	// 部署中的 Priori-Routing 单文件其 llm 分区沿用 minilunar-gram-lora 架构标识，
	// 与 qwen35 共用同一文本主干与快照实现。
	"minilunar-gram-lora": true,
	"gemma4":              true,
	"qwen4exp":            true,
}

// kvCacheAssertedModels 基准与联调用例断言 cached 命中的模型 id。
//
// 只有这些条目的架构必须支持快照：yaml 里并列存在的候选档（例如换卡测试用的
// 大模型档案）可以不具备快照能力，只要它们没有被当成断言对象。
var kvCacheAssertedModels = []string{"default_reasoning", "default_reasoning"}

// TestGpuGenerateModelsSupportKVCache 守住被断言模型的快照能力。
//
// 基准的 kv_agent_switch / kv_model_switch 与联调的 kv_prefix_cache /
// kv_survives_unload 都断言这些用途命中 cached，因此其绑定的物理模型架构必须在
// 白名单里；把 mapping 里的主模型换成没有快照实现的架构，会在这里当场失败。
func TestGpuGenerateModelsSupportKVCache(t *testing.T) {
	root := repoRoot(t)
	modelsPath := filepath.Join(root, "local_data/config/models.yaml")
	file, err := hconfig.Load(modelsPath)
	if err != nil {
		t.Skipf("跳过：读不到模型配置（%v）", err)
	}
	byRole := make(map[string]hconfig.Model, len(file.Models))
	for _, m := range file.ActiveModels() {
		byRole[m.ID] = m
	}
	checked := 0
	for _, id := range kvCacheAssertedModels {
		m, ok := byRole[id]
		if !ok {
			continue
		}
		modelPath := m.Model
		if !filepath.IsAbs(modelPath) {
			modelPath = filepath.Join(root, filepath.FromSlash(modelPath))
		}
		if _, statErr := os.Stat(modelPath); statErr != nil {
			t.Logf("%s: 模型文件不可用，跳过架构检查（%v）", m.ID, statErr)
			continue
		}
		arch, archErr := ggufArchitecture(modelPath)
		if archErr != nil {
			t.Fatalf("%s: 读取 GGUF 架构失败: %v", m.ID, archErr)
		}
		supported, known := kvSnapshotArchs[arch]
		if !known {
			t.Fatalf("%s: 未登记的模型架构 %q；新增架构需先在 C++ 侧实现 KV 快照并把结果登记到 kvSnapshotArchs", m.ID, arch)
		}
		if !supported {
			t.Fatalf("%s: 实际加载的架构是 %q（mapping → %s），它未实现 KV 前缀复用/快照，"+
				"而基准与联调用例会断言它命中 cached。\n"+
				"请先为 %s 补齐快照实现（参考 qwen4exp 的 capture_state/restore_state），"+
				"不要把模型从映射表里剔除。",
				m.ID, arch, m.Base, arch)
		}
		checked++
	}
	if checked == 0 {
		t.Skip("跳过：没有可检查的被断言模型文件")
	}
}

// ggufArchitecture 从 GGUF 文件头读出 general.architecture。
//
// 只解析元数据区（不读张量），文件句柄在前几个 KB 内就能拿到架构名。
func ggufArchitecture(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return "", err
	}
	if string(magic[:]) != "GGUF" {
		return "", fmt.Errorf("不是 GGUF 文件: %q", string(magic[:]))
	}
	var version uint32
	if err := binary.Read(f, binary.LittleEndian, &version); err != nil {
		return "", err
	}
	if version < 2 {
		return "", fmt.Errorf("不支持的 GGUF 版本: %d", version)
	}
	var nTensors, nKV uint64
	if err := binary.Read(f, binary.LittleEndian, &nTensors); err != nil {
		return "", err
	}
	if err := binary.Read(f, binary.LittleEndian, &nKV); err != nil {
		return "", err
	}
	for i := uint64(0); i < nKV; i++ {
		key, err := ggufString(f)
		if err != nil {
			return "", err
		}
		var valueType uint32
		if err := binary.Read(f, binary.LittleEndian, &valueType); err != nil {
			return "", err
		}
		if key == "general.architecture" {
			if valueType != ggufTypeString {
				return "", fmt.Errorf("general.architecture 类型异常: %d", valueType)
			}
			return ggufString(f)
		}
		if err := ggufSkipValue(f, valueType); err != nil {
			return "", err
		}
	}
	return "", errors.New("元数据里没有 general.architecture")
}

const (
	ggufTypeUint8   = 0
	ggufTypeInt8    = 1
	ggufTypeUint16  = 2
	ggufTypeInt16   = 3
	ggufTypeUint32  = 4
	ggufTypeInt32   = 5
	ggufTypeFloat32 = 6
	ggufTypeBool    = 7
	ggufTypeString  = 8
	ggufTypeArray   = 9
	ggufTypeUint64  = 10
	ggufTypeInt64   = 11
	ggufTypeFloat64 = 12
)

// ggufFixedSizes GGUF 标量类型 → 字节数。
var ggufFixedSizes = map[uint32]int64{
	ggufTypeUint8:   1,
	ggufTypeInt8:    1,
	ggufTypeUint16:  2,
	ggufTypeInt16:   2,
	ggufTypeUint32:  4,
	ggufTypeInt32:   4,
	ggufTypeFloat32: 4,
	ggufTypeBool:    1,
	ggufTypeUint64:  8,
	ggufTypeInt64:   8,
	ggufTypeFloat64: 8,
}

func ggufString(f *os.File) (string, error) {
	var n uint64
	if err := binary.Read(f, binary.LittleEndian, &n); err != nil {
		return "", err
	}
	if n > 1<<20 {
		return "", fmt.Errorf("字符串长度异常: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(f, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func ggufSkipValue(f *os.File, valueType uint32) error {
	if size, ok := ggufFixedSizes[valueType]; ok {
		_, err := f.Seek(size, io.SeekCurrent)
		return err
	}
	switch valueType {
	case ggufTypeString:
		_, err := ggufString(f)
		return err
	case ggufTypeArray:
		var elemType uint32
		if err := binary.Read(f, binary.LittleEndian, &elemType); err != nil {
			return err
		}
		var count uint64
		if err := binary.Read(f, binary.LittleEndian, &count); err != nil {
			return err
		}
		if size, ok := ggufFixedSizes[elemType]; ok {
			_, err := f.Seek(size*int64(count), io.SeekCurrent)
			return err
		}
		for i := uint64(0); i < count; i++ {
			if err := ggufSkipValue(f, elemType); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("未知的 GGUF 值类型: %d", valueType)
	}
}
