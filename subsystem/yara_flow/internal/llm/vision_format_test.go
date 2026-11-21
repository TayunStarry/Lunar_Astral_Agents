package llm

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestAPIErrorAcceptsStringAndNumberCode(t *testing.T) {
	var numeric APIError
	if err := json.Unmarshal([]byte(`{"code":500,"message":"Invalid base64 value","type":"server_error"}`), &numeric); err != nil {
		t.Fatalf("数字 code 解析失败: %v", err)
	}
	if numeric.Message != "Invalid base64 value" {
		t.Fatalf("message 解析错误: %q", numeric.Message)
	}
	if fmt.Sprint(numeric.Code) != "500" {
		t.Fatalf("code 解析错误: %v", numeric.Code)
	}

	var strCode APIError
	if err := json.Unmarshal([]byte(`{"code":"invalid_request","message":"bad"}`), &strCode); err != nil {
		t.Fatalf("字符串 code 解析失败: %v", err)
	}
	if fmt.Sprint(strCode.Code) != "invalid_request" {
		t.Fatalf("字符串 code 解析错误: %v", strCode.Code)
	}

	var plainString APIError
	if err := json.Unmarshal([]byte(`"service unavailable"`), &plainString); err != nil {
		t.Fatalf("纯字符串错误体解析失败: %v", err)
	}
	if plainString.Message != "service unavailable" {
		t.Fatalf("纯字符串错误体解析错误: %q", plainString.Message)
	}
}

func TestVisionRequestUsesImageURLObject(t *testing.T) {
	req := VisionRequest{
		Model: "demo",
		Messages: []VisionMessage{{
			Role: "user",
			Content: []VisionContent{
				{Type: "text", Text: "describe"},
				{Type: "image_url", ImageURL: &VisionImageURL{URL: "data:image/png;base64,abc"}},
			},
		}},
	}
	data, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if !strings.Contains(body, `"image_url":{"url":"data:image/png;base64,abc"}`) {
		t.Fatalf("image_url 应为标准对象格式，实际: %s", body)
	}
	if strings.Contains(body, `"image_url":"data:`) {
		t.Fatalf("image_url 不应再是裸字符串: %s", body)
	}
}
