// Package preflight 在进程启动最早阶段（config.Init / logger.Init 之前）做运行环境自检：
//  1. 补齐运行目录树，让空目录首次启动也能正常建库、写日志；
//  2. 把无法自动获取的外部资源（本地推理引擎、模型权重、ffmpeg、TTS 资产、配置模板）
//     以清单形式报到启动输出，避免相关功能静默降级。
//
// 只建目录、只检查、只报告：不下载、不覆盖已有文件。
package preflight

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"YaraFlow/internal/llm"
	"YaraFlow/internal/paths"
)

// runtimeDirs 运行目录树，全部基于运行时目录（subsystem/yara_flow）解析。
var runtimeDirs = []string{
	paths.Join("configs"),
	paths.Join("configs", "prompts"),
	paths.Join("data"),
	paths.Join("data", "agent_home"),
	paths.Join("data", "backgrounds"),
	paths.Join("data", "backups"),
	paths.Join("data", "downloads"),
	paths.Join("data", "emoji"),
	paths.Join("data", "extensions"),
	paths.Join("data", "images"),
	paths.Join("data", "local_chat_identity"),
	paths.Join("data", "local_chat_media"),
	paths.Join("data", "local_chat_office"),
	paths.Join("data", "multimedia"),
	paths.Join("data", "psyche"),
	paths.Join("data", "sessions"),
	paths.Join("data", "tts_cache"),
	paths.Join("data", "tts_voice"),
	paths.Join("data", "vectors"),
	paths.Join("log"),
	paths.Join("logs", "prompt_previews"),
	paths.Join("extensions"),
	paths.Join("plugins"),
	paths.Join("models"),
	paths.Join("cache"),
	paths.Shared(),
}

// asset 一项无法自动下载、只能提示的外部资源。
type asset struct {
	name   string
	path   string
	remedy string
	ok     bool
}

// Run 建目录并把自检结果打印到启动输出。
func Run() {
	Report(os.Stdout)
}

// Report 执行自检并输出，writer 拆出来便于测试。
func Report(w io.Writer) {
	created, errs := ensureDirs()
	for _, err := range errs {
		fmt.Fprintf(w, "[启动自检] 目录创建失败: %v\n", err)
	}
	if len(created) > 0 {
		fmt.Fprintf(w, "[启动自检] 已补齐运行目录 %d 个: %s\n", len(created), summarize(created))
	}

	var missing []asset
	for _, a := range checkAssets() {
		if !a.ok {
			missing = append(missing, a)
		}
	}
	if len(missing) == 0 {
		return
	}
	fmt.Fprintf(w, "[启动自检] 外部资源缺失 %d 项（不会自动下载，相关功能不可用）:\n", len(missing))
	for _, a := range missing {
		fmt.Fprintf(w, "  - %s: %s —— %s\n", a.name, a.path, a.remedy)
	}
}

func ensureDirs() ([]string, []error) {
	var created []string
	var errs []error
	for _, dir := range runtimeDirs {
		if st, err := os.Stat(dir); err == nil {
			if !st.IsDir() {
				errs = append(errs, fmt.Errorf("%s 已存在但不是目录", dir))
			}
			continue
		}
		if err := os.MkdirAll(dir, 0755); err != nil {
			errs = append(errs, err)
			continue
		}
		created = append(created, dir)
	}
	return created, errs
}

func summarize(dirs []string) string {
	const max = 5
	if len(dirs) <= max {
		return strings.Join(dirs, ", ")
	}
	return fmt.Sprintf("%s 等", strings.Join(dirs[:max], ", "))
}

func checkAssets() []asset {
	return []asset{
		{
			name:   "本地推理引擎",
			path:   paths.Join("models", "llama.cpp", "llama-server.exe"),
			remedy: "从 llama.cpp 发布包放入该路径（仅本地模型推理需要）",
			ok:     fileExists(paths.Join("models", "llama.cpp", "llama-server.exe")),
		},
		{
			name:   "本地模型权重",
			path:   paths.Join("models", "**", "*.gguf"),
			remedy: "放入 gguf 权重，重启后自动注册进模型池（仅本地模型推理需要）",
			ok:     findGGUF(paths.Join("models"), 3),
		},
		{
			name:   "ffmpeg",
			path:   paths.Join("bin", "ffmpeg.exe"),
			remedy: "放入 bin/ 或安装到 PATH（视频/音频处理需要）",
			ok:     llm.ResolveFFmpeg() != "",
		},
		{
			name:   "TTS 引擎",
			path:   paths.Join("models", "TTS", "engines", "<id>", "engine.yaml"),
			remedy: "按 engines/<id>/engine.yaml 约定放置（仅本地语音合成需要）",
			ok:     hasTTSEngine(paths.Join("models", "TTS", "engines")),
		},
		{
			name:   "TTS 音色",
			path:   paths.Join("models", "TTS", "voices"),
			remedy: "放入 <语言>/<音色>/voice.yaml + ref.wav（仅本地语音合成需要）",
			ok:     dirNotEmpty(paths.Join("models", "TTS", "voices")),
		},
		{
			name:   "翻译资产",
			path:   paths.Join("models", "translate"),
			remedy: "放入 <name>/translate.yaml + gguf；缺失时中英日混说直接用原文合成",
			ok:     dirNotEmpty(paths.Join("models", "translate")),
		},
		{
			name:   "配置模板",
			path:   paths.Join("configs", "config_template.yaml"),
			remedy: "缺失时只能生成内置最小配置（部分默认段缺失），建议随发布包携带 configs/",
			ok:     fileExists(paths.Join("configs", "config_template.yaml")),
		},
		{
			name:   "提示词模板",
			path:   paths.Join("configs", "prompts", "personality.tmpl"),
			remedy: "缺失时改用程序内置内联模板，建议随发布包携带 configs/prompts/",
			ok:     fileExists(paths.Join("configs", "prompts", "personality.tmpl")),
		},
	}
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

func dirNotEmpty(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) > 0
}

func hasTTSEngine(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() && fileExists(filepath.Join(dir, e.Name(), "engine.yaml")) {
			return true
		}
	}
	return false
}

// findGGUF 在 maxDepth 层内找 .gguf；TTS/translate/cache 是独立资产目录，跳过。
func findGGUF(root string, maxDepth int) bool {
	found := false
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || found {
			return filepath.SkipAll
		}
		if d.IsDir() {
			if path != root {
				switch strings.ToLower(d.Name()) {
				case "tts", "translate", "cache", "tmp":
					return filepath.SkipDir
				}
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil || strings.Count(rel, string(filepath.Separator)) >= maxDepth {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(d.Name()), ".gguf") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
