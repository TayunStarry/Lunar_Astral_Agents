// priori-gguf-pack 打包 Lunar-QuadCore（PR11，0.8B）专用工具 GGUF 单文件。
//
// 输入：PR11 打包清单 JSON（九个标准模块分区与各自源文件、模块元数据）
// 输出：标准 GGUF v3 单文件；元数据统一为 priori.module.<id>.* 命名空间，
//
//	每个模块的 KV / 张量名加 `<module>.` 前缀，张量字节原样流式复制，
//	仅重算 64 字节对齐偏移，不做量化或格式转换。
//	PR11 只接受 format_version=3；四核心能力 asr/embed/reverse/spleeter；
//	无 adapter.abstract、无 soft-token adapter.reverse、无自动路由与 Engram。
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"LunarSubsystem/SelenodeRuntime/priorirouting"
)

const (
	ggufMagic      = "GGUF"
	ggufVersion    = 3
	ggufAlignment  = 64
	formatVersion  = 3
	packerVersion  = "quadcore-gguf-pack/1"
	variantName    = "PR11"
	modelVersion   = "11"
	defaultModelID = "lunar-quadcore-0.8b"
	ggufTypeU8     = 0
	ggufTypeI8     = 1
	ggufTypeU16    = 2
	ggufTypeI16    = 3
	ggufTypeU32    = 4
	ggufTypeI32    = 5
	ggufTypeF32    = 6
	ggufTypeBool   = 7
	ggufTypeString = 8
	ggufTypeArray  = 9
	ggufTypeU64    = 10
	ggufTypeI64    = 11
	ggufTypeF64    = 12
)

var scalarSize = map[uint32]uint64{
	ggufTypeU8: 1, ggufTypeI8: 1,
	ggufTypeU16: 2, ggufTypeI16: 2,
	ggufTypeU32: 4, ggufTypeI32: 4, ggufTypeF32: 4,
	ggufTypeBool: 1,
	ggufTypeU64:  8, ggufTypeI64: 8, ggufTypeF64: 8,
}

type typeInfo struct {
	blockSize uint64
	typeSize  uint64
}

// ggml 量化类型表：仅用于计算原始张量字节长度，不改变任何字节内容。
var ggmlTypes = map[uint32]typeInfo{
	0:  {1, 4},     // F32
	1:  {1, 2},     // F16
	2:  {32, 18},   // Q4_0
	3:  {32, 20},   // Q4_1
	6:  {32, 22},   // Q5_0
	7:  {32, 24},   // Q5_1
	8:  {32, 34},   // Q8_0
	9:  {32, 36},   // Q8_1
	10: {256, 84},  // Q2_K
	11: {256, 110}, // Q3_K
	12: {256, 144}, // Q4_K
	13: {256, 176}, // Q5_K
	14: {256, 210}, // Q6_K
	15: {256, 292}, // Q8_K
	16: {256, 66},  // IQ2_XXS
	17: {256, 74},  // IQ2_XS
	18: {256, 98},  // IQ3_XXS
	19: {256, 50},  // IQ1_S
	20: {32, 18},   // IQ4_NL
	21: {256, 110}, // IQ3_S
	22: {256, 82},  // IQ2_S
	23: {256, 136}, // IQ4_XS
	24: {1, 1},     // I8
	25: {1, 2},     // I16
	26: {1, 4},     // I32
	27: {1, 8},     // I64
	28: {1, 8},     // F64
	29: {256, 56},  // IQ1_M
	30: {1, 2},     // BF16
}

// manifestModule PR11 标准模块清单项：模块 ID 唯一决定类别、角色与打包校验规则。
type manifestModule struct {
	Module string `json:"module"`
	Source string `json:"source"`
}

// manifestModuleMeta 模块元数据：版本、功能说明、依赖模块列表。
type manifestModuleMeta struct {
	Version      string   `json:"version"`
	Description  string   `json:"description"`
	Dependencies []string `json:"dependencies"`
}

// standardModule PR11 标准模块定义（与 priorirouting.StandardModules 一一对应）。
type standardModule struct {
	ID       string
	Kind     string // backbone|perception|bridge|adapter|embed|reverse|tool
	Role     string // adapter: asr；embed: text/image；reverse: concept
	Source   string // 源文件校验类型：llm|vision_mmproj|audio_mmproj|audio_bridge|lora|embed_residual_text|embed_residual_image|reverse_concept|spleeter
	Contract string
}

var standardModules = []standardModule{
	{ID: "core", Kind: "backbone", Source: "llm", Contract: "llm.qwen35"},
	{ID: "vision", Kind: "perception", Source: "vision_mmproj", Contract: "clip.vision"},
	{ID: "audio", Kind: "perception", Source: "audio_mmproj", Contract: "clip.audio"},
	{ID: "bridge.audio", Kind: "bridge", Source: "audio_bridge", Contract: "audio_adapter.linear"},
	{ID: "adapter.asr", Kind: "adapter", Role: "asr", Source: "lora", Contract: "lora.qwen35"},
	{ID: "embed.text", Kind: "embed", Role: "text", Source: "embed_residual_text", Contract: "embed.residual"},
	{ID: "embed.image", Kind: "embed", Role: "image", Source: "embed_residual_image", Contract: "embed.residual"},
	{ID: "reverse.concept", Kind: "reverse", Role: "concept", Source: "reverse_concept", Contract: "reverse.concept"},
	{ID: "tool.spleeter", Kind: "tool", Source: "spleeter", Contract: "spleeter.v1"},
}

func standardModuleOf(id string) (standardModule, bool) {
	for _, m := range standardModules {
		if m.ID == id {
			return m, true
		}
	}
	return standardModule{}, false
}

// capabilitySpec PR11 能力目录声明：模块组合与专项适配器。
// 直接从运行时 priorirouting 包派生，保证 GGUF 元数据与运行时能力表只有一份事实来源。
type capabilitySpec struct {
	Type       string
	Modules    []string
	Adapter    string // 适配器角色（对应 adapter.<role>），空表示无适配器
	Preprocess string
}

var capabilitySpecs = buildCapabilitySpecs()

func buildCapabilitySpecs() []capabilitySpec {
	caps := priorirouting.Capabilities()
	out := make([]capabilitySpec, 0, len(caps))
	for _, capability := range caps {
		spec, ok := priorirouting.CapabilitySpecOf(capability)
		if !ok {
			panic("priorirouting 缺少能力定义: " + string(capability))
		}
		cs := capabilitySpec{
			Type:    string(capability),
			Modules: make([]string, 0, len(spec.Modules)),
		}
		for _, m := range spec.Modules {
			cs.Modules = append(cs.Modules, string(m))
		}
		cs.Adapter = spec.LoRAKey
		if len(spec.Preprocess) > 0 {
			cs.Preprocess = strings.Join(spec.Preprocess, ",")
		}
		out = append(out, cs)
	}
	return out
}

// validatePackerCatalogs 确保打包器的标准模块表与运行时标准模块表逐项一致。
func validatePackerCatalogs() error {
	runtimeModules := priorirouting.StandardModules
	if len(runtimeModules) != len(standardModules) {
		return fmt.Errorf("打包器标准模块数量 %d 与运行时 %d 不一致", len(standardModules), len(runtimeModules))
	}
	for i, rm := range runtimeModules {
		pm := standardModules[i]
		if pm.ID != string(rm.ID) || pm.Kind != string(rm.Kind) || pm.Role != rm.Role || pm.Contract != rm.Contract {
			return fmt.Errorf("标准模块[%d] 不一致：打包器=%+v 运行时=%+v", i, pm, rm)
		}
	}
	return nil
}

