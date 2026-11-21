package processor

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/config"
	"YaraFlow/internal/processor/types"
	"YaraFlow/internal/tts"
)

type fakeSpeech struct {
	requests   []tts.Request
	err        error
	audio      []byte
	delay      time.Duration // 人为模拟合成耗时
	finishedAt time.Time     // 最后一次合成返回的时刻
}

func (f *fakeSpeech) Name() string { return "fake" }

func (f *fakeSpeech) Synthesize(_ context.Context, req tts.Request) (*tts.Result, error) {
	f.requests = append(f.requests, req)
	if f.err != nil {
		return nil, f.err
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	f.finishedAt = time.Now()
	audio := f.audio
	if len(audio) == 0 {
		audio = makeTestWAV(req.Text)
	}
	return &tts.Result{Audio: audio, Format: "wav"}, nil
}

func makeTestWAV(text string) []byte {
	pcm := []byte(text)
	if len(pcm) == 0 {
		pcm = []byte("x")
	}
	header := make([]byte, 44)
	copy(header[0:4], "RIFF")
	binary.LittleEndian.PutUint32(header[4:8], uint32(36+len(pcm)))
	copy(header[8:12], "WAVE")
	copy(header[12:16], "fmt ")
	binary.LittleEndian.PutUint32(header[16:20], 16)
	binary.LittleEndian.PutUint16(header[20:22], 1)
	binary.LittleEndian.PutUint16(header[22:24], 1)
	binary.LittleEndian.PutUint32(header[24:28], 32000)
	binary.LittleEndian.PutUint32(header[28:32], 64000)
	binary.LittleEndian.PutUint16(header[32:34], 2)
	binary.LittleEndian.PutUint16(header[34:36], 16)
	copy(header[36:40], "data")
	binary.LittleEndian.PutUint32(header[40:44], uint32(len(pcm)))
	return append(header, pcm...)
}

type fakeTranslator struct {
	calls  int
	result string
	err    error
}

func (f *fakeTranslator) Translate(_ context.Context, _ string, source, target string) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	if f.result == "" {
		return source + "->" + target, nil
	}
	return f.result, nil
}

// partialTranslator 首段成功、后续失败，用于验证“部分失败只发成功段”。
type partialTranslator struct {
	calls int
	first string
}

func (p *partialTranslator) Translate(_ context.Context, _ string, _, _ string) (string, error) {
	p.calls++
	if p.calls == 1 {
		return p.first, nil
	}
	return "", errors.New("later segment failed")
}

func TestVoiceOutputSynthesizesReplyAfterIntent(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{}
	v := &voiceOutput{
		provider:        speech,
		translator:      translator,
		config:          config.TTSConfig{Speed: 1},
		defaultLanguage: "zh",
	}
	audio, format, language, err := v.Synthesize(context.Background(), "你好，今天过得怎么样？", &types.VoiceRequest{
		Requested: true,
		Language:  "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(audio) == 0 || format != "wav" || language != "zh" {
		t.Fatalf("audio=%d format=%s language=%s", len(audio), format, language)
	}
	if len(speech.requests) != 1 || speech.requests[0].Text != "你好，今天过得怎么样？" || speech.requests[0].Language != "zh" {
		t.Fatalf("tts requests = %+v", speech.requests)
	}
	if translator.calls != 0 {
		t.Fatalf("translator calls = %d, want 0", translator.calls)
	}
}

func TestVoiceOutputTranslatesWhenLanguageMismatch(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{result: "こんにちは、今日はどうですか？"}
	v := &voiceOutput{
		provider:   speech,
		translator: translator,
		config:     config.TTSConfig{},
	}
	_, _, language, err := v.Synthesize(context.Background(), "你好，今天怎么样？", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	})
	if err != nil {
		t.Fatal(err)
	}
	if language != "ja" {
		t.Fatalf("language = %s", language)
	}
	if translator.calls != 1 {
		t.Fatalf("translator calls = %d", translator.calls)
	}
	if speech.requests[0].Text != "こんにちは、今日はどうですか？" || speech.requests[0].Language != "ja" {
		t.Fatalf("tts request = %+v", speech.requests[0])
	}
}

