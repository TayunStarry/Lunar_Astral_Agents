package clock

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// infraTickers 是允许保留 time.NewTicker 的基础设施文件。
//
// 判据来自 TARGET.md §3.5：只有"某次请求里等一会儿"或纯系统健康用的轮询
// 可以留自己的 ticker；会改变"她说什么/做什么"的业务调度必须注册到 clock。
// 新增业务 ticker 应当先改这份表，而不是绕过它。
var infraTickers = map[string]string{
	"internal/bridge/lunar/lunar.go":                   "Lunar WebSocket 保活心跳",
	"internal/browser/webview.go":                      "等浏览器浮层就绪的短轮询",
	"internal/chat/chat_manager.go":                    "会话淘汰与磁盘保存",
	"internal/download/download.go":                    "下载队列清理",
	"internal/download/progress.go":                    "下载进度上报",
	"internal/download/thunder.go":                     "迅雷 COM 状态轮询",
	"internal/llm/local_server.go":                     "本地模型服务健康检查",
	"internal/llm/stats.go":                            "模型调用统计聚合",
	"internal/logger/rotate.go":                        "日志按日轮转检查",
	"internal/memory/write.go":                         "记忆写入队列的批量落盘",
	"internal/memory/consolidate.go":                   "情景去重整理的后台轮询（只扫有新情景的群）",
	"internal/memory/fact_consolidate.go":              "人物事实后台整理（独立 stop 通道）",
	"internal/platform/lunar_server.go":                "适配器连接保活",
	"internal/plugin/ipc_plugin.go":                    "插件进程健康检查",
	"internal/plugin/ltp9/engine.go":                   "LTP9 插件宿主 IPC 保活",
	"internal/plugin/ltp9/model_stats.go":              "LTP9 模型统计聚合",
	"internal/processor/timing_gate.go":                "TimingGate 过期状态清理",
	"internal/processor/tool/builtin_browser_agent.go": "浏览器代理就绪轮询",
	"internal/processor/tool/vision.go":                "图片缓存定期清理",
	"internal/processor/tool/vision_cache.go":          "识图缓存淘汰",
	"internal/psyche/sandbox.go":                       "沙箱进程退出等待",
	"internal/tts/engine.go":                           "TTS 引擎就绪轮询",
	"internal/webui/api_browser_agent.go":              "浏览器代理状态推送",
	"internal/webui/api_logs.go":                       "日志流推送",
	"internal/webui/api_monitor.go":                    "监控面板刷新",
	"internal/webui/auth.go":                           "令牌过期清理",
	"internal/webui/extension_handlers.go":             "扩展心跳转发",
	"internal/webui/local_chat_sse.go":                 "SSE 心跳",
	"internal/webui/server.go":                         "仪表盘刷新",
	"internal/webui/sse_message.go":                    "SSE 心跳",
	"cmd/agent/main.go":                                "表情维护/媒体清理/指标采集",
}

// TestNoTickerOutsideClock 防止业务代码再私自起定时器。
// 白名单外的 time.NewTicker 会直接失败，并提示改注册 clock.Schedule。
// 只扫主程序的 internal/ 与 cmd/：extensions/ 下是独立进程，另有自己的生命周期。
func TestNoTickerOutsideClock(t *testing.T) {
	root := moduleRoot(t)
	var offenders []string

	scan := func(sub string) error {
		return filepath.WalkDir(filepath.Join(root, sub), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "vendor", "dist", "build":
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(root, path)
			if relErr != nil {
				return relErr
			}
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/clock/") {
				return nil
			}
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			if !strings.Contains(string(data), "time.NewTicker") {
				return nil
			}
			if _, ok := infraTickers[rel]; ok {
				return nil
			}
			offenders = append(offenders, rel)
			return nil
		})
	}

	for _, sub := range []string{"internal", "cmd"} {
		if err := scan(sub); err != nil {
			t.Fatalf("扫描 %s 失败: %v", sub, err)
		}
	}
	for _, rel := range offenders {
		t.Errorf("%s 里出现了 time.NewTicker：业务定时请注册 clock.Schedule；如果确实是基础设施轮询，请加入 infraTickers 并写明理由", rel)
	}
}

// moduleRoot 从本测试文件位置回到 YaraFlow 模块根目录。
func moduleRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("无法定位测试文件位置")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}