type manifest struct {
	Architecture        string                        `json:"architecture"`
	ArchitectureVariant string                        `json:"architecture_variant"`
	FormatVersion       uint32                        `json:"format_version"`
	ModelID             string                        `json:"model_id"`
	GeneralName         string                        `json:"general_name"`
	Artifact            string                        `json:"artifact"`
	Capabilities        []string                      `json:"capabilities"`
	Modules             []manifestModule              `json:"modules"`
	ModuleMeta          map[string]manifestModuleMeta `json:"module_meta"`
}

type kv struct {
	key string
	typ uint32
	raw []byte
}

type tensorInfo struct {
	name      string
	dims      []uint64
	typ       uint32
	offset    uint64
	size      uint64
	srcOffset int64
}

type loadedPart struct {
	spec      manifestModule
	std       standardModule
	src       *ggufFile
	kvs       []kv
	sourceSHA string
	payloadSH string
	byteSize  uint64
	tcount    uint32
	arch      string
	contract  string
	loraID    string
	loraRank  uint32
	loraScale float32
}

type ggufFile struct {
	path      string
	fileSize  int64
	dataOff   int64
	alignment uint64
	kvs       []kv
	kvMap     map[string]int
	tensors   []tensorInfo
	tensorMap map[string]int
}

type countingWriter struct {
	w   io.Writer
	pos int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.pos += int64(n)
	return n, err
}

func alignUp(v, a uint64) uint64 {
	if a == 0 {
		a = 32
	}
	return (v + a - 1) / a * a
}

func rString(r io.Reader, raw *bytesBuffer) (string, error) {
	var n uint64
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return "", err
	}
	if n > 1<<30 {
		return "", fmt.Errorf("字符串长度异常: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	if raw != nil {
		raw.WriteU64(n)
		raw.Write(buf)
	}
	return string(buf), nil
}

// bytesBuffer 是一个极简字节缓冲，避免为大数组反复 append 造成额外分配。
type bytesBuffer struct {
	data []byte
}

func (b *bytesBuffer) Write(p []byte) (int, error) {
	b.data = append(b.data, p...)
	return len(p), nil
}
func (b *bytesBuffer) WriteByte(c byte) error { b.data = append(b.data, c); return nil }
func (b *bytesBuffer) WriteU32(v uint32) {
	var x [4]byte
	binary.LittleEndian.PutUint32(x[:], v)
	b.data = append(b.data, x[:]...)
}
func (b *bytesBuffer) WriteU64(v uint64) {
	var x [8]byte
	binary.LittleEndian.PutUint64(x[:], v)
	b.data = append(b.data, x[:]...)
}

func readExact(r io.Reader, n uint64) ([]byte, error) {
	if n > 1<<31 {
		return nil, fmt.Errorf("读取长度异常: %d", n)
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return buf, err
}

func parseGGUF(path string) (*ggufFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return nil, err
	}
	if string(magic[:]) != ggufMagic {
		return nil, fmt.Errorf("%s: 不是 GGUF 文件", path)
	}
	var version uint32
	var tensorCount, kvCount uint64
	if err := binary.Read(f, binary.LittleEndian, &version); err != nil {
		return nil, err
	}
	if version != ggufVersion {
		return nil, fmt.Errorf("%s: 不支持的 GGUF 版本 %d", path, version)
	}
	if err := binary.Read(f, binary.LittleEndian, &tensorCount); err != nil {
		return nil, err
	}
	if err := binary.Read(f, binary.LittleEndian, &kvCount); err != nil {
		return nil, err
	}
	g := &ggufFile{path: path, fileSize: st.Size(), kvMap: map[string]int{}, tensorMap: map[string]int{}}
	readCount := 0
	for i := uint64(0); i < kvCount; i++ {
		key, err := rString(f, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: KV key[%d]: %w", path, i, err)
		}
		var typ uint32
		if err := binary.Read(f, binary.LittleEndian, &typ); err != nil {
			return nil, err
		}
		raw, err := readValueRaw(f, typ)
		if err != nil {
			return nil, fmt.Errorf("%s: KV %s: %w", path, key, err)
		}
		if _, ok := g.kvMap[key]; ok {
			return nil, fmt.Errorf("%s: 重复 KV key: %s", path, key)
		}
		g.kvMap[key] = len(g.kvs)
		g.kvs = append(g.kvs, kv{key: key, typ: typ, raw: raw})
		readCount++
	}
	for i := uint64(0); i < tensorCount; i++ {
		name, err := rString(f, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: tensor name[%d]: %w", path, i, err)
		}
		var nDims uint32
		if err := binary.Read(f, binary.LittleEndian, &nDims); err != nil {
			return nil, err
		}
		if nDims == 0 || nDims > 8 {
			return nil, fmt.Errorf("%s: 张量 %s 维度数非法: %d", path, name, nDims)
		}
		dims := make([]uint64, nDims)
		for d := range dims {
			if err := binary.Read(f, binary.LittleEndian, &dims[d]); err != nil {
				return nil, err
			}
		}
		var typ uint32
		var off uint64
		if err := binary.Read(f, binary.LittleEndian, &typ); err != nil {
			return nil, err
		}
		if err := binary.Read(f, binary.LittleEndian, &off); err != nil {
			return nil, err
		}
		size, err := tensorBytes(typ, dims)
		if err != nil {
			return nil, fmt.Errorf("%s: 张量 %s: %w", path, name, err)
		}
		if _, ok := g.tensorMap[name]; ok {
			return nil, fmt.Errorf("%s: 重复张量: %s", path, name)
		}
		g.tensorMap[name] = len(g.tensors)
		g.tensors = append(g.tensors, tensorInfo{name: name, dims: dims, typ: typ, offset: off, size: size})
	}
	align := g.kvU32("general.alignment", 32)
	if align == 0 || align > 1<<20 {
		return nil, fmt.Errorf("%s: general.alignment 非法: %d", path, align)
	}
	g.alignment = uint64(align)
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	g.dataOff = int64(alignUp(uint64(pos), g.alignment))
	if g.dataOff > g.fileSize {
		return nil, fmt.Errorf("%s: 数据区偏移越界", path)
	}
	for i := range g.tensors {
		t := &g.tensors[i]
		t.srcOffset = g.dataOff + int64(t.offset)
		if t.srcOffset < g.dataOff || t.srcOffset+int64(t.size) > g.fileSize {
			return nil, fmt.Errorf("%s: 张量 %s 数据越界", path, t.name)
		}
	}
	_ = readCount
	return g, nil
}

func readValueRaw(f *os.File, typ uint32) ([]byte, error) {
	if sz, ok := scalarSize[typ]; ok {
		return readExact(f, sz)
	}
	if typ == ggufTypeString {
		var b bytesBuffer
		if _, err := rString(f, &b); err != nil {
			return nil, err
		}
		return b.data, nil
	}
	if typ == ggufTypeArray {
		var b bytesBuffer
		var elem uint32
		var count uint64
		if err := binary.Read(f, binary.LittleEndian, &elem); err != nil {
			return nil, err
		}
		if err := binary.Read(f, binary.LittleEndian, &count); err != nil {
			return nil, err
		}
		b.WriteU32(elem)
		b.WriteU64(count)
		if elem == ggufTypeArray {
			return nil, errors.New("不支持嵌套数组")
		}
		if elem == ggufTypeString {
			if count > 1<<28 {
				return nil, fmt.Errorf("字符串数组过大: %d", count)
			}
			for i := uint64(0); i < count; i++ {
				if _, err := rString(f, &b); err != nil {
					return nil, err
				}
			}
			return b.data, nil
		}
		sz, ok := scalarSize[elem]
		if !ok {
			return nil, fmt.Errorf("不支持的数组元素类型: %d", elem)
		}
		if count > 1<<28 || count > (1<<31)/sz {
			return nil, fmt.Errorf("数组过大: count=%d", count)
		}
		buf := make([]byte, count*sz)
		if _, err := io.ReadFull(f, buf); err != nil {
			return nil, err
		}
		b.data = append(b.data, buf...)
		return b.data, nil
	}
	return nil, fmt.Errorf("不支持的 KV 类型: %d", typ)
}

