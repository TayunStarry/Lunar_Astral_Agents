package platform

import (
	"testing"
	"time"
)

func TestSplitSentencesEmpty(t *testing.T) {
	result := SplitSentences("")
	if len(result) != 0 {
		t.Errorf("空文本应返回空切片, 实际 %v", result)
	}
}

func TestSplitSentencesWhitespace(t *testing.T) {
	result := SplitSentences("   ")
	if len(result) != 0 {
		t.Errorf("纯空白应返回空切片, 实际 %v", result)
	}
}

func TestSplitSentencesSingle(t *testing.T) {
	result := SplitSentences("你好")
	if len(result) != 1 {
		t.Fatalf("预期1句, 实际 %d: %v", len(result), result)
	}
	if result[0] != "你好" {
		t.Errorf("预期 '你好', 实际 '%s'", result[0])
	}
}

func TestSplitSentencesByPeriod(t *testing.T) {
	result := SplitSentences("今天天气真好啊阳光明媚。适合出去散步玩耍呢。")
	if len(result) != 2 {
		t.Fatalf("预期2句, 实际 %d: %v", len(result), result)
	}
}

func TestSplitSentencesByExclamation(t *testing.T) {
	result := SplitSentences("今天真是太棒了呀！真的吗我不相信！")
	if len(result) != 2 {
		t.Fatalf("预期2句, 实际 %d: %v", len(result), result)
	}
}

func TestSplitSentencesByQuestion(t *testing.T) {
	result := SplitSentences("你今天吃饭了没有呀？今天打算去哪里玩呢？")
	if len(result) != 2 {
		t.Fatalf("预期2句, 实际 %d: %v", len(result), result)
	}
}

func TestSplitSentencesBySemicolon(t *testing.T) {
	result := SplitSentences("这是第一个很重要的要点；这是第二个关键的点；这是第三个核心的点")
	if len(result) != 3 {
		t.Fatalf("预期3句, 实际 %d: %v", len(result), result)
	}
}

func TestSplitSentencesByNewline(t *testing.T) {
	result := SplitSentences("第一行的内容在这里哦\n第二行的内容在这里呀\n第三行的内容在这里啦")
	if len(result) != 3 {
		t.Fatalf("预期3句, 实际 %d: %v", len(result), result)
	}
}

func TestSplitSentencesMixed(t *testing.T) {
	result := SplitSentences("你好啊我的好朋友！最近过得还好吗怎么样？今天天气真的很不错呢。")
	if len(result) != 3 {
		t.Fatalf("预期3句, 实际 %d: %v", len(result), result)
	}
}

func TestSplitSentencesShortMerge(t *testing.T) {
	result := SplitSentences("嗯。好的呀。真的非常感谢你啦。不用这么客气啦。")
	if len(result) < 2 {
		t.Fatalf("短句应合并, 预期至少2句, 实际 %d: %v", len(result), result)
	}
}

func TestSplitSentencesPunctuationOnly(t *testing.T) {
	result := SplitSentences("！！！？？？")
	if len(result) != 0 {
		t.Errorf("纯标点应返回空切片, 实际 %v", result)
	}
}

func TestIsWebPValid(t *testing.T) {
	data := []byte("RIFF\x00\x00\x00\x00WEBP")
	if !IsWebP(data) {
		t.Error("应识别为 WebP 格式")
	}
}

func TestIsWebPTooShort(t *testing.T) {
	data := []byte("RIFF")
	if IsWebP(data) {
		t.Error("太短的数据不应识别为 WebP")
	}
}

func TestIsWebPInvalid(t *testing.T) {
	data := []byte("RIFF\x00\x00\x00\x00XXXX")
	if IsWebP(data) {
		t.Error("非 WebP 格式不应识别为 WebP")
	}
}

func TestIsWebPPNG(t *testing.T) {
	// PNG header: 89 50 4E 47
	data := []byte("\x89PNG\r\n\x1a\n")
	if IsWebP(data) {
		t.Error("PNG 不应识别为 WebP")
	}
}

