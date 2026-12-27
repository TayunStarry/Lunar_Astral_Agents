package selenodebridge

import (
	"testing"

	"LunarSubsystem/SelenodeRuntime/host"
)

func messageWithPart(part map[string]any) []any {
	return []any{map[string]any{
		"role":    "user",
		"content": []any{part},
	}}
}

func normalizedPart(t *testing.T, part map[string]any) map[string]any {
	t.Helper()
	out, err := normalizeMessages(messageWithPart(part))
	if err != nil {
		t.Fatalf("normalizeMessages: %v", err)
	}
	msgs := out.([]any)
	content := msgs[0].(map[string]any)["content"].([]any)
	return content[0].(map[string]any)
}

// testBaseURL 测试用的本机服务根地址：迁移后地址由宿主注入，测试里显式固定。
const testBaseURL = "http://127.0.0.1:8123"

func TestNormalizeRelativeImageKeepsURL(t *testing.T) {
	t.Cleanup(host.SwapBaseURL(testBaseURL))
	part := normalizedPart(t, map[string]any{"type": "image_url", "image_url": "/file/read/multimedia/a.png"})
	payload := part["image_url"].(map[string]any)
	want := testBaseURL + "/file/read/multimedia/a.png"
	if payload["url"] != want {
		t.Fatalf("url = %v, want %v", payload["url"], want)
	}
	if _, exists := payload["max_edge"]; exists {
		t.Fatalf("不应再注入 max_edge: %v", payload["max_edge"])
	}
}

func TestNormalizeCarriesHandle(t *testing.T) {
	part := normalizedPart(t, map[string]any{
		"type":      "image_url",
		"handle":    "@I.001",
		"image_url": "http://example.com/a.png",
	})
	payload := part["image_url"].(map[string]any)
	if payload["url"] != "http://example.com/a.png" {
		t.Fatalf("绝对地址被改写: %v", payload["url"])
	}
	if payload["handle"] != "@I.001" {
		t.Fatalf("handle = %v", payload["handle"])
	}
}

// TestNormalizeCarriesImageDetail 钉住 image_url.detail 原样透传：
// 细节档位（如 low = 缩略图档）由原生媒体层据此定档，Go 侧不注入 max_edge。
func TestNormalizeCarriesImageDetail(t *testing.T) {
	part := normalizedPart(t, map[string]any{
		"type":      "image_url",
		"image_url": map[string]any{"url": "http://example.com/a.png", "detail": "low"},
	})
	payload := part["image_url"].(map[string]any)
	if payload["detail"] != "low" {
		t.Fatalf("detail = %v, want low", payload["detail"])
	}
	if _, exists := payload["max_edge"]; exists {
		t.Fatalf("不应再注入 max_edge: %v", payload["max_edge"])
	}
}

func TestNormalizeVideoKeepsURLAndHandle(t *testing.T) {
	t.Cleanup(host.SwapBaseURL(testBaseURL))
	part := normalizedPart(t, map[string]any{
		"type":  "video",
		"video": map[string]any{"url": "/file/read/multimedia/a.mp4", "handle": "@V.001"},
	})
	payload := part["video"].(map[string]any)
	if payload["url"] != testBaseURL+"/file/read/multimedia/a.mp4" {
		t.Fatalf("url = %v", payload["url"])
	}
	if payload["handle"] != "@V.001" {
		t.Fatalf("handle = %v", payload["handle"])
	}
	if _, exists := payload["max_edge"]; exists {
		t.Fatalf("不应再注入 max_edge: %v", payload["max_edge"])
	}
	if _, exists := payload["frames"]; exists {
		t.Fatalf("不应再注入 frames: %v", payload["frames"])
	}
	if _, exists := payload["fps"]; exists {
		t.Fatalf("不应再注入 fps: %v", payload["fps"])
	}
}
