package main

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestVideoModelSchemeFromStudioCapabilities(t *testing.T) {
	m := yamlModel{
		ID:            "example-video",
		Kind:          "image",
		Steps:         20,
		VideoUpscaler: "./local_data/models/video-generation/upscaler.safetensors",
		Studio: &yamlStudio{
			Name: "示例视频模型",
			Capabilities: map[string]bool{
				"video": true, "firstFrame": true, "lastFrame": true,
				"refImages": true, "refAudios": true, "hires": true,
			},
			Params: map[string]interface{}{
				"defaultWidth": 1024, "defaultHeight": 576, "defaultFrames": 124, "defaultFps": 24,
				"defaultHiresWidth": 1152, "defaultHiresHeight": 640,
				"hiresUpscaler": "model", "hiresScale": 1.25, "hiresSteps": 8, "hiresDenoise": 0.4,
			},
		},
	}
	scheme, ok := buildModelScheme("default_video", m)
	if !ok {
		t.Fatal("视频模型应生成可用方案")
	}
	if scheme.Kind != "video" {
		t.Fatalf("studio.capabilities.video=true 的 image 模型应映射为 video，实际 %q", scheme.Kind)
	}
	if scheme.Endpoint != "/agent/videos/generations" {
		t.Fatalf("视频方案端点错误: %q", scheme.Endpoint)
	}
	for _, key := range []string{"video", "audio", "firstFrame", "lastFrame", "refImages", "refAudios", "hires"} {
		if !scheme.Capabilities[key] {
			t.Fatalf("视频方案缺少能力 %s", key)
		}
	}
	if scheme.ParamInt("defaultWidth", 0) != 1024 || scheme.ParamInt("defaultHeight", 0) != 576 ||
		scheme.ParamInt("defaultFrames", 0) != 124 || scheme.ParamInt("defaultFps", 0) != 24 {
		t.Fatalf("视频默认参数未保留: %+v", scheme.Params)
	}
	if got := scheme.ParamString("hiresModel", ""); got != m.VideoUpscaler {
		t.Fatalf("hiresModel 应来自 video_upscaler，实际 %q", got)
	}
	if scheme.ParamInt("defaultHiresWidth", 0) != 1152 || scheme.ParamFloat("hiresDenoise", 0) != 0.4 {
		t.Fatalf("Hires 参数未映射: %+v", scheme.Params)
	}
}

func TestVideoModelUsesDefaultVideoMapping(t *testing.T) {
	doc := yamlModelFile{
		Models: []yamlModel{
			{ID: "example-video", Kind: "image", Steps: 20, Studio: &yamlStudio{Capabilities: map[string]bool{"video": true}}},
			{ID: "example-ref", Kind: "image", Steps: 20, Studio: &yamlStudio{Capabilities: map[string]bool{"video": true, "refImages": true, "refAudios": true}}},
		},
	}
	if err := parseMappingFixture(&doc, "default_video: example-video"); err != nil {
		t.Fatal(err)
	}
	file, problems := buildModelsFile(doc)
	if len(problems) != 0 {
		t.Fatalf("不应有解析问题: %v", problems)
	}
	if file.Defaults["video"] != "default_video" {
		t.Fatalf("视频默认方案应为 default_video，实际 %q", file.Defaults["video"])
	}
	foundDefault, foundRef := false, false
	for _, m := range file.Models {
		if m.ID == "default_video" {
			foundDefault = m.Kind == "video"
		}
		if m.ID == "example-ref" {
			foundRef = m.Kind == "video" && m.Capabilities["refAudios"]
		}
	}
	if !foundDefault || !foundRef {
		t.Fatalf("视频方案未正确进入模型清单: %+v", file.Models)
	}
}

func TestRawBase64StripsDataURLPrefix(t *testing.T) {
	raw := []byte{1, 2, 3, 4}
	b64 := base64.StdEncoding.EncodeToString(raw)
	for _, input := range []string{b64, "data:image/png;base64," + b64, "data:audio/wav;base64," + b64} {
		if got := rawBase64(input); got != b64 {
			t.Fatalf("rawBase64(%q) = %q, want %q", input, got, b64)
		}
	}
}

func TestPrepareRefAudiosKeepsRIFFWhenFFmpegUnavailableOrInvalid(t *testing.T) {
	root := t.TempDir()
	// 最短 RIFF/WAVE 头 + 少量负载：有 ffmpeg 时会转码失败并回退原 WAV，无 ffmpeg 时直接透传。
	wav := append([]byte("RIFF\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00"), make([]byte, 32)...)
	rel := "multimedia/generated/audio/ref.wav"
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, wav, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := prepareRefAudios(root, findFFmpeg(root), []string{rel})
	if err != nil {
		t.Fatalf("回退 WAV 参考音频不应失败: %v", err)
	}
	if len(out) != 1 {
		t.Fatalf("应返回 1 条参考音频，实际 %d", len(out))
	}
	decoded, err := base64.StdEncoding.DecodeString(out[0])
	if err != nil || !isRIFFWav(decoded) {
		t.Fatalf("回退结果应为 RIFF/WAVE 的 base64: err=%v", err)
	}
	if len(out) > 0 {
		out, err = prepareRefAudios(root, findFFmpeg(root), []string{"data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)})
		if err != nil || len(out) != 1 {
			t.Fatalf("data URL 参考音频应可读取: out=%d err=%v", len(out), err)
		}
	}
}

func TestTranscodeToMP4ProducesPlayableFile(t *testing.T) {
	ffmpeg := findFFmpeg("")
	if ffmpeg == "" {
		t.Skip("未找到支持 libx264 的 ffmpeg，跳过转码测试")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "in.avi")
	output := filepath.Join(dir, "out.mp4")
	gen := exec.Command(ffmpeg, "-y", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x96:rate=12:duration=0.5",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=32000:duration=0.5",
		"-c:v", "mjpeg", "-c:a", "pcm_s16le", input)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg 无法生成测试 AVI: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := transcodeToMP4(ctx, ffmpeg, input, output); err != nil {
		t.Fatalf("AVI 转 MP4 失败: %v", err)
	}
	info, err := os.Stat(output)
	if err != nil || info.Size() == 0 {
		t.Fatalf("转码输出为空: err=%v", err)
	}
	// 已存在有效输出时直接复用，避免重复转码。
	if err := transcodeToMP4(ctx, ffmpeg, input, output); err != nil {
		t.Fatalf("复用已有 MP4 失败: %v", err)
	}
}

// parseMappingFixture 把单行 YAML mapping 填进 yamlModelFile，避免测试里手写节点树。
func parseMappingFixture(doc *yamlModelFile, mapping string) error {
	var holder struct {
		Mapping yaml.Node `yaml:"mapping"`
	}
	src := "mapping:\n  " + strings.ReplaceAll(mapping, "\n", "\n  ")
	if err := yaml.Unmarshal([]byte(src), &holder); err != nil {
		return err
	}
	doc.Mapping = holder.Mapping
	return nil
}
