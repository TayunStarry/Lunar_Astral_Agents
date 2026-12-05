package resource

// media_history_regression_test.go 媒体回归：webp / mp4 / mp3 以「原始 URL」入仓，
// 取回句柄得到与源文件一致的字节；关闭句柄库重新装载后，同一句柄结果不变。

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
)

// mediaFixture 准备一个真实媒体文件（webp 复制仓库样例，mp4/mp3 用 ffmpeg 生成）。
func mediaFixture(t *testing.T, dir, kind string) (string, []byte) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skipf("ffmpeg 不可用，跳过媒体回归: %v", err)
	}
	var path string
	switch kind {
	case "webp":
		src := filepath.Join(repoRootForMedia(t), "local_data/multimedia/generated/20260507_195805.webp")
		data, err := os.ReadFile(src)
		if err != nil {
			t.Skipf("webp 样例缺失: %v", err)
		}
		path = filepath.Join(dir, "reg.webp")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("写入 webp 失败: %v", err)
		}
	case "mp4":
		path = filepath.Join(dir, "reg.mp4")
		cmd := exec.Command(ffmpeg, "-y", "-loglevel", "error", "-f", "lavfi",
			"-i", "testsrc2=size=320x240:rate=10", "-t", "2", "-pix_fmt", "yuv420p", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("生成 mp4 失败: %v (%s)", err, out)
		}
	case "mp3":
		path = filepath.Join(dir, "reg.mp3")
		cmd := exec.Command(ffmpeg, "-y", "-loglevel", "error", "-f", "lavfi",
			"-i", "sine=frequency=440:sample_rate=16000:duration=2", "-ac", "1", "-ar", "16000",
			"-codec:a", "libmp3lame", path)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("生成 mp3 失败: %v (%s)", err, out)
		}
	default:
		t.Fatalf("未知媒体类型: %s", kind)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取媒体样例失败: %v", err)
	}
	return path, data
}

// repoRootForMedia 从当前测试目录向上找到仓库根。
func repoRootForMedia(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("未找到仓库根目录")
		}
		dir = parent
	}
}

// TestMediaURLHandleSurvivesReload webp/mp4/mp3 原始 URL 入仓，重载后同一句柄字节一致。
func TestMediaURLHandleSurvivesReload(t *testing.T) {
	tmp := setupArchiveTest(t)
	cases := []struct {
		kind     string // webp / mp4 / mp3
		resource string // KindImage / KindVideo / KindAudio
		mime     string
	}{
		{"webp", KindImage, "image/webp"},
		{"mp4", KindVideo, "video/mp4"},
		{"mp3", KindAudio, "audio/mpeg"},
	}
	type admitted struct {
		handle string
		hash   [32]byte
	}
	var results []admitted
	for _, c := range cases {
		_, want := mediaFixture(t, filepath.Join(tmp, "multimedia"), c.kind)
		url := "http://127.0.0.1:8080/file/read/multimedia/reg." + c.kind
		res, err := Admit(AdmitInput{
			SourceKind: SourceKindURL,
			Source:     url,
			Name:       "reg." + c.kind,
			KindHint:   c.resource,
			MIME:       c.mime,
			Origin:     OriginClientUpload,
		})
		if err != nil {
			t.Fatalf("%s 原始 URL 入仓失败: %v", c.kind, err)
		}
		read, err := Read(res.Handle, 0)
		if err != nil || read.Lost || read.Base64 == "" {
			t.Fatalf("%s 句柄取回失败: err=%v lost=%v b64=%d", c.kind, err, read.Lost, len(read.Base64))
		}
		got, err := base64.StdEncoding.DecodeString(read.Base64)
		if err != nil {
			t.Fatalf("%s 句柄内容不是合法 base64: %v", c.kind, err)
		}
		if sha256.Sum256(got) != sha256.Sum256(want) {
			t.Fatalf("%s 句柄内容与源文件不一致", c.kind)
		}
		results = append(results, admitted{handle: res.Handle, hash: sha256.Sum256(want)})
		t.Logf("%s handle=%s blob=%s bytes=%d", c.kind, res.Handle, res.BlobPath, len(got))
	}

	// 关闭并重新装载句柄库，模拟历史重载。
	_ = Close()
	archiveDB = nil
	archiveSeqLoaded = false
	archiveSeqCache = map[string]int64{}
	if err := Init(config.ArchiveDBPath); err != nil {
		t.Fatalf("重新初始化句柄库失败: %v", err)
	}
	for i, c := range cases {
		read, err := Read(results[i].handle, 0)
		if err != nil || read.Lost || read.Base64 == "" {
			t.Fatalf("%s 重载后取回失败: err=%v lost=%v", c.kind, err, read.Lost)
		}
		got, err := base64.StdEncoding.DecodeString(read.Base64)
		if err != nil {
			t.Fatalf("%s 重载后内容不是合法 base64: %v", c.kind, err)
		}
		if sha256.Sum256(got) != results[i].hash {
			t.Fatalf("%s 重载后字节不一致", c.kind)
		}
	}
	t.Logf("重载后 webp/mp4/mp3 句柄字节一致")
}