func TestIsWebPJPEG(t *testing.T) {
	data := []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00")
	if IsWebP(data) {
		t.Error("JPEG 不应识别为 WebP")
	}
}

func TestSplitDelayRange(t *testing.T) {
	for i := 0; i < 100; i++ {
		d := SplitDelay(100, 200)
		if d < 100*time.Millisecond || d > 200*time.Millisecond {
			t.Errorf("延迟应在[100ms,200ms]内, 实际 %v", d)
		}
	}
}

func TestGenerateMessageIDNotEmpty(t *testing.T) {
	id := GenerateMessageID()
	if id == "" {
		t.Error("消息ID不应为空")
	}
}

func TestGenerateMessageIDPrefix(t *testing.T) {
	id := GenerateMessageID()
	if len(id) < 2 || id[0] != 'm' {
		t.Errorf("消息ID应以 'm' 开头, 实际 %s", id)
	}
}

func TestNowMillisecondsPositive(t *testing.T) {
	ts := NowMilliseconds()
	if ts <= 0 {
		t.Errorf("时间戳应为正数, 实际 %d", ts)
	}
}

func TestExtractSegmentsString(t *testing.T) {
	result := ExtractSegments("hello")
	if len(result) != 1 {
		t.Fatalf("预期1个segment, 实际 %d", len(result))
	}
	seg, ok := result[0].(map[string]any)
	if !ok {
		t.Fatal("segment 应为 map")
	}
	if seg["type"] != "text" || seg["text"] != "hello" {
		t.Errorf("unexpected segment: %v", seg)
	}
}

func TestExtractSegmentsSlice(t *testing.T) {
	input := []any{
		map[string]any{"type": "text", "text": "hi"},
	}
	result := ExtractSegments(input)
	if len(result) != 1 {
		t.Fatalf("预期1个segment, 实际 %d", len(result))
	}
}

func TestExtractSegmentsNil(t *testing.T) {
	result := ExtractSegments(nil)
	if len(result) != 0 {
		t.Errorf("nil 输入应返回空切片, 实际 %v", result)
	}
}

func TestExtractRawContentString(t *testing.T) {
	result := ExtractRawContent("hello world")
	if result != "hello world" {
		t.Errorf("预期 'hello world', 实际 '%s'", result)
	}
}

func TestExtractRawContentSegments(t *testing.T) {
	input := []any{
		map[string]any{"type": "text", "text": "hello"},
		map[string]any{"type": "image", "url": "x"},
		map[string]any{"type": "text", "text": "world"},
	}
	result := ExtractRawContent(input)
	if result != "helloworld" {
		t.Errorf("预期 'helloworld', 实际 '%s'", result)
	}
}

func TestExtractRawContentNoText(t *testing.T) {
	input := []any{
		map[string]any{"type": "image", "url": "x"},
	}
	result := ExtractRawContent(input)
	if result != "" {
		t.Errorf("预期空字符串, 实际 '%s'", result)
	}
}

// 适配器发来的 message_id 可能是 JSON 数字，回复引用图片时要能还原被回复消息ID
func TestReplyComponentNumericMessageID(t *testing.T) {
	segments := []any{
		map[string]any{
			"type":       "reply",
			"message_id": float64(123456789),
			"sender_id":  float64(42),
		},
		map[string]any{
			"type": "text",
			"text": "看看这是谁",
		},
	}

	msg, err := ProcessMessageSegments(segments)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if msg.ReplyMessageID != "123456789" {
		t.Fatalf("ReplyMessageID = %q, want 123456789", msg.ReplyMessageID)
	}
	if msg.ReplySenderID != "42" {
		t.Fatalf("ReplySenderID = %q, want 42", msg.ReplySenderID)
	}
}

