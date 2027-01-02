package app

// agent_envelope_compat_test.go /agent 入口的 OpenAI 图像折算：
// image_url 必须变成专用信封、纯文本请求逐字节不变、缺 url 直接报错。

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"path/filepath"
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/engine/config"
	"LunarSubsystem/LunarHarness/engine/resource"
)

// contentItem 取归一化结果里第 index 条消息的 content 数组。
func contentItem(t *testing.T, raw json.RawMessage, messageIndex int) []map[string]any {
	t.Helper()
	var messages []struct {
		Content []map[string]any `json:"content"`
	}
	if err := json.Unmarshal(raw, &messages); err != nil {
		t.Fatalf("归一化结果不是合法消息数组: %v\n%s", err, raw)
	}
	if messageIndex >= len(messages) {
		t.Fatalf("消息数不足: %d\n%s", len(messages), raw)
	}
	return messages[messageIndex].Content
}

func TestNormalizeOpenAIImagePart(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[
		{"type":"text","text":"这张图里是什么？"},
		{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo=","detail":"high"}}
	]}]`)

	normalized, err := normalizeOpenAIImageParts(input)
	if err != nil {
		t.Fatalf("归一化失败: %v", err)
	}
	items := contentItem(t, normalized, 0)
	if len(items) != 2 {
		t.Fatalf("内容项数 = %d，期望 2: %s", len(items), normalized)
	}
	if items[0]["type"] != "text" || items[0]["text"] != "这张图里是什么？" {
		t.Fatalf("文本项被改动: %+v", items[0])
	}
	if items[1]["type"] != "image_static" {
		t.Fatalf("图片项类型 = %v，期望 image_static", items[1]["type"])
	}
	payload, ok := items[1]["image_static"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 image_static 专用载荷: %+v", items[1])
	}
	if payload["source"] != "client_upload" {
		t.Fatalf("来源 = %v，期望 client_upload", payload["source"])
	}
	if payload["mime"] != "image/png" {
		t.Fatalf("MIME = %v，期望 image/png", payload["mime"])
	}
	if !strings.HasPrefix(payload["url"].(string), "data:image/png;base64,") {
		t.Fatalf("引用被改动: %v", payload["url"])
	}
	if _, exists := items[1]["image_url"]; exists {
		t.Fatalf("折算后不应保留 image_url: %+v", items[1])
	}
}

// 动图在 /agent 里没有可用形态（只有 G 句柄，端点没有视觉工具），必须当场说明。
func TestNormalizeRejectsAnimatedByDeclaredMIME(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[
		{"type":"image_url","image_url":{"url":"data:image/gif;base64,R0lGODlhAQABAAAAACw="}}
	]}]`)

	_, err := normalizeOpenAIImageParts(input)
	if err == nil {
		t.Fatal("声明的动图应直接报错")
	}
	if !strings.Contains(err.Error(), "动图") {
		t.Fatalf("错误信息未说明是动图: %v", err)
	}
}

func TestNormalizeOpenAIImageStringForm(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[
		{"type":"image_url","image_url":"https://example.com/a.png"}
	]}]`)

	normalized, err := normalizeOpenAIImageParts(input)
	if err != nil {
		t.Fatalf("归一化失败: %v", err)
	}
	items := contentItem(t, normalized, 0)
	payload := items[0]["image_static"].(map[string]any)
	if payload["url"] != "https://example.com/a.png" {
		t.Fatalf("引用 = %v", payload["url"])
	}
	if payload["name"] != "a.png" {
		t.Fatalf("文件名 = %v，期望 a.png", payload["name"])
	}
}

func TestNormalizeKeepsTextOnlyRequest(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":"你好"},{"role":"assistant","content":"在的"}]`)

	normalized, err := normalizeOpenAIImageParts(input)
	if err != nil {
		t.Fatalf("归一化失败: %v", err)
	}
	if !bytes.Equal(normalized, input) {
		t.Fatalf("纯文本请求不应被重编码:\n前 %s\n后 %s", input, normalized)
	}
}

func TestNormalizeRejectsImageWithoutURL(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[{"type":"image_url","image_url":{}}]}]`)
	if _, err := normalizeOpenAIImageParts(input); err == nil {
		t.Fatal("缺少 url 应报错")
	}
}

// 折算之后仍由信封校验把关：旧信封在这里被明确拒绝，而不是静默丢图返回 200。
func TestPrepareAgentMessagesRejectsUnreceivedEnvelope(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[
		{"type":"text","text":"看这个视频"},
		{"type":"video_url","video_url":{"url":"https://example.com/a.mp4"}}
	]}]`)

	if _, err := prepareAgentMessages(input); err == nil {
		t.Fatal("被丢弃的信封应让请求失败")
	} else if !strings.Contains(err.Error(), "媒体信封未被接收") {
		t.Fatalf("错误信息未说明原因: %v", err)
	}
}