func tensorBytes(typ uint32, dims []uint64) (uint64, error) {
	info, ok := ggmlTypes[typ]
	if !ok {
		return 0, fmt.Errorf("不支持的 ggml 张量类型: %d", typ)
	}
	if len(dims) == 0 || dims[0] == 0 {
		return 0, errors.New("空维度")
	}
	if dims[0]%info.blockSize != 0 {
		return 0, fmt.Errorf("首维 %d 不能被块大小 %d 整除（type=%d）", dims[0], info.blockSize, typ)
	}
	rows := uint64(1)
	for _, d := range dims[1:] {
		if d != 0 && rows > (1<<62)/d {
			return 0, errors.New("元素数溢出")
		}
		rows *= d
	}
	blocksPerRow := dims[0] / info.blockSize
	if blocksPerRow != 0 && rows > (1<<62)/(blocksPerRow*info.typeSize) {
		return 0, errors.New("字节数溢出")
	}
	return rows * blocksPerRow * info.typeSize, nil
}

func (g *ggufFile) rawOf(key string) (kv, bool) {
	i, ok := g.kvMap[key]
	if !ok {
		return kv{}, false
	}
	return g.kvs[i], true
}

func decodeU32(raw []byte, typ uint32) (uint32, bool) {
	switch typ {
	case ggufTypeU8:
		return uint32(raw[0]), len(raw) >= 1
	case ggufTypeU16:
		return uint32(binary.LittleEndian.Uint16(raw)), len(raw) >= 2
	case ggufTypeU32:
		return binary.LittleEndian.Uint32(raw), len(raw) >= 4
	case ggufTypeU64:
		return uint32(binary.LittleEndian.Uint64(raw)), len(raw) >= 8
	}
	return 0, false
}

func (g *ggufFile) kvU32(key string, fallback uint32) uint32 {
	v, ok := g.rawOf(key)
	if !ok {
		return fallback
	}
	if x, ok := decodeU32(v.raw, v.typ); ok {
		return x
	}
	return fallback
}

func (g *ggufFile) kvString(key string) (string, bool) {
	v, ok := g.rawOf(key)
	if !ok || v.typ != ggufTypeString || len(v.raw) < 8 {
		return "", false
	}
	n := binary.LittleEndian.Uint64(v.raw[:8])
	if n > uint64(len(v.raw)-8) {
		return "", false
	}
	return string(v.raw[8 : 8+n]), true
}

func (g *ggufFile) kvF32(key string, fallback float32) float32 {
	v, ok := g.rawOf(key)
	if !ok || v.typ != ggufTypeF32 || len(v.raw) < 4 {
		return fallback
	}
	bits := binary.LittleEndian.Uint32(v.raw)
	return math.Float32frombits(bits)
}

func (g *ggufFile) arrStrings(key string) ([]string, bool) {
	v, ok := g.rawOf(key)
	if !ok || v.typ != ggufTypeArray || len(v.raw) < 12 {
		return nil, false
	}
	elem := binary.LittleEndian.Uint32(v.raw[:4])
	if elem != ggufTypeString {
		return nil, false
	}
	count := binary.LittleEndian.Uint64(v.raw[4:12])
	pos := 12
	out := make([]string, 0, count)
	for i := uint64(0); i < count; i++ {
		if pos+8 > len(v.raw) {
			return nil, false
		}
		n := binary.LittleEndian.Uint64(v.raw[pos : pos+8])
		pos += 8
		if n > uint64(len(v.raw)-pos) {
			return nil, false
		}
		out = append(out, string(v.raw[pos:pos+int(n)]))
		pos += int(n)
	}
	return out, true
}

// encKV 构造指定类型的 KV。
func encKVString(key, value string) kv {
	b := make([]byte, 8+len(value))
	binary.LittleEndian.PutUint64(b[:8], uint64(len(value)))
	copy(b[8:], value)
	return kv{key: key, typ: ggufTypeString, raw: b}
}

func encKVU32(key string, value uint32) kv {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, value)
	return kv{key: key, typ: ggufTypeU32, raw: b}
}

func encKVU64(key string, value uint64) kv {
	b := make([]byte, 8)
	binary.LittleEndian.PutUint64(b, value)
	return kv{key: key, typ: ggufTypeU64, raw: b}
}

func encKVF32(key string, value float32) kv {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, math.Float32bits(value))
	return kv{key: key, typ: ggufTypeF32, raw: b}
}

func encKVStrings(key string, values []string) kv {
	b := make([]byte, 0, 12)
	var hdr [12]byte
	binary.LittleEndian.PutUint32(hdr[:4], ggufTypeString)
	binary.LittleEndian.PutUint64(hdr[4:], uint64(len(values)))
	b = append(b, hdr[:]...)
	for _, s := range values {
		var l [8]byte
		binary.LittleEndian.PutUint64(l[:], uint64(len(s)))
		b = append(b, l[:]...)
		b = append(b, s...)
	}
	return kv{key: key, typ: ggufTypeArray, raw: b}
}

func encKVU8Array(key string, data []byte) kv {
	b := make([]byte, 12+len(data))
	binary.LittleEndian.PutUint32(b[:4], ggufTypeU8)
	binary.LittleEndian.PutUint64(b[4:12], uint64(len(data)))
	copy(b[12:], data)
	return kv{key: key, typ: ggufTypeArray, raw: b}
}

func kvEncodedSize(k kv) uint64 {
	return 8 + uint64(len(k.key)) + 4 + uint64(len(k.raw))
}

func tensorInfoSize(name string, nDims int) uint64 {
	return 8 + uint64(len(name)) + 4 + uint64(8*nDims) + 4 + 8
}

func writeString(w io.Writer, s string) error {
	if err := binary.Write(w, binary.LittleEndian, uint64(len(s))); err != nil {
		return err
	}
	_, err := io.WriteString(w, s)
	return err
}

func writeKV(w io.Writer, k kv) error {
	if err := writeString(w, k.key); err != nil {
		return err
	}
	if err := binary.Write(w, binary.LittleEndian, k.typ); err != nil {
		return err
	}
	_, err := w.Write(k.raw)
	return err
}