// @别人只能是别人：at 段的 QQ 不等于 bot 自己时，绝不能把 IsAtMe 置真。
func TestProcessMessageSegments_AtOtherIsNotAtMe(t *testing.T) {
	oldBotQQ := cfg.BotQQ
	cfg.BotQQ = "10000001"
	defer func() { cfg.BotQQ = oldBotQQ }()

	segments := []any{
		map[string]any{"type": "text", "text": "@张三 "},
		map[string]any{"type": "at", "qq": "3574679280"},
		map[string]any{"type": "text", "text": " 你好"},
	}
	msg, err := ProcessMessageSegments(segments)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if msg.IsAtMe {
		t.Fatal("@别人不应该被判成 @自己")
	}
	if len(msg.AtUsers) != 1 || msg.AtUsers[0] != "3574679280" {
		t.Fatalf("AtUsers = %v, want [3574679280]", msg.AtUsers)
	}
}

// bot QQ 未配置 + at 段没有 qq（老适配器/仅昵称）时，不能拿空串互相比出 @自己。
func TestProcessMessageSegments_EmptyAtQQNeverMatchesEmptyBotQQ(t *testing.T) {
	oldBotQQ := cfg.BotQQ
	cfg.BotQQ = ""
	defer func() { cfg.BotQQ = oldBotQQ }()

	segments := []any{
		map[string]any{"type": "text", "text": "@张三 你好"},
		map[string]any{"type": "at", "name": "张三"},
	}
	msg, err := ProcessMessageSegments(segments)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if msg.IsAtMe {
		t.Fatal("空 QQ 不能被当成 bot 自己")
	}
	if len(msg.AtUsers) != 0 {
		t.Fatalf("AtUsers 不应包含空 ID, got %v", msg.AtUsers)
	}
}

func TestProcessMessageSegments_AtMeAndNumericQQ(t *testing.T) {
	oldBotQQ := cfg.BotQQ
	cfg.BotQQ = "10000001"
	defer func() { cfg.BotQQ = oldBotQQ }()

	segments := []any{
		map[string]any{"type": "at", "qq": float64(10000001)},
		map[string]any{"type": "text", "text": " 在吗"},
	}
	msg, err := ProcessMessageSegments(segments)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if !msg.IsAtMe {
		t.Fatal("数字类型的 qq 段应能识别为 @自己")
	}
	if len(msg.AtUsers) != 1 || msg.AtUsers[0] != "10000001" {
		t.Fatalf("AtUsers = %v, want [10000001]", msg.AtUsers)
	}
}

// @全体成员 包含 bot 自己，必须同时算 @我，否则"被@必回复"不会触发。
func TestProcessMessageSegments_AtAllIsAlsoAtMe(t *testing.T) {
	segments := []any{
		map[string]any{"type": "text", "text": "@all "},
		map[string]any{"type": "at", "qq": "all"},
		map[string]any{"type": "text", "text": " 组队来人"},
	}
	msg, err := ProcessMessageSegments(segments)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if !msg.IsAtAll {
		t.Fatal("@全体成员应标记 IsAtAll")
	}
	if !msg.IsAtMe {
		t.Fatal("@全体成员应同时算作 @自己")
	}
	// 文本段里的 "@all" 与 at 段是同一个事件，正文不能出现两遍
	if msg.Content != "@全体成员 组队来人" {
		t.Errorf("Content = %q, want %q", msg.Content, "@全体成员 组队来人")
	}
	if len(msg.AtUsers) != 1 {
		t.Errorf("AtUsers = %v, want 只有一个 all", msg.AtUsers)
	}
}

// 适配器把一次艾特全体发成两个 at 段（qq=all + 只有名字）时，也只算一个全体。
func TestProcessMessageSegments_AtAllDuplicateSegments(t *testing.T) {
	segments := []any{
		map[string]any{"type": "at", "qq": "all"},
		map[string]any{"type": "at", "qq": "", "name": "all"},
		map[string]any{"type": "text", "text": " 来打游戏"},
	}
	msg, err := ProcessMessageSegments(segments)
	if err != nil {
		t.Fatalf("解析消息失败: %v", err)
	}
	if !msg.IsAtAll || !msg.IsAtMe {
		t.Fatal("两个段都应归并成一次 @全体成员")
	}
	if msg.Content != "@全体成员 来打游戏" {
		t.Errorf("Content = %q, want %q", msg.Content, "@全体成员 来打游戏")
	}
}