// 端到端的入口验收：OpenAI image_url 折算后真的落盘成资源并拿到句柄。
func TestPrepareAgentMessagesAdmitsOpenAIImage(t *testing.T) {
	setupAgentEnvelopeTest(t)
	dataURI := tinyPNGDataURI(t)
	input := json.RawMessage(`[{"role":"user","content":[
		{"type":"text","text":"这张图里是什么？"},
		{"type":"image_url","image_url":{"url":"` + dataURI + `"}}
	]}]`)

	prepared, err := prepareAgentMessages(input)
	if err != nil {
		t.Fatalf("准备失败: %v", err)
	}
	var messages []struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL *struct {
				URL    string `json:"url"`
				Handle string `json:"handle"`
			} `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(prepared, &messages); err != nil {
		t.Fatalf("清洗结果不是合法消息数组: %v\n%s", err, prepared)
	}
	if len(messages) != 1 || len(messages[0].Content) != 2 {
		t.Fatalf("内容项数量异常: %s", prepared)
	}
	image := messages[0].Content[1]
	if image.Type != "image_url" || image.ImageURL == nil {
		t.Fatalf("图片项未进入模型上下文: %+v", image)
	}
	if !strings.HasPrefix(image.ImageURL.Handle, "@I.") {
		t.Fatalf("未生成图片句柄: %+v", image.ImageURL)
	}
	if !strings.Contains(image.ImageURL.URL, "/file/read/") {
		t.Fatalf("图片引用未指向内容仓库: %+v", image.ImageURL)
	}
	if strings.Contains(messages[0].Content[0].Text, "未能接收") {
		t.Fatalf("不应出现丢弃占位: %s", messages[0].Content[0].Text)
	}
}

// Responses 形态的 input_image 与 Anthropic 形态的 image.source 都必须被认出来：
// 认不出就等于让模型对着看不见的图回答，这正是「视觉瞎了」的来源。
func TestNormalizeThirdPartyImageShapes(t *testing.T) {
	cases := []struct {
		name  string
		part  string
		want  string
		mime  string
		field string
	}{
		{
			name:  "responses 对象形态",
			part:  `{"type":"input_image","image_url":{"url":"data:image/jpeg;base64,/9j/4AAQ"}}`,
			want:  "data:image/jpeg;base64,/9j/4AAQ",
			mime:  "image/jpeg",
			field: "url",
		},
		{
			name:  "responses 字符串形态",
			part:  `{"type":"input_image","image_url":"https://example.com/b.jpg"}`,
			want:  "https://example.com/b.jpg",
			mime:  "",
			field: "url",
		},
		{
			name:  "anthropic base64",
			part:  `{"type":"image","source":{"type":"base64","media_type":"image/webp","data":"UklGRg=="}}`,
			want:  "data:image/webp;base64,UklGRg==",
			mime:  "image/webp",
			field: "url",
		},
		{
			name:  "anthropic url",
			part:  `{"type":"image","source":{"type":"url","url":"https://example.com/c.png"}}`,
			want:  "https://example.com/c.png",
			mime:  "",
			field: "url",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			input := json.RawMessage(`[{"role":"user","content":[` + testCase.part + `]}]`)
			normalized, err := normalizeOpenAIImageParts(input)
			if err != nil {
				t.Fatalf("归一化失败: %v", err)
			}
			items := contentItem(t, normalized, 0)
			if items[0]["type"] != "image_static" {
				t.Fatalf("类型 = %v，期望 image_static", items[0]["type"])
			}
			payload := items[0]["image_static"].(map[string]any)
			if payload[testCase.field] != testCase.want {
				t.Fatalf("引用 = %v，期望 %v", payload[testCase.field], testCase.want)
			}
			if testCase.mime != "" && payload["mime"] != testCase.mime {
				t.Fatalf("MIME = %v，期望 %v", payload["mime"], testCase.mime)
			}
		})
	}
}

// Anthropic 的 file 来源指向它自家文件库，本端点无从读取，必须明确拒绝。
func TestNormalizeRejectsAnthropicFileSource(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[
		{"type":"image","source":{"type":"file","file_id":"file_123"}}
	]}]`)
	_, err := normalizeOpenAIImageParts(input)
	if err == nil {
		t.Fatal("file 来源应报错")
	}
	if !strings.Contains(err.Error(), "messages[0].content[0]") {
		t.Fatalf("错误信息未定位到内容项: %v", err)
	}
}

// input_text 要折成模板认的 text，否则 Responses 客户端的文字与图片会一起消失。
func TestNormalizeInputTextBecomesText(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[{"type":"input_text","text":"说点什么"}]}]`)
	normalized, err := normalizeOpenAIImageParts(input)
	if err != nil {
		t.Fatalf("归一化失败: %v", err)
	}
	items := contentItem(t, normalized, 0)
	if items[0]["type"] != "text" || items[0]["text"] != "说点什么" {
		t.Fatalf("input_text 未折算: %+v", items[0])
	}
}

// 认不出的内容类型必须报 400：静默跳过就是让调用方以为图进来了。
func TestPrepareAgentMessagesRejectsUnknownPartType(t *testing.T) {
	input := json.RawMessage(`[{"role":"user","content":[
		{"type":"text","text":"描述画面内容"},
		{"type":"image_blob","image_blob":{"data":"AAAA"}}
	]}]`)

	_, err := prepareAgentMessages(input)
	if err == nil {
		t.Fatal("未知内容类型应报错")
	}
	if !strings.Contains(err.Error(), "image_blob") || !strings.Contains(err.Error(), "第 2 项") {
		t.Fatalf("错误信息未指出具体内容项: %v", err)
	}
}

// setupAgentEnvelopeTest 把内容仓库指向临时目录，避免污染真实资源库。
func setupAgentEnvelopeTest(t *testing.T) {
	t.Helper()
	originalDir, originalDB := config.LocalDir, config.ArchiveDBPath
	config.LocalDir = t.TempDir()
	config.ArchiveDBPath = filepath.Join(config.LocalDir, "database", "db", "handles.db")
	t.Cleanup(func() {
		_ = resource.Close()
		config.LocalDir, config.ArchiveDBPath = originalDir, originalDB
	})
	if err := resource.Init(config.ArchiveDBPath); err != nil {
		t.Fatalf("初始化句柄库失败: %v", err)
	}
}

// tinyPNGDataURI 生成一张 1×1 PNG 的 data URI（真实字节，能过魔数校验）。
func tinyPNGDataURI(t *testing.T) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatalf("生成测试图片失败: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buffer.Bytes())
}
