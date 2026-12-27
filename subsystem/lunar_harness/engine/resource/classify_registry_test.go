package resource

// classify_registry_test.go 分类注册表回归：AVIF/HEIC/HEIF 覆盖、静态 WebP 兜底为 I。

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClassifyRegistryCoversModernImages(t *testing.T) {
	for _, tc := range []struct {
		ext  string
		mime string
	}{
		{".avif", "image/avif"},
		{".heic", "image/heic"},
		{".heif", "image/heif"},
		{".webp", "image/webp"},
	} {
		if got := KindOfExt(tc.ext); got != KindImage {
			t.Errorf("KindOfExt(%s) = %q，期望 %s", tc.ext, got, KindImage)
		}
		if !IsMediaExtension(tc.ext) {
			t.Errorf("IsMediaExtension(%s) 应为 true", tc.ext)
		}
		if got := mimeOfExt(tc.ext); got != tc.mime {
			t.Errorf("mimeOfExt(%s) = %q，期望 %q", tc.ext, got, tc.mime)
		}
		if mime, _ := kindFromMIME(tc.mime); mime == "" {
			t.Errorf("kindFromMIME(%s) 未登记", tc.mime)
		}
	}
	for ext, label := range map[string]string{".avif": "图片", ".heic": "图片", ".heif": "图片"} {
		if got := KindLabel(KindOfExt(ext)); got != label {
			t.Errorf("KindLabel(%s) = %q，期望 %q", ext, got, label)
		}
	}
}

// TestDetectStorageKindStaticWebPStaysImage 扩展名兜底与本地静态 WebP/GIF 都不得误升为动图
func TestDetectStorageKindStaticWebPStaysImage(t *testing.T) {
	if got := kindFromExtension(".webp"); got != KindImage {
		t.Fatalf("webp 扩展名兜底应为静态图 I，实际 %q", got)
	}
	dir := t.TempDir()
	webp := filepath.Join(dir, "static.webp")
	if err := os.WriteFile(webp, sampleWebP(false), 0o644); err != nil {
		t.Fatal(err)
	}
	res := DetectStorageKind(ClassifyInput{SourceKind: SourceKindPath, Source: webp, Name: "static.webp", LocalPath: webp})
	if res.Kind != KindImage {
		t.Errorf("静态 WebP 应归 I，实际 %s（basis=%s）", res.Kind, res.Basis)
	}
	anim := filepath.Join(dir, "anim.webp")
	if err := os.WriteFile(anim, sampleWebP(true), 0o644); err != nil {
		t.Fatal(err)
	}
	res = DetectStorageKind(ClassifyInput{SourceKind: SourceKindPath, Source: anim, Name: "anim.webp", LocalPath: anim})
	if res.Kind != KindAnimated {
		t.Errorf("带 ANIM 的 WebP 应归 G，实际 %s（basis=%s）", res.Kind, res.Basis)
	}
}