func TestVoiceOutputLanguageOverride(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{result: "Hello, how are you?"}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}, defaultLanguage: "zh"}
	_, _, language, err := v.Synthesize(context.Background(), "你好吗？", &types.VoiceRequest{
		Requested: true,
		Language:  "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if language != "en" || translator.calls != 1 || speech.requests[0].Language != "en" {
		t.Fatalf("language=%s translator=%d request=%+v", language, translator.calls, speech.requests[0])
	}
}

// 翻译失败时不能拿 ja 音色念中文：该段直接跳过，整轮失败由调用方降级成文字。
func TestVoiceOutputSkipsWhenTranslationFails(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{err: errors.New("model unavailable")}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}}
	_, _, _, err := v.Synthesize(context.Background(), "你好吗？", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	})
	if !errors.Is(err, errVoiceSkipped) {
		t.Fatalf("err = %v, want errVoiceSkipped", err)
	}
	if len(speech.requests) != 0 {
		t.Fatalf("翻译失败的段落不应送去合成: %+v", speech.requests)
	}
	if reason := voiceFallbackReason(err); reason != "translate_failed" {
		t.Fatalf("reason = %s, want translate_failed", reason)
	}
}

// 没有翻译资产时同样跳过，不能退回“目标语语音念原文”。
func TestVoiceOutputSkipsWhenTranslatorMissing(t *testing.T) {
	speech := &fakeSpeech{}
	v := &voiceOutput{provider: speech, config: config.TTSConfig{}}
	_, _, _, err := v.Synthesize(context.Background(), "你好吗？", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	})
	if !errors.Is(err, errVoiceSkipped) {
		t.Fatalf("err = %v, want errVoiceSkipped", err)
	}
	if len(speech.requests) != 0 {
		t.Fatalf("无译文时不应合成: %+v", speech.requests)
	}
}

// 部分失败：只发出成功的段，失败段既不合成也不拼进语音消息。
func TestVoiceOutputSkipsOnlyFailedSegment(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &partialTranslator{first: "こんにちは今日はとてもいい天気で公園へ散歩に行くのはどうかな"}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}}
	result, err := v.SynthesizeProgressive(
		context.Background(),
		"你好。今天天气很好。明天我们一起去公园散步好不好？记得带伞。晚上早点休息哦。路上小心一点。",
		&types.VoiceRequest{Requested: true, Language: "ja"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(speech.requests) == 0 {
		t.Fatalf("成功段应合成语音, requests=%+v", speech.requests)
	}
	for _, req := range speech.requests {
		if req.Language != "ja" || strings.Contains(req.Text, "你好") || strings.Contains(req.Text, "路上小心") {
			t.Fatalf("失败段不应念中文: %+v", req)
		}
	}
	if result.Pieces != len(speech.requests) || strings.Contains(result.MessageText, "路上小心") {
		t.Fatalf("pieces=%d message=%q", result.Pieces, result.MessageText)
	}
}

// 本轮预算快耗尽时，语音阶段不能跟着立刻超时：翻译引擎需要自己的启动预算。
func TestVoiceStageContextDetachesFromExpiredBudget(t *testing.T) {
	expiring, cancelExpiring := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancelExpiring()
	time.Sleep(20 * time.Millisecond)

	ctx, cancel := voiceStageContext(expiring, 5*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		t.Fatalf("预算耗尽时语音应拿到独立超时，实际 %v", err)
	}

	// 正常轮次仍受父 deadline 约束，不能被换成更长的超时。
	parent, cancelParent := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancelParent()
	normal, cancelNormal := voiceStageContext(parent, 90*time.Second)
	defer cancelNormal()
	deadline, ok := normal.Deadline()
	if !ok || time.Until(deadline) > 41*time.Second {
		t.Fatalf("正常轮次应沿用父 deadline，deadline=%v", deadline)
	}
}

func TestVoiceOutputTTSErrorPropagatesForFallback(t *testing.T) {
	speech := &fakeSpeech{err: fmt.Errorf("tts HTTP 400: 参考音频不存在")}
	v := &voiceOutput{provider: speech, config: config.TTSConfig{}}
	_, _, _, err := v.Synthesize(context.Background(), "测试", &types.VoiceRequest{Requested: true, Language: "zh"})
	if err == nil {
		t.Fatal("tts error should propagate")
	}
	if reason := voiceFallbackReason(err); reason != "tts_error" {
		t.Fatalf("reason = %s", reason)
	}
}

func TestVoiceOutputSkipsWhenTranslationStillChinese(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{result: "今天天气很好。"}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}}
	_, _, _, err := v.Synthesize(context.Background(), "今天天气很好。", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	})
	if !errors.Is(err, errVoiceSkipped) {
		t.Fatalf("err = %v, want errVoiceSkipped", err)
	}
	if translator.calls != 1 || len(speech.requests) != 0 {
		t.Fatalf("calls=%d requests=%+v", translator.calls, speech.requests)
	}
}

