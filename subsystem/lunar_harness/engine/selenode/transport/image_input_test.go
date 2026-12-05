package transport

import (
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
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

func TestNormalizeRelativeImageKeepsURL(t *testing.T) {
	part := normalizedPart(t, map[string]any{"type": "image_url", "image_url": "/file/read/multimedia/a.png"})
	payload := part["image_url"].(map[string]any)
	want := config.LocalBaseURL() + "/file/read/multimedia/a.png"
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

func TestNormalizeVideoKeepsURLAndHandle(t *testing.T) {
	part := normalizedPart(t, map[string]any{
		"type":  "video",
		"video": map[string]any{"url": "/file/read/multimedia/a.mp4", "handle": "@V.001"},
	})
	payload := part["video"].(map[string]any)
	if payload["url"] != config.LocalBaseURL()+"/file/read/multimedia/a.mp4" {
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