func fileSHA256(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// canonicalSourceName 返回可公开写入模型元数据的逻辑来源名，不允许泄露本地构建路径或旧实验代号。
func canonicalSourceName(p loadedPart) string {
	if p.spec.Module == "core" {
		return "Qwen3.5-0.8B-Q4_K_S.gguf"
	}
	return filepath.Base(p.spec.Source)
}

func rawKVString(k kv) (string, bool) {
	if k.typ != ggufTypeString || len(k.raw) < 8 {
		return "", false
	}
	n := binary.LittleEndian.Uint64(k.raw[:8])
	if n > uint64(len(k.raw)-8) {
		return "", false
	}
	return string(k.raw[8 : 8+n]), true
}

func rawKVStringArray(k kv) ([]string, bool) {
	if k.typ != ggufTypeArray || len(k.raw) < 12 || binary.LittleEndian.Uint32(k.raw[:4]) != ggufTypeString {
		return nil, false
	}
	count := binary.LittleEndian.Uint64(k.raw[4:12])
	pos := 12
	out := make([]string, 0, count)
	for i := uint64(0); i < count; i++ {
		if pos+8 > len(k.raw) {
			return nil, false
		}
		n := binary.LittleEndian.Uint64(k.raw[pos : pos+8])
		pos += 8
		if n > uint64(len(k.raw)-pos) {
			return nil, false
		}
		out = append(out, string(k.raw[pos:pos+int(n)]))
		pos += int(n)
	}
	return out, true
}

func kvStringValues(k kv) []string {
	if s, ok := rawKVString(k); ok {
		return []string{s}
	}
	if arr, ok := rawKVStringArray(k); ok {
		return arr
	}
	return nil
}

// hasLocalFilesystemPath 识别 Windows 盘符路径与 POSIX 用户目录/UNC 路径。
func hasLocalFilesystemPath(s string) bool {
	for i := 0; i+2 < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			continue
		}
		if i > 0 {
			prev := s[i-1]
			if (prev >= 'A' && prev <= 'Z') || (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') {
				continue
			}
		}
		if s[i+1] == ':' && (s[i+2] == '\\' || s[i+2] == '/') {
			return true
		}
	}
	for _, marker := range []string{`\\`, "/Users/", "/home/"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// sanitizeModuleKVs 统一清理模块元数据：移除任务标签/构建路径/旧实验命名，
// 核心模块的旧架构名归一化为 qwen35；输出任何未知本地路径或旧代号都 fail-closed。
func sanitizeModuleKVs(mod string, src *ggufFile) ([]kv, error) {
	out := make([]kv, 0, len(src.kvs))
	for _, k := range src.kvs {
		key := k.key
		if key == "general.tags" || key == "general.finetune" ||
			strings.HasPrefix(key, "quantize.imatrix.") ||
			strings.Contains(key, "training_report") ||
			strings.HasPrefix(key, "minilunar.") {
			continue
		}
		if mod == "core" {
			if key == "general.architecture" {
				if s, ok := rawKVString(k); ok && s == "minilunar-gram-lora" {
					out = append(out, encKVString(key, "qwen35"))
					continue
				}
			}
			if strings.HasPrefix(key, "minilunar-gram-lora.") {
				key = "qwen35." + strings.TrimPrefix(key, "minilunar-gram-lora.")
			}
		}
		if strings.Contains(strings.ToLower(key), "minilunar") {
			return nil, fmt.Errorf("模块 %s 残留旧命名元数据键: %s", mod, k.key)
		}
		// 词表/merges 属于原始 tokenizer 数据，不做路径扫描；其余字符串元数据逐值检查。
		checkValues := !strings.HasPrefix(key, "tokenizer.") || key == "tokenizer.chat_template"
		if checkValues {
			for _, s := range kvStringValues(k) {
				if strings.Contains(strings.ToLower(s), "minilunar") {
					return nil, fmt.Errorf("模块 %s 元数据 %s 残留旧命名", mod, key)
				}
				if hasLocalFilesystemPath(s) {
					return nil, fmt.Errorf("模块 %s 元数据 %s 残留本地路径", mod, key)
				}
			}
		}
		out = append(out, kv{key: key, typ: k.typ, raw: k.raw})
	}
	return out, nil
}

// verifyMetadataHygiene 对最终单文件做全局元数据卫生检查：禁止旧代号与本地绝对路径。
func verifyMetadataHygiene(out *ggufFile) error {
	for _, k := range out.kvs {
		if strings.Contains(strings.ToLower(k.key), "minilunar") {
			return fmt.Errorf("输出元数据键残留旧命名: %s", k.key)
		}
		if strings.HasPrefix(k.key, "tokenizer.") || strings.HasPrefix(strings.ToLower(k.key), "core.tokenizer.") {
			if !strings.HasSuffix(k.key, ".chat_template") {
				continue
			}
		}
		for _, s := range kvStringValues(k) {
			if strings.Contains(strings.ToLower(s), "minilunar") {
				return fmt.Errorf("输出元数据 %s 残留旧命名", k.key)
			}
			if hasLocalFilesystemPath(s) {
				return fmt.Errorf("输出元数据 %s 残留本地路径", k.key)
			}
		}
	}
	return nil
}

// payloadHash 按张量名排序后串联原始字节计算 SHA-256。
func payloadHashFromSource(g *ggufFile) (string, error) {
	f, err := os.Open(g.path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	order := make([]int, len(g.tensors))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return g.tensors[order[a]].name < g.tensors[order[b]].name })
	h := sha256.New()
	for _, idx := range order {
		t := g.tensors[idx]
		sr := io.NewSectionReader(f, t.srcOffset, int64(t.size))
		if _, err := io.Copy(h, sr); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func payloadHashFromOutput(g *ggufFile, prefix string) (string, int, uint64, error) {
	f, err := os.Open(g.path)
	if err != nil {
		return "", 0, 0, err
	}
	defer f.Close()
	type item struct {
		name string
		t    tensorInfo
	}
	var items []item
	var total uint64
	for _, t := range g.tensors {
		if !strings.HasPrefix(t.name, prefix) {
			continue
		}
		items = append(items, item{name: strings.TrimPrefix(t.name, prefix), t: t})
		total += t.size
	}
	sort.Slice(items, func(a, b int) bool { return items[a].name < items[b].name })
	h := sha256.New()
	for _, it := range items {
		sr := io.NewSectionReader(f, it.t.srcOffset, int64(it.t.size))
		if _, err := io.Copy(h, sr); err != nil {
			return "", 0, 0, err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), len(items), total, nil
}

func verboseFatal(msg string, args ...any) {
	fmt.Fprintf(os.Stderr, "错误: "+msg+"\n", args...)
	os.Exit(1)
}

func main() {
	manifestPath := flag.String("manifest", "", "打包清单 JSON")
	outPath := flag.String("out", "", "输出 GGUF 路径")
	rootDir := flag.String("root", ".", "清单内相对路径的根目录")
	verifyOnly := flag.Bool("verify", false, "打包后重新读取并逐模块校验")
	flag.Parse()
	if *manifestPath == "" || *outPath == "" {
		verboseFatal("必须提供 --manifest 与 --out")
	}
	rawManifest, err := os.ReadFile(*manifestPath)
	if err != nil {
		verboseFatal("读取清单失败: %v", err)
	}
	var mf manifest
	if err := json.Unmarshal(rawManifest, &mf); err != nil {
		verboseFatal("解析清单失败: %v", err)
	}
	if mf.Architecture == "" {
		mf.Architecture = "priori_routing"
	}
	if mf.Architecture != "priori_routing" {
		verboseFatal("清单 architecture 必须是 priori_routing，实得 %q", mf.Architecture)
	}
	if mf.ArchitectureVariant == "" {
		mf.ArchitectureVariant = variantName
	}
	if mf.ArchitectureVariant != variantName {
		verboseFatal("清单 architecture_variant=%q 与打包器 %q 不一致", mf.ArchitectureVariant, variantName)
	}
	if mf.FormatVersion == 0 {
		mf.FormatVersion = formatVersion
	}
	if mf.FormatVersion != formatVersion {
		verboseFatal("清单 format_version=%d 与打包器 %d 不一致（PR11 仅支持 format_version=3）", mf.FormatVersion, formatVersion)
	}
	if err := validatePackerCatalogs(); err != nil {
		verboseFatal("打包器标准模块表与运行时不一致: %v", err)
	}
	if mf.ModelID == "" {
		mf.ModelID = defaultModelID
	}
	if mf.ModelID != defaultModelID {
		verboseFatal("清单 model_id=%q 与 PR11 规范标识符 %q 不一致", mf.ModelID, defaultModelID)
	}
	if mf.GeneralName == "" {
		mf.GeneralName = "Lunar-QuadCore 0.8B (PR11)"
	}
	if mf.Artifact == "" {
		mf.Artifact = "Lunar-QuadCore-0.8b"
	}
	if len(mf.Modules) == 0 {
		verboseFatal("清单没有模块")
	}
	if len(mf.Capabilities) == 0 {
		for _, c := range capabilitySpecs {
			mf.Capabilities = append(mf.Capabilities, c.Type)
		}
	}
	if strings.Join(mf.Capabilities, ",") != "asr,embed,reverse,spleeter" {
		verboseFatal("清单 capabilities=%v 必须严格为 PR11 四项：asr,embed,reverse,spleeter", mf.Capabilities)
	}
	if len(mf.ModuleMeta) == 0 {
		verboseFatal("清单缺少 module_meta（模块版本、功能说明、依赖关系）")
	}

	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(*rootDir, p)
	}

	parts := make([]loadedPart, 0, len(mf.Modules))
	seenParts := map[string]bool{}
	for _, spec := range mf.Modules {
		if spec.Module == "" || spec.Source == "" {
			verboseFatal("模块定义缺失 module/source: %+v", spec)
		}
		std, ok := standardModuleOf(spec.Module)
		if !ok {
			verboseFatal("非 PR11 标准模块: %q", spec.Module)
		}
		if strings.ContainsAny(spec.Module, " /\\") {
			verboseFatal("模块名非法: %q", spec.Module)
		}
		if seenParts[spec.Module] {
			verboseFatal("模块重复: %s", spec.Module)
		}
		seenParts[spec.Module] = true
		path := resolve(spec.Source)
		lp := loadedPart{spec: spec, std: std, contract: std.Contract}
		sha, _, err := fileSHA256(path)
		if err != nil {
			verboseFatal("计算 %s SHA-256 失败: %v", path, err)
		}
		lp.sourceSHA = sha
		meta, ok := mf.ModuleMeta[spec.Module]
		if !ok || strings.TrimSpace(meta.Version) == "" || strings.TrimSpace(meta.Description) == "" {
			verboseFatal("模块 %s 缺少 module_meta.version / description", spec.Module)
		}
		for _, dep := range meta.Dependencies {
			if _, ok := standardModuleOf(dep); !ok {
				verboseFatal("模块 %s 依赖了非 PR11 标准模块 %q", spec.Module, dep)
			}
		}
		src, err := parseGGUF(path)
		if err != nil {
			verboseFatal("解析源 GGUF %s 失败: %v", path, err)
		}
		lp.src = src
		arch, _ := src.kvString("general.architecture")
		lp.arch = arch
		switch std.Source {
		case "llm":
			if arch == "minilunar-gram-lora" {
				// 旧实验基线仅在源文件元数据里沿用历史架构名；打包输出统一归一化为 qwen35。
				lp.arch = "qwen35"
			} else if arch != "qwen35" {
				verboseFatal("core 模块架构不支持: %s (%s)", arch, path)
			}
		case "vision_mmproj":
			if arch != "clip" {
				verboseFatal("vision 模块不是 clip 架构: %s", path)
			}
		case "audio_mmproj":
			if arch != "clip" {
				verboseFatal("audio 模块不是 clip 架构: %s", path)
			}
		case "audio_bridge":
			if arch != "qwen35_omni_audio" {
				verboseFatal("bridge.audio 模块不是 qwen35_omni_audio: %s", path)
			}
			if src.kvU32("qwen35.audio_contract_version", 0) != 2 {
				verboseFatal("bridge.audio 模块契约版本不是 v2: %s", path)
			}
			if activation, _ := src.kvString("qwen35.audio.activation"); activation != "linear" {
				verboseFatal("bridge.audio 模块不是单层线性桥接: %s", path)
			}
		case "lora":
			if arch != "qwen35_lora" {
				verboseFatal("adapter 模块不是 qwen35_lora: %s", path)
			}
			if src.kvU32("qwen35.lora_contract_version", 0) != 1 {
				verboseFatal("adapter 模块契约版本不是 v1: %s", path)
			}
			lp.loraID, _ = src.kvString("qwen35.lora_id")
			lp.loraRank = src.kvU32("qwen35.lora_rank", 0)
			lp.loraScale = src.kvF32("qwen35.lora_scale", 1.0)
			if lp.loraID == "" || lp.loraRank == 0 {
				verboseFatal("adapter 模块缺少 lora_id/lora_rank: %s", path)
			}
		case "embed_residual_text":
			if arch != "pr11_residual_projector" || src.kvU32("pr11.residual.contract_version", 0) != 1 {
				verboseFatal("embed.text 模块不是 pr11_residual_projector v1: %s", path)
			}
			if kind, _ := src.kvString("pr11.residual.kind"); kind != "text" {
				verboseFatal("embed.text 模块 kind 不是 text: %s", path)
			}
			if src.kvU32("pr11.residual.dim", 0) == 0 || src.kvU32("pr11.residual.hidden", 0) == 0 {
				verboseFatal("embed.text 模块缺少 dim/hidden: %s", path)
			}
		case "embed_residual_image":
			if arch != "pr11_residual_projector" || src.kvU32("pr11.residual.contract_version", 0) != 1 {
				verboseFatal("embed.image 模块不是 pr11_residual_projector v1: %s", path)
			}
			if kind, _ := src.kvString("pr11.residual.kind"); kind != "image" {
				verboseFatal("embed.image 模块 kind 不是 image: %s", path)
			}
			if src.kvU32("pr11.residual.dim", 0) == 0 || src.kvU32("pr11.residual.hidden", 0) == 0 {
				verboseFatal("embed.image 模块缺少 dim/hidden: %s", path)
			}
		case "reverse_concept":
			if arch != "pr11_concept_reverse" || src.kvU32("pr11.reverse.contract_version", 0) != 1 {
				verboseFatal("reverse.concept 模块不是 pr11_concept_reverse v1: %s", path)
			}
			if src.kvU32("pr11.reverse.dim", 0) == 0 || src.kvU32("pr11.reverse.hidden", 0) == 0 ||
				src.kvU32("pr11.reverse.concept_count", 0) == 0 ||
				src.kvU32("pr11.reverse.image_memory_count", 0) == 0 ||
				src.kvU32("pr11.reverse.text_memory_count", 0) == 0 {
				verboseFatal("reverse.concept 模块缺少 dim/hidden/concept_count/memory_count: %s", path)
			}
			lex, ok := src.arrStrings("pr11.reverse.lexicon")
			if !ok || len(lex) == 0 {
				verboseFatal("reverse.concept 模块缺少概念词典: %s", path)
			}
		case "spleeter":
			if src.kvU32("spleeter.version", 0) != 1 {
				verboseFatal("tool.spleeter 模块不是 v1: %s", path)
			}
		default:
			verboseFatal("未知模块源类型: %s", std.Source)
		}
		lp.kvs, err = sanitizeModuleKVs(spec.Module, src)
		if err != nil {
			verboseFatal("清洗 %s 模块元数据失败: %v", spec.Module, err)
		}
		lp.tcount = uint32(len(src.tensors))
		for _, t := range src.tensors {
			lp.byteSize += t.size
		}
		ph, err := payloadHashFromSource(src)
		if err != nil {
			verboseFatal("计算模块 %s 载荷哈希失败: %v", spec.Module, err)
		}
		lp.payloadSH = ph
		parts = append(parts, lp)
		fmt.Printf("[module] %-16s %-10s %-10s tensors=%4d bytes=%d arch=%s\n", spec.Module, std.Kind, std.Role, lp.tcount, lp.byteSize, lp.arch)
	}
	for _, std := range standardModules {
		if !seenParts[std.ID] {
			verboseFatal("清单缺少 PR11 必需模块: %s", std.ID)
		}
	}

	// 构建根元数据（PR11：priori.modules / priori.module.<id>.* / priori.capability.<type>.* /
	// priori.protocol.*；四能力 asr/embed/reverse/spleeter；无 abstract / 自动路由 / Engram）。
	var rootKVs []kv
	rootKVs = append(rootKVs,
		encKVString("general.architecture", mf.Architecture),
		encKVString("general.name", mf.GeneralName),
		encKVString("general.type", "model"),
		encKVString("general.size_label", "0.8B"),
		encKVU32("general.file_type", 0),
		encKVU32("general.alignment", ggufAlignment),
		encKVU32("priori.format_version", mf.FormatVersion),
		encKVString("priori.model_id", mf.ModelID),
		encKVString("priori.model_version", modelVersion),
		encKVString("priori.architecture_variant", mf.ArchitectureVariant),
		encKVString("priori.artifact", mf.Artifact),
		encKVString("priori.contract.image_frames", "all"),
		encKVStrings("priori.core_modules", []string{"asr", "embed", "reverse", "spleeter"}),
		encKVString("priori.protocol.version", priorirouting.ProtocolVersion),
		encKVString("priori.protocol.entry", "type:asr|embed|reverse|spleeter"),
	)
	moduleNames := make([]string, 0, len(parts))
	for _, p := range parts {
		moduleNames = append(moduleNames, p.spec.Module)
	}
	rootKVs = append(rootKVs, encKVStrings("priori.modules", moduleNames))
	for _, p := range parts {
		prefix := "priori.module." + p.spec.Module + "."
		meta := mf.ModuleMeta[p.spec.Module]
		deps := meta.Dependencies
		if deps == nil {
			deps = []string{}
		}
		rootKVs = append(rootKVs,
			encKVString(prefix+"partition", p.spec.Module),
			encKVString(prefix+"kind", p.std.Kind),
			encKVString(prefix+"architecture", p.arch),
			encKVString(prefix+"contract", p.contract),
			encKVString(prefix+"version", meta.Version),
			encKVString(prefix+"description", meta.Description),
			encKVStrings(prefix+"dependencies", deps),
			encKVString(prefix+"source_name", canonicalSourceName(p)),
			encKVString(prefix+"source_sha256", p.sourceSHA),
			encKVString(prefix+"payload_sha256", p.payloadSH),
			encKVString(prefix+"weight_sha256", p.payloadSH),
			encKVU32(prefix+"tensor_count", p.tcount),
			encKVU64(prefix+"byte_size", p.byteSize),
		)
		if p.std.Role != "" {
			rootKVs = append(rootKVs, encKVString(prefix+"role", p.std.Role))
		}
		if p.std.Source == "lora" {
			rootKVs = append(rootKVs,
				encKVString(prefix+"lora_id", p.loraID),
				encKVU32(prefix+"rank", p.loraRank),
				encKVF32(prefix+"scale", p.loraScale),
			)
		}
	}
	// 能力目录：模块组合、专项适配器、n-gram 许可与引擎预处理契约。
	capNames := make([]string, 0, len(capabilitySpecs))
	for _, c := range capabilitySpecs {
		capNames = append(capNames, c.Type)
		cp := "priori.capability." + c.Type + "."
		rootKVs = append(rootKVs,
			encKVStrings(cp+"modules", c.Modules),
			encKVString(cp+"layer", "model"),
		)
		if c.Adapter != "" {
			rootKVs = append(rootKVs, encKVString(cp+"adapter", "adapter."+c.Adapter))
		}
		if c.Preprocess != "" {
			rootKVs = append(rootKVs, encKVString(cp+"preprocess", c.Preprocess))
		}
	}
	rootKVs = append(rootKVs,
		encKVStrings("priori.capabilities", capNames),
		encKVString("priori.build.tool", packerVersion),
		encKVString("priori.build.manifest_sha256", func() string {
			h := sha256.Sum256(rawManifest)
			return hex.EncodeToString(h[:])
		}()),
	)
	// 前缀分区元数据与张量。
	var allKVs []kv
	allKVs = append(allKVs, rootKVs...)
	kvSeen := map[string]bool{}
	for _, k := range allKVs {
		kvSeen[k.key] = true
	}
	type outTensor struct {
		name      string
		dims      []uint64
		typ       uint32
		offset    uint64
		size      uint64
		srcPath   string
		srcOffset int64
	}
	var outTensors []outTensor
	var cursor uint64
	for _, p := range parts {
		prefix := p.spec.Module + "."
		for _, k := range p.kvs {
			nk := kv{key: prefix + k.key, typ: k.typ, raw: k.raw}
			if kvSeen[nk.key] {
				verboseFatal("KV 键冲突: %s", nk.key)
			}
			kvSeen[nk.key] = true
			allKVs = append(allKVs, nk)
		}
		for _, t := range p.src.tensors {
			cursor = alignUp(cursor, ggufAlignment)
			outTensors = append(outTensors, outTensor{
				name: prefix + t.name, dims: t.dims, typ: t.typ, offset: cursor,
				size: t.size, srcPath: p.src.path, srcOffset: t.srcOffset,
			})
			cursor += t.size
		}
	}

	// 计算头部尺寸以确定数据区起点。
	var headerPos uint64 = 24 // magic + version + tensor_count + kv_count
	for _, k := range allKVs {
		headerPos += kvEncodedSize(k)
	}
	for _, t := range outTensors {
		headerPos += tensorInfoSize(t.name, len(t.dims))
	}
	dataStart := alignUp(headerPos, ggufAlignment)

	if err := os.MkdirAll(filepath.Dir(*outPath), 0755); err != nil && filepath.Dir(*outPath) != "." {
		verboseFatal("创建输出目录失败: %v", err)
	}
	tmpPath := *outPath + ".tmp"
	outFile, err := os.Create(tmpPath)
	if err != nil {
		verboseFatal("创建临时输出失败: %v", err)
	}
	bw := bufio.NewWriterSize(outFile, 4<<20)
	cw := &countingWriter{w: bw}
	writeFatal := func(err error) {
		if err != nil {
			outFile.Close()
			os.Remove(tmpPath)
			verboseFatal("写入失败: %v", err)
		}
	}
	// Header
	writeFatal(binary.Write(cw, binary.LittleEndian, []byte(ggufMagic)))
	writeFatal(binary.Write(cw, binary.LittleEndian, uint32(ggufVersion)))
	writeFatal(binary.Write(cw, binary.LittleEndian, uint64(len(outTensors))))
	writeFatal(binary.Write(cw, binary.LittleEndian, uint64(len(allKVs))))
	for _, k := range allKVs {
		writeFatal(writeKV(cw, k))
	}
	for _, t := range outTensors {
		writeFatal(writeString(cw, t.name))
		writeFatal(binary.Write(cw, binary.LittleEndian, uint32(len(t.dims))))
		for _, d := range t.dims {
			writeFatal(binary.Write(cw, binary.LittleEndian, d))
		}
		writeFatal(binary.Write(cw, binary.LittleEndian, t.typ))
		writeFatal(binary.Write(cw, binary.LittleEndian, t.offset))
	}
	if uint64(cw.pos) != headerPos {
		writeFatal(fmt.Errorf("头部长度计算不一致: got %d want %d", cw.pos, headerPos))
	}
	if dataStart > headerPos {
		writeFatal(binary.Write(cw, binary.LittleEndian, make([]byte, dataStart-headerPos)))
	}
	// Data：按输出张量顺序流式复制原始字节，间隙补零到 64 字节对齐。
	openSources := map[string]*os.File{}
	defer func() {
		for _, f := range openSources {
			f.Close()
		}
	}()
	var written uint64
	for i, t := range outTensors {
		if t.offset < written {
			writeFatal(fmt.Errorf("张量 %s 偏移回退", t.name))
		}
		if t.offset > written {
			writeFatal(binary.Write(cw, binary.LittleEndian, make([]byte, t.offset-written)))
			written = t.offset
		}
		sf := openSources[t.srcPath]
		if sf == nil {
			var err error
			sf, err = os.Open(t.srcPath)
			if err != nil {
				writeFatal(err)
			}
			openSources[t.srcPath] = sf
		}
		sr := io.NewSectionReader(sf, t.srcOffset, int64(t.size))
		if _, err := io.CopyN(cw, sr, int64(t.size)); err != nil {
			writeFatal(fmt.Errorf("拷贝张量 %s 失败: %w", t.name, err))
		}
		written += t.size
		if i == len(outTensors)-1 && written%ggufAlignment != 0 {
			pad := ggufAlignment - written%ggufAlignment
			writeFatal(binary.Write(cw, binary.LittleEndian, make([]byte, pad)))
			written += pad
		}
	}
	writeFatal(bw.Flush())
	writeFatal(outFile.Sync())
	writeFatal(outFile.Close())
	for _, f := range openSources {
		f.Close()
	}
	openSources = map[string]*os.File{}
	if err := os.Rename(tmpPath, *outPath); err != nil {
		os.Remove(tmpPath)
		verboseFatal("提交输出文件失败: %v", err)
	}
	outStat, _ := os.Stat(*outPath)
	outSHA, _, _ := fileSHA256(*outPath)
	fmt.Printf("已生成 %s\n", *outPath)
	fmt.Printf("  bytes=%d (%.2f MiB) sha256=%s\n", outStat.Size(), float64(outStat.Size())/(1<<20), outSHA)
	fmt.Printf("  tensors=%d kv=%d data_offset=%d\n", len(outTensors), len(allKVs), dataStart)

	if *verifyOnly {
		if err := verifyOutput(*outPath, parts); err != nil {
			verboseFatal("校验失败: %v", err)
		}
		fmt.Println("--verify 通过：模块、张量、字节哈希与源文件一致")
	}
}

func verifyOutput(outPath string, parts []loadedPart) error {
	out, err := parseGGUF(outPath)
	if err != nil {
		return fmt.Errorf("解析输出失败: %w", err)
	}
	if arch, _ := out.kvString("general.architecture"); arch != "priori_routing" {
		return fmt.Errorf("输出架构错误: %q", arch)
	}
	if out.kvU32("priori.format_version", 0) != formatVersion {
		return fmt.Errorf("输出 format_version 错误: %d", out.kvU32("priori.format_version", 0))
	}
	if v, _ := out.kvString("priori.model_id"); v != defaultModelID {
		return fmt.Errorf("输出 model_id 错误: %q, want %q", v, defaultModelID)
	}
	if v, _ := out.kvString("priori.model_version"); v != modelVersion {
		return fmt.Errorf("输出 model_version 错误: %q", v)
	}
	if v, _ := out.kvString("priori.architecture_variant"); v != variantName {
		return fmt.Errorf("输出 architecture_variant 错误: %q", v)
	}
	if v, _ := out.kvString("priori.contract.image_frames"); v != "all" {
		return fmt.Errorf("输出图片帧契约 image_frames 错误: %q", v)
	}
	if v, _ := out.kvString("priori.protocol.version"); v != priorirouting.ProtocolVersion {
		return fmt.Errorf("输出协议版本错误: %q, want %q", v, priorirouting.ProtocolVersion)
	}
	if v, _ := out.kvString("priori.protocol.entry"); v != "type:asr|embed|reverse|spleeter" {
		return fmt.Errorf("输出协议入口错误: %q", v)
	}
	for _, k := range out.kvs {
		if strings.HasPrefix(k.key, "priori.router.") {
			return fmt.Errorf("PR11 单文件不得残留自动路由元数据: %s", k.key)
		}
		if strings.Contains(k.key, "tool.ngram") || strings.Contains(strings.ToLower(k.key), "ngram") ||
			strings.Contains(strings.ToLower(k.key), "engram") {
			return fmt.Errorf("PR11 单文件不得残留 n-gram/Engram 元数据: %s", k.key)
		}
	}
	if out.kvU32("general.alignment", 0) != ggufAlignment {
		return fmt.Errorf("输出 alignment 错误: %d", out.kvU32("general.alignment", 0))
	}
	// 1.0 的 parts/routing 元数据命名空间不得残留在 PR11 单文件中。
	for _, k := range out.kvs {
		if k.key == "priori.parts" || strings.HasPrefix(k.key, "priori.part.") || strings.HasPrefix(k.key, "priori.routing.") {
			return fmt.Errorf("输出残留 1.0 元数据键: %s", k.key)
		}
	}
	moduleNames := make([]string, 0, len(parts))
	for _, p := range parts {
		moduleNames = append(moduleNames, p.spec.Module)
	}
	expectedModules := priorirouting.StandardModuleIDs()
	if strings.Join(moduleNames, ",") != joinModuleIDs(expectedModules) {
		return fmt.Errorf("输出模块顺序必须与 PR11 标准模块表一致: got=%v want=%v", moduleNames, expectedModules)
	}
	gotModules, ok := out.arrStrings("priori.modules")
	if !ok || len(gotModules) != len(moduleNames) {
		return fmt.Errorf("priori.modules 数量不一致: got=%v want=%v", gotModules, moduleNames)
	}
	for i := range moduleNames {
		if gotModules[i] != moduleNames[i] {
			return fmt.Errorf("priori.modules[%d] = %q, want %q", i, gotModules[i], moduleNames[i])
		}
	}
	// 能力目录：模块组合、专项适配器、n-gram 许可与引擎预处理契约。
	capTasks := make([]string, 0, len(capabilitySpecs))
	for _, c := range capabilitySpecs {
		capTasks = append(capTasks, c.Type)
		cp := "priori.capability." + c.Type + "."
		mods, ok := out.arrStrings(cp + "modules")
		if !ok || strings.Join(mods, "+") != strings.Join(c.Modules, "+") {
			return fmt.Errorf("能力 %s 模块组合不匹配: got=%v want=%v", c.Type, mods, c.Modules)
		}
		if v, _ := out.kvString(cp + "layer"); v != "model" {
			return fmt.Errorf("能力 %s layer 不匹配: %q", c.Type, v)
		}
		if c.Adapter != "" {
			if v, _ := out.kvString(cp + "adapter"); v != "adapter."+c.Adapter {
				return fmt.Errorf("能力 %s adapter 不匹配: %q", c.Type, v)
			}
		}
		if c.Preprocess != "" {
			if v, _ := out.kvString(cp + "preprocess"); v != c.Preprocess {
				return fmt.Errorf("能力 %s preprocess 不匹配: %q", c.Type, v)
			}
		}
	}
	gotCaps, ok := out.arrStrings("priori.capabilities")
	if !ok || strings.Join(gotCaps, ",") != strings.Join(capTasks, ",") {
		return fmt.Errorf("priori.capabilities 不匹配: got=%v want=%v", gotCaps, capTasks)
	}
	// 非目标能力与已移除模块不得残留任何元数据。
	removedCapabilities := []string{
		"vocal_separate", "text_embed", "vision_embed", "asr_transcribe", "vision_chat",
		"long_doc_summarize", "route_match", "short_reply",
		"watch_impression", "watch_select", "watch_keywords",
		"weather", "search", "search_route", "search_digest", "engram_chat",
	}
	for _, removed := range removedCapabilities {
		if _, ok := out.rawOf("priori.capability." + removed + ".layer"); ok {
			return fmt.Errorf("输出残留非目标能力声明: %s", removed)
		}
	}
	for _, removedMod := range []string{"adapter.tool", "adapter.summary", "adapter.route", "adapter.abstract", "adapter.reverse", "tool.ngram"} {
		for _, suffix := range []string{"partition", "kind", "role", "lora_id"} {
			if _, ok := out.rawOf("priori.module." + removedMod + "." + suffix); ok {
				return fmt.Errorf("输出残留已移除模块元数据: %s.%s", removedMod, suffix)
			}
		}
	}
	for _, removedCap := range []string{"abstract", "route", "auto"} {
		if _, ok := out.rawOf("priori.capability." + removedCap + ".layer"); ok {
			return fmt.Errorf("输出残留已移除能力声明: %s", removedCap)
		}
	}
	// 逐模块校验元数据、源 SHA、载荷哈希与张量。
	for _, p := range parts {
		mod := p.spec.Module
		meta := "priori.module." + mod + "."
		if v, _ := out.kvString(meta + "partition"); v != mod {
			return fmt.Errorf("模块 %s partition = %q, want %q", mod, v, mod)
		}
		if v, _ := out.kvString(meta + "kind"); v != p.std.Kind {
			return fmt.Errorf("模块 %s kind = %q, want %q", mod, v, p.std.Kind)
		}
		if v, _ := out.kvString(meta + "architecture"); v != p.arch {
			return fmt.Errorf("模块 %s architecture = %q, want %q", mod, v, p.arch)
		}
		if v, _ := out.kvString(meta + "contract"); v != p.contract {
			return fmt.Errorf("模块 %s contract = %q, want %q", mod, v, p.contract)
		}
		if v, _ := out.kvString(meta + "source_sha256"); v != p.sourceSHA {
			return fmt.Errorf("模块 %s source_sha256 不匹配", mod)
		}
		if v, _ := out.kvString(meta + "payload_sha256"); v != p.payloadSH {
			return fmt.Errorf("模块 %s payload_sha256 不匹配", mod)
		}
		if v, _ := out.kvString(meta + "weight_sha256"); v != p.payloadSH {
			return fmt.Errorf("模块 %s weight_sha256 不匹配", mod)
		}
		if v, _ := out.kvString(meta + "version"); strings.TrimSpace(v) == "" {
			return fmt.Errorf("模块 %s 缺少 version 元数据", mod)
		}
		if v, _ := out.kvString(meta + "description"); strings.TrimSpace(v) == "" {
			return fmt.Errorf("模块 %s 缺少 description 元数据", mod)
		}
		deps, ok := out.arrStrings(meta + "dependencies")
		if !ok {
			return fmt.Errorf("模块 %s 缺少 dependencies 元数据", mod)
		}
		for _, dep := range deps {
			if _, ok := standardModuleOf(dep); !ok {
				return fmt.Errorf("模块 %s 依赖非标准模块 %q", mod, dep)
			}
		}
		if out.kvU32(meta+"tensor_count", 0) != p.tcount {
			return fmt.Errorf("模块 %s tensor_count 不匹配", mod)
		}
		if v, ok := out.rawOf(meta + "byte_size"); !ok || len(v.raw) != 8 ||
			binary.LittleEndian.Uint64(v.raw) != p.byteSize {
			return fmt.Errorf("模块 %s byte_size 不匹配", mod)
		}
		if p.std.Role != "" {
			if v, _ := out.kvString(meta + "role"); v != p.std.Role {
				return fmt.Errorf("模块 %s role = %q, want %q", mod, v, p.std.Role)
			}
		}
		if p.std.Source == "lora" {
			if v, _ := out.kvString(meta + "lora_id"); v != p.loraID {
				return fmt.Errorf("适配器 %s lora_id = %q, want %q", mod, v, p.loraID)
			}
			if out.kvU32(meta+"rank", 0) != p.loraRank {
				return fmt.Errorf("适配器 %s rank 不匹配", mod)
			}
		}
		// 源 GGUF 元数据必须与统一清洗结果逐键一致（移除非标准/泄露字段，仅加模块前缀）。
		prefix := mod + "."
		expected := make(map[string]kv, len(p.kvs))
		for _, k := range p.kvs {
			expected[k.key] = k
			nk, ok := out.rawOf(prefix + k.key)
			if !ok {
				return fmt.Errorf("模块 %s 缺少元数据键: %s", mod, prefix+k.key)
			}
			if nk.typ != k.typ || !bytesEqual(nk.raw, k.raw) {
				return fmt.Errorf("模块 %s 元数据不一致: %s", mod, prefix+k.key)
			}
		}
		for _, nk := range out.kvs {
			if !strings.HasPrefix(nk.key, prefix) {
				continue
			}
			if _, ok := expected[strings.TrimPrefix(nk.key, prefix)]; !ok {
				return fmt.Errorf("模块 %s 残留未清洗元数据键: %s", mod, nk.key)
			}
		}
		gotCount, gotBytes, gotHash, err := payloadStatsFromOutput(out, prefix)
		if err != nil {
			return fmt.Errorf("统计模块 %s 张量失败: %w", mod, err)
		}
		if uint32(gotCount) != p.tcount || gotBytes != p.byteSize {
			return fmt.Errorf("模块 %s 张量统计不一致: count=%d/%d bytes=%d/%d", mod, gotCount, p.tcount, gotBytes, p.byteSize)
		}
		if gotHash != p.payloadSH {
			return fmt.Errorf("模块 %s 张量载荷哈希不一致", mod)
		}
		for _, t := range p.src.tensors {
			idx, ok := out.tensorMap[prefix+t.name]
			if !ok {
				return fmt.Errorf("模块 %s 缺少张量: %s", mod, t.name)
			}
			got := out.tensors[idx]
			if got.typ != t.typ || got.size != t.size || len(got.dims) != len(t.dims) {
				return fmt.Errorf("模块 %s 张量 %s 类型/大小/维度数不一致", mod, t.name)
			}
			for d := range t.dims {
				if got.dims[d] != t.dims[d] {
					return fmt.Errorf("模块 %s 张量 %s 维度不一致", mod, t.name)
				}
			}
		}
	}
	if v, _ := out.kvString("priori.module.core.architecture"); v != "qwen35" {
		return fmt.Errorf("输出 core 架构必须归一化为 qwen35，实得 %q", v)
	}
	if v, _ := out.kvString("core.general.architecture"); v != "qwen35" {
		return fmt.Errorf("输出 core 分区架构必须归一化为 qwen35，实得 %q", v)
	}
	if err := verifyMetadataHygiene(out); err != nil {
		return err
	}
	return nil
}
func joinModuleIDs(ids []priorirouting.ModuleID) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, string(id))
	}
	return strings.Join(parts, ",")
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func payloadStatsFromOutput(g *ggufFile, prefix string) (int, uint64, string, error) {
	f, err := os.Open(g.path)
	if err != nil {
		return 0, 0, "", err
	}
	defer f.Close()
	type item struct {
		name string
		t    tensorInfo
	}
	var items []item
	var total uint64
	for _, t := range g.tensors {
		if !strings.HasPrefix(t.name, prefix) {
			continue
		}
		items = append(items, item{name: strings.TrimPrefix(t.name, prefix), t: t})
		total += t.size
	}
	sort.Slice(items, func(a, b int) bool { return items[a].name < items[b].name })
	h := sha256.New()
	for _, it := range items {
		sr := io.NewSectionReader(f, it.t.srcOffset, int64(it.t.size))
		if _, err := io.Copy(h, sr); err != nil {
			return 0, 0, "", err
		}
	}
	return len(items), total, hex.EncodeToString(h.Sum(nil)), nil
}
