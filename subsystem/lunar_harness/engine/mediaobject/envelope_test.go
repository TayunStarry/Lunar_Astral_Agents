package mediaobject

// envelope_test.go 校验信封引用形态：本机读取路由放行，普通相对路径仍拒绝。

import (
	"strings"
	"testing"
)

// TestValidateEnvelopeLocalReadRoute 手机端与历史缓存提交的 /file/read/ 裸路径必须有效。
func TestValidateEnvelopeLocalReadRoute(t *testing.T) {
	accepted := []string{
		"/file/read/multimedia/2a8a301d351b1b6.jpg",
		"file/read/multimedia/2a8a301d351b1b6.jpg",
		"/file/miniature/multimedia/2a8a301d351b1b6.jpg",
		"file/miniature/multimedia/2a8a301d351b1b6.jpg",
	}
	for _, raw := range accepted {
		envelope := &Envelope{
			Type: EnvelopeImageStatic,
			ImageStatic: &ImageStaticPayload{Ref: Ref{
				Source: SourceClientUpload,
				URL:    raw,
				MIME:   "image/jpeg",
			}},
		}
		if _, _, err := ValidateEnvelope(envelope); err != nil {
			t.Fatalf("本机读取路由 %q 应通过校验，实际: %v", raw, err)
		}
	}
}

// TestValidateEnvelopeRejectsRelativePath 普通相对路径仍视为无法识别的引用。
func TestValidateEnvelopeRejectsRelativePath(t *testing.T) {
	envelope := &Envelope{
		Type: EnvelopeImageStatic,
		ImageStatic: &ImageStaticPayload{Ref: Ref{
			Source: SourceClientUpload,
			URL:    "multimedia/2a8a301d351b1b6.jpg",
			MIME:   "image/jpeg",
		}},
	}
	_, _, err := ValidateEnvelope(envelope)
	if err == nil {
		t.Fatal("普通相对路径不应通过校验")
	}
	if !strings.Contains(err.Error(), "无法识别的引用") {
		t.Fatalf("错误信息应说明无法识别的引用，实际: %v", err)
	}
}