func TestVoiceSynthesisBuildsVoiceMessageText(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{result: "こんにちは、今日はどうですか？"}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}}
	result, err := v.SynthesizeProgressive(context.Background(), "你好，今天怎么样？", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	const want = "[语音：こんにちは、今日はどうですか？]"
	if result.MessageText != want {
		t.Fatalf("message = %q, want %q", result.MessageText, want)
	}
	if len(result.Texts) != 1 || result.Texts[0] != "こんにちは、今日はどうですか？" {
		t.Fatalf("texts = %+v", result.Texts)
	}
}

func TestVoiceSynthesisVoiceMessageJoinsAllPieces(t *testing.T) {
	// 首段上限是 28 字（capFirstVoicePiece）；原用例译文只有 27 字，已变成单段。
	// 这里保留超过 28 字的译文，确保仍然覆盖“多段拼回整句”的行为。
	translated := "こんにちは。今日はいい天気ですね。明日は何をしますか？一緒に公園へ散歩に行きましょう。"
	speech := &fakeSpeech{}
	v := &voiceOutput{
		provider:   speech,
		translator: &fakeTranslator{result: translated},
		config:     config.TTSConfig{},
	}
	result, err := v.SynthesizeProgressive(context.Background(), "你好。今天天气很好。明天做什么？", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Pieces < 2 {
		t.Fatalf("pieces = %d, want >= 2", result.Pieces)
	}
	want := "[语音：" + translated + "]"
	if result.MessageText != want {
		t.Fatalf("message = %q, want %q", result.MessageText, want)
	}
	if strings.Contains(result.MessageText, "\n") {
		t.Fatalf("voice message should be one line: %q", result.MessageText)
	}
}

func TestVoiceMessageTextHasNoLanguageLabel(t *testing.T) {
	cases := []struct {
		texts    []string
		language string
		want     string
	}{
		{[]string{"你好。"}, "zh", "[语音：你好。]"},
		{[]string{"Hello,", "how are you?"}, "en", "[语音：Hello, how are you?]"},
		{[]string{"你好。", "Hello"}, "mixed", "[语音：你好。Hello]"},
		{[]string{"こんにちは。"}, "", "[语音：こんにちは。]"},
	}
	for _, tc := range cases {
		if got := voiceMessageText(tc.texts, tc.language); got != tc.want {
			t.Fatalf("language=%q got=%q want=%q", tc.language, got, tc.want)
		}
	}
}

// 语音轮回退为空时，兜底台词优先取入站明确要求念的内容，绝不静默丢弃。
func TestVoiceFallbackLine(t *testing.T) {
	if got := voiceFallbackLine("瞳瞳，跟我念：梧桐姐姐，你好呀"); got != "梧桐姐姐，你好呀" {
		t.Fatalf("兜底台词 = %q, want %q", got, "梧桐姐姐，你好呀")
	}
	// 没要求念具体内容时用候选池：每句都必须能直接念、≤40 字、不含流程术语，
	// 且轮换取值，不能每轮都是同一句。
	seen := map[string]bool{}
	for i := 0; i < len(voiceFallbackLines)+2; i++ {
		line := voiceFallbackLine("在吗")
		if strings.TrimSpace(line) == "" {
			t.Fatalf("兜底台词不能为空")
		}
		if len([]rune(line)) > 40 {
			t.Fatalf("兜底台词超过 40 字: %q", line)
		}
		if looksLikeFlowStatement(line) {
			t.Fatalf("兜底台词含流程/内部术语: %q", line)
		}
		if strings.ContainsAny(line, "[]【】") {
			t.Fatalf("兜底台词不应带标记: %q", line)
		}
		seen[line] = true
	}
	if len(seen) < 2 {
		t.Fatalf("兜底台词不应每轮都一样，实际只有 %d 种: %v", len(seen), seen)
	}
}

// 决策/流程说明不配当台词：线上出现过"已按要求用语音回复，无需重复调用"被合成。
func TestLooksLikeFlowStatement(t *testing.T) {
	cases := map[string]bool{
		"已按要求用语音回复，无需重复调用":   true,
		"好的，我用语音回复你":         true,
		"本轮已经调用过工具了":         true,
		"嗯…我刚走神了一下，你再说一遍好么？": false,
		"今天天气真好，我们去散步吧":      false,
		"梧桐姐姐，你好呀":           false,
	}
	for text, want := range cases {
		if got := looksLikeFlowStatement(text); got != want {
			t.Fatalf("looksLikeFlowStatement(%q) = %v, want %v", text, got, want)
		}
	}
}

// 记录文本必须与本次实际送去合成的文本逐字相等，不允许出现任何写死的示例串。
func TestVoiceMessageTextMatchesSynthesizedText(t *testing.T) {
	const spoken = "梧桐姐姐，你好呀"
	got := voiceMessageTextForPieces([]voicePiece{{text: spoken, language: "zh"}})
	if want := "[语音：" + spoken + "]"; got != want {
		t.Fatalf("记录文本 = %q, want %q", got, want)
	}
	for _, sample := range []string{"挨拶に行ってくる", "こんにちは"} {
		if strings.Contains(got, sample) {
			t.Fatalf("记录里不应出现写死的示例串 %q: %q", sample, got)
		}
	}
}

func TestVoiceReplyContentKeepsTextWhenVoiceFailed(t *testing.T) {
	original := "你好，今天过得怎么样？"
	if got := voiceReplyContent(original, ""); got != original {
		t.Fatalf("fallback got = %q", got)
	}
	message := "[语音：（こんにちは）]"
	if got := voiceReplyContent(original, message); got != message {
		t.Fatalf("voice got = %q", got)
	}
}

func TestCapFirstVoicePiece(t *testing.T) {
	pieces := []voicePiece{
		{text: "今日はいい天気ですね、午後から公園へ散歩に行きましょう。", language: "ja"},
		{text: "夜は家で休みます。", language: "ja"},
	}
	out := capFirstVoicePiece(pieces, 20)
	if len(out) != 3 {
		t.Fatalf("pieces = %+v", out)
	}
	if len([]rune(out[0].text)) > 20 {
		t.Fatalf("first piece too long: %q", out[0].text)
	}
	joined := out[0].text + out[1].text
	if joined != pieces[0].text {
		t.Fatalf("split mismatch: %q + %q != %q", out[0].text, out[1].text, pieces[0].text)
	}
}

func TestSplitVoiceChunksPacksUnderLimit(t *testing.T) {
	text := strings.Repeat("今天天气很好，我们出去走走吧。", 6)
	chunks := splitVoiceChunks(text, 40)
	if len(chunks) < 3 {
		t.Fatalf("chunks = %d, want >= 3", len(chunks))
	}
	for _, chunk := range chunks {
		if len([]rune(chunk)) > 40 {
			t.Fatalf("chunk too long: %d", len([]rune(chunk)))
		}
	}
	if strings.Join(chunks, "") != text {
		t.Fatalf("join mismatch: %q", strings.Join(chunks, ""))
	}
}

func TestConcatWAVMergesPCM(t *testing.T) {
	a := makeTestWAV("aaaa")
	b := makeTestWAV("bbbb")
	merged, err := concatWAV([][]byte{a, b})
	if err != nil {
		t.Fatal(err)
	}
	info, err := parseWAV(merged)
	if err != nil {
		t.Fatal(err)
	}
	if string(info.data) != "aaaabbbb" {
		t.Fatalf("pcm = %q", string(info.data))
	}
	if info.sampleRate != 32000 || info.channels != 1 || info.bits != 16 {
		t.Fatalf("format = %+v", info)
	}
}

func TestTruncateVoiceTextKeepsWholeSentences(t *testing.T) {
	text := strings.Repeat("这是第一句。", 1) + strings.Repeat("这是第二句。", 1) + strings.Repeat("这是第三句。", 1)
	if got, changed := truncateVoiceText(text, 60); changed || got != text {
		t.Fatalf("60 chars should keep all without truncation: %q changed=%v", got, changed)
	}
	long := "今天心情很好。我们出去走走吧。顺便买点水果回来。"
	got, changed := truncateVoiceText(long, 10)
	if !changed || got != "今天心情很好。" {
		t.Fatalf("got %q changed=%v", got, changed)
	}
	one := "这一句话本身就已经超过限制但没有句号"
	if got, changed := truncateVoiceText(one, 5); !changed || len([]rune(got)) > 5 {
		t.Fatalf("single long sentence must be cut to limit: %q changed=%v", got, changed)
	}
	clause := "刚才出了点小问题，我重新说一遍，请稍等一下。"
	if got, changed := truncateVoiceText(clause, 12); !changed || len([]rune(got)) > 12 || !strings.HasSuffix(got, "，") {
		t.Fatalf("clause cut = %q changed=%v", got, changed)
	}
}

func TestPrivateVoiceLanguageOverride(t *testing.T) {
	cases := map[string]string{
		"language 填 ja":     "ja",
		"language=zh，然后用语音": "zh",
		"language 用 en":     "en",
		"用日语回答我":            "ja",
		"用中文说一句":            "zh",
		"普通聊天":              "",
	}
	for content, want := range cases {
		if got := privateVoiceLanguageOverride(content); got != want {
			t.Fatalf("%q => %q, want %q", content, got, want)
		}
	}
}

func TestDetectVoiceLanguageConfidence(t *testing.T) {
	cases := []struct {
		text   string
		lang   string
		secure bool
	}{
		{"你好，今天怎么样", "zh", true},
		{"こんにちは", "ja", true},
		{"hello there", "en", true},
		{"你好 hello", "zh", true},
		{"Привет", "", false},
		{"12345", "", false},
	}
	for _, tc := range cases {
		lang, ok := detectVoiceLanguageConfident(tc.text)
		if lang != tc.lang || ok != tc.secure {
			t.Fatalf("%q => %q/%v, want %q/%v", tc.text, lang, ok, tc.lang, tc.secure)
		}
	}
}

func TestVoiceFallbackReasonNotReady(t *testing.T) {
	err := fmt.Errorf("%w: connection refused", tts.ErrNotReady)
	if reason := voiceFallbackReason(err); reason != "tts_not_ready" {
		t.Fatalf("reason = %s", reason)
	}
}

func TestStripVoiceMarkers(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"半角圆括号", "(语音) 哥哥好呀，瞳瞳这就来", "哥哥好呀，瞳瞳这就来"},
		{"全角圆括号", "（语音）哥哥好呀", "哥哥好呀"},
		{"方括号", "[语音] 哥哥好呀", "哥哥好呀"},
		{"中文方括号", "【语音】哥哥好呀", "哥哥好呀"},
		{"夹在句中", "哥哥，(语音) 瞳瞳来了", "哥哥， 瞳瞳来了"},
		{"英文标记", "(voice) hello", "hello"},
		{"模型照抄语音格式（旧记录全角括号）", "[语音：（こんにちは）]", "こんにちは"},
		{"模型照抄语音格式（旧记录半角括号）", "[语音：(hello)]", "hello"},
		{"模型照抄无括号格式", "[语音：梧桐姐姐，你好呀]", "梧桐姐姐，你好呀"},
		{"新格式台词自带括号", "[语音：今天（周五）休息]", "今天（周五）休息"},
		{"普通正文", "哥哥好呀", "哥哥好呀"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripVoiceMarkers(tc.in); got != tc.want {
				t.Fatalf("stripVoiceMarkers(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// 旧记录 "[语音：（…）]" 只读容错：解析时剥掉一层成对括号，不改存量数据。
// 未成对或台词内部自带括号时原样返回，避免把正常台词截成半截。
func TestTrimVoiceParens(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"（こんにちは）", "こんにちは"},
		{"(hello)", "hello"},
		{"（ こんにちは ）", "こんにちは"},
		{"こんにちは", "こんにちは"},
		{"（未成对", "（未成对"},
		{"（前半）（后半）", "（前半）（后半）"},
		{"今天（周五）休息", "今天（周五）休息"},
	}
	for _, tc := range cases {
		if got := trimVoiceParens(tc.in); got != tc.want {
			t.Fatalf("trimVoiceParens(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// 新格式生成端不再包内层圆括号，且记录文本与新格式逐字一致。
func TestVoiceMessageTextHasNoInnerParens(t *testing.T) {
	got := voiceMessageText([]string{"おはよう、月華。"}, "ja")
	if got != "[语音：おはよう、月華。]" {
		t.Fatalf("message = %q", got)
	}
	if strings.Contains(got, "（") || strings.Contains(got, "）") ||
		strings.Contains(got, "(") || strings.Contains(got, ")") {
		t.Fatalf("语音占位文本不应出现内层圆括号: %q", got)
	}
}

// 非 zh 目标且翻译可用时，提示改成"先用中文写、系统会翻译"，不能再要求直出日语。
func TestVoiceTranslateHintUsesChineseDraft(t *testing.T) {
	hint := voiceTranslateHint("ja", true)
	if hint == "" {
		t.Fatal("翻译可用时应给出中文草稿提示")
	}
	if strings.Contains(hint, "不要先写中文再翻译") {
		t.Fatalf("不应再要求跳过翻译直接说日语: %q", hint)
	}
	if !strings.Contains(hint, "系统会翻译") || !strings.Contains(hint, "日语") {
		t.Fatalf("提示应说明系统会翻译成日语: %q", hint)
	}
	if got := voiceTranslateHint("ja", false); got != "" {
		t.Fatalf("没有翻译链路时不应提示翻译: %q", got)
	}
	if got := voiceTranslateHint("zh", true); got != "" {
		t.Fatalf("中文目标不需要翻译提示: %q", got)
	}
}

// 译文明显短于原文（漏译）时，该段按翻译失败跳过，不发语音。
func TestVoiceOutputSkipsTooShortTranslation(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{result: "傘持ってた？"}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}}

	_, _, _, err := v.Synthesize(context.Background(), "外面下雨了，你带伞了吗？", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	})
	if !errors.Is(err, errVoiceSkipped) {
		t.Fatalf("漏译整轮应降级文字，err = %v", err)
	}
	if len(speech.requests) != 0 {
		t.Fatalf("漏译不应合成语音，requests = %+v", speech.requests)
	}
	if reason := translateFallbackReason(fmt.Errorf("%w: 6/12", errTranslateTooShort)); reason != "translate_len_guard" {
		t.Fatalf("reason = %s", reason)
	}
}

// 短原文被翻译模型扩写成整段提示词（指令回显）时，按翻译失败跳过，不念出长段说明。
func TestVoiceOutputSkipsTooLongTranslation(t *testing.T) {
	speech := &fakeSpeech{}
	leaked := "短くてわかりやすい言葉で。同じレベルの話し方を使って。日本語ならカジュアルな普通形だけよ。" +
		"書き言葉や長い修飾文は避けて。説明したり、アノテーションしたり、元の文章を繰り返したりしないで。"
	translator := &fakeTranslator{result: leaked}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}}

	_, _, _, err := v.Synthesize(context.Background(), "好的，来了。", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	})
	if !errors.Is(err, errVoiceSkipped) {
		t.Fatalf("指令回显整轮应降级文字，err = %v", err)
	}
	if len(speech.requests) != 0 {
		t.Fatalf("指令回显不应合成语音，requests = %+v", speech.requests)
	}
	if reason := translateFallbackReason(fmt.Errorf("%w: 94/6", errTranslateTooLong)); reason != "translate_len_guard_too_long" {
		t.Fatalf("reason = %s", reason)
	}
}

// 长度正常的译文不受影响，照常合成。
func TestVoiceOutputKeepsNormalLengthTranslation(t *testing.T) {
	speech := &fakeSpeech{}
	translator := &fakeTranslator{result: "この店のラーメン、すごく美味しいよ。次に行くとき、一緒に食べよう。"}
	v := &voiceOutput{provider: speech, translator: translator, config: config.TTSConfig{}}

	_, _, language, err := v.Synthesize(context.Background(), "这家店的拉面特别好吃，下次带你去。", &types.VoiceRequest{
		Requested: true,
		Language:  "ja",
	})
	if err != nil {
		t.Fatal(err)
	}
	if language != "ja" || len(speech.requests) == 0 {
		t.Fatalf("language=%s requests=%+v", language, speech.requests)
	}
	for _, req := range speech.requests {
		if req.Language != "ja" || strings.Contains(req.Text, "拉面") {
			t.Fatalf("正常译文应照常按日语合成: %+v", req)
		}
	}
}
