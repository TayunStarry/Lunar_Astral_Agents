package runtime

// prior_image.go 引擎层图片预处理（PR08v2 契约）：
// 输入图片任一边大于 768 时，用引擎随附的 FFmpeg（local_data/engine/ffmpeg）
// 等比缩放到 768x768 边界内；不超过上限的图片原样透传。
// 该逻辑属于引擎层能力，模型层只消费处理后的图片并在响应里记录观测信息。

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"

	"LunarSubsystem/SelenodeRuntime/host"
	"LunarSubsystem/SelenodeRuntime/priorirouting"
)

const priorImageMaxDecodeBytes = 64 << 20

// priorFFmpegPath 定位引擎 FFmpeg：环境变量优先，其次 local_data/engine/ffmpeg，最后 PATH。
func priorFFmpegPath(tool string) string {
	exe := tool
	if goruntime.GOOS == "windows" {
		exe += ".exe"
	}
	if env := strings.TrimSpace(os.Getenv("PRIOR_FFMPEG_PATH")); env != "" {
		if tool == "ffmpeg" {
			return env
		}
		// 同目录查找 ffprobe 等伴随工具。
		sibling := filepath.Join(filepath.Dir(env), exe)
		if _, err := os.Stat(sibling); err == nil {
			return sibling
		}
	}
	if local := strings.TrimSpace(host.LocalDir()); local != "" {
		p := filepath.Join(local, "engine", "ffmpeg", exe)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return ""
}

func priorImageDimensions(data []byte) (int, int, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err == nil && cfg.Width > 0 && cfg.Height > 0 {
		return cfg.Width, cfg.Height, nil
	}
	return 0, 0, fmt.Errorf("不支持的图片格式或图片数据损坏: %v", err)
}

func priorImageDimensionsFFmpeg(ctx context.Context, data []byte) (int, int, error) {
	ffprobe := priorFFmpegPath("ffprobe")
	if ffprobe == "" {
		return 0, 0, fmt.Errorf("未找到 ffprobe，无法读取非常规格式图片尺寸")
	}
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height", "-of", "csv=s=x:p=0", "-i", "pipe:0")
	cmd.Stdin = bytes.NewReader(data)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, 0, fmt.Errorf("ffprobe 读取图片尺寸失败: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	parts := strings.Split(strings.TrimSpace(stdout.String()), "x")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("ffprobe 返回尺寸格式异常: %q", strings.TrimSpace(stdout.String()))
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("ffprobe 返回尺寸非法: %q", strings.TrimSpace(stdout.String()))
	}
	return w, h, nil
}

func priorImageExt(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/bmp":
		return ".bmp"
	default:
		return ".png"
	}
}

// scalePriorImageFFmpeg 用 FFmpeg 把图片等比缩放到 maxEdge × maxEdge 边界内，输出 PNG。
// 输入输出都走临时文件：随附的 Windows FFmpeg 构建对 pipe:0 图片输入不稳定。
func scalePriorImageFFmpeg(ctx context.Context, data []byte, mime string, maxEdge int) ([]byte, error) {
	ffmpeg := priorFFmpegPath("ffmpeg")
	if ffmpeg == "" {
		return nil, fmt.Errorf("未找到引擎 FFmpeg（local_data/engine/ffmpeg 或 PRIOR_FFMPEG_PATH）")
	}
	dir, err := os.MkdirTemp("", "prior-img-*")
	if err != nil {
		return nil, fmt.Errorf("创建图片预处理临时目录失败: %w", err)
	}
	defer os.RemoveAll(dir)
	inPath := filepath.Join(dir, "input"+priorImageExt(mime))
	outPath := filepath.Join(dir, "output.png")
	if err := os.WriteFile(inPath, data, 0o600); err != nil {
		return nil, fmt.Errorf("写入图片预处理临时文件失败: %w", err)
	}
	filter := fmt.Sprintf("scale='min(%d,iw)':'min(%d,ih)':force_original_aspect_ratio=decrease", maxEdge, maxEdge)
	cmd := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-loglevel", "error", "-nostdin",
		"-y", "-i", inPath, "-vf", filter, "-frames:v", "1", outPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("FFmpeg 图片缩放失败: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	out, err := os.ReadFile(outPath)
	if err != nil || len(out) == 0 {
		return nil, fmt.Errorf("FFmpeg 图片缩放输出为空: %v", err)
	}
	return out, nil
}

func detectPriorImageMime(declared string, data []byte) string {
	if m := strings.TrimSpace(declared); m != "" {
		return m
	}
	if m := strings.TrimSpace(http.DetectContentType(data)); strings.HasPrefix(m, "image/") {
		return m
	}
	return "image/png"
}

// PrepareImage 实现 priorirouting.Backend：按 768 边长上限对输入图片做引擎层预处理。
func (runtimePriorBackend) PrepareImage(ctx context.Context, _ string, req priorirouting.ImagePrepareRequest) (priorirouting.PreparedImage, error) {
	maxEdge := req.MaxEdge
	if maxEdge <= 0 {
		maxEdge = priorirouting.PreprocessImageMaxEdge
	}
	encoded := strings.TrimSpace(req.ImageBase64)
	if encoded == "" {
		return priorirouting.PreparedImage{}, fmt.Errorf("图片预处理缺少 image_base64")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		// 兼容 data URL 前缀：data:image/png;base64,....
		if idx := strings.Index(encoded, ","); idx >= 0 && strings.Contains(encoded[:idx], ";base64") {
			if decoded, derr := base64.StdEncoding.DecodeString(encoded[idx+1:]); derr == nil {
				data, err = decoded, nil
			}
		}
		if err != nil {
			return priorirouting.PreparedImage{}, fmt.Errorf("图片 base64 解码失败: %w", err)
		}
	}
	if len(data) == 0 {
		return priorirouting.PreparedImage{}, fmt.Errorf("图片内容为空")
	}
	if len(data) > priorImageMaxDecodeBytes {
		return priorirouting.PreparedImage{}, fmt.Errorf("图片体积过大: %d 字节", len(data))
	}
	mime := detectPriorImageMime(req.ImageMime, data)
	w, h, err := priorImageDimensions(data)
	if err != nil {
		if w, h, err = priorImageDimensionsFFmpeg(ctx, data); err != nil {
			return priorirouting.PreparedImage{}, err
		}
	}
	if w <= maxEdge && h <= maxEdge {
		return priorirouting.PreparedImage{
			ImageBase64: encoded,
			ImageMime:   mime,
			Info: priorirouting.ImagePreprocessInfo{
				OriginalWidth: w, OriginalHeight: h, Width: w, Height: h, MaxEdge: maxEdge, Resized: false,
			},
		}, nil
	}
	out, err := scalePriorImageFFmpeg(ctx, data, mime, maxEdge)
	if err != nil {
		return priorirouting.PreparedImage{}, err
	}
	ow, oh, err := priorImageDimensions(out)
	if err != nil {
		return priorirouting.PreparedImage{}, fmt.Errorf("缩放结果尺寸读取失败: %w", err)
	}
	if ow > maxEdge || oh > maxEdge {
		return priorirouting.PreparedImage{}, fmt.Errorf("缩放结果仍超过上限: %dx%d > %d", ow, oh, maxEdge)
	}
	return priorirouting.PreparedImage{
		ImageBase64: base64.StdEncoding.EncodeToString(out),
		ImageMime:   "image/png",
		Info: priorirouting.ImagePreprocessInfo{
			OriginalWidth: w, OriginalHeight: h, Width: ow, Height: oh, MaxEdge: maxEdge, Resized: true,
		},
	}, nil
}
