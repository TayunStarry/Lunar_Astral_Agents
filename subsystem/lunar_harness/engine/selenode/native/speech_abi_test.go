package native

// speech_abi_test.go 语音 ABI 冒烟测试：不加载模型，只验证导出与初始化。
// 主库缺失时跳过（离线环境仍可运行其余测试）。

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSpeechAbiExports(t *testing.T) {
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "local_data/engine", "selenode_runtime.dll")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("语音能力所在主库缺失: %s", path)
	}
	lib, err := Load(path)
	if err != nil {
		t.Fatalf("加载 selenode_runtime.dll 失败: %v", err)
	}
	if err := lib.Init("{}"); err != nil {
		lib.Shutdown()
		t.Fatalf("初始化 selenode_runtime.dll 失败: %v", err)
	}
	if !lib.SupportsSpeech() {
		lib.Shutdown()
		t.Fatal("selenode_runtime.dll 未导出 ht_speech_*")
	}
	// 版本与语言查询按能力句柄作答，未装载 TTS 模型时没有句柄可查；
	// 这里只验证 ABI 入口存在，模型级行为由调度器链路的用例覆盖。
	lib.Shutdown()
}
