package llm

import (
	"os"
	"os/exec"
	"path/filepath"

	"YaraFlow/internal/paths"
)

// ResolveFFmpeg 找可用的 ffmpeg：优先程序自带（bin/ffmpeg.exe），
// 其次才是系统的 PATH。这样发布包不需要用户另外安装 ffmpeg。
// 注意：tools/ 是本地开发工具目录（密钥生成器等），不放运行时依赖。
func ResolveFFmpeg() string {
	bundled := paths.Join("bin", "ffmpeg.exe")
	if st, err := os.Stat(bundled); err == nil && !st.IsDir() && st.Size() > 0 {
		return bundled
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	return ""
}

// FFmpegDir 返回 ffmpeg 所在目录，供 llama-server 的 --video-ffmpeg-dir 使用。
func FFmpegDir() string {
	p := ResolveFFmpeg()
	if p == "" {
		return ""
	}
	return filepath.Dir(p)
}
