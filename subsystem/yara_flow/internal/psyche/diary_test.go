package psyche

import (
	"context"
	"strings"
	"testing"
	"time"

	"YaraFlow/internal/llm"
)

// scriptedLLM 按顺序返回预设回复，用来测"首次输出坏了 → 修复重问"。
type scriptedLLM struct {
	replies []string
	calls   int
}

func (f *scriptedLLM) next() string {
	if f.calls >= len(f.replies) {
		return ""
	}
	r := f.replies[f.calls]
	f.calls++
	return r
}

func (f *scriptedLLM) Chat([]llm.ChatMessage) (string, error) { return f.next(), nil }

func (f *scriptedLLM) ChatEx([]llm.ChatMessage) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: f.next(), PromptTokens: 3, CompletionTokens: 2}, nil
}

func TestParseDiaryJSON(t *testing.T) {
	raw := "```json\n{\"content\":\"今天看了个视频，还挺有意思。\",\"mood\":\"有点放松\",\"reflections\":[\"原来我挺喜欢这种轻松的东西\",\"下次可以多看看\"]}\n```"
	got, ok := parseDiaryJSON(raw)
	if !ok {
		t.Fatal("parseDiaryJSON returned false")
	}
	if got.Diary.Content == "" || got.Diary.MoodSummary != "有点放松" {
		t.Fatalf("unexpected diary: %+v", got)
	}
	if len(got.Reflections) != 2 {
		t.Fatalf("expected 2 reflections, got %d", len(got.Reflections))
	}

	if _, ok := parseDiaryJSON(`{"content":"","mood":"x"}`); ok {
		t.Fatal("empty content should fail")
	}
	if _, ok := parseDiaryJSON("不是 JSON"); ok {
		t.Fatal("invalid JSON should fail")
	}
}

// 第一次输出不是约定 JSON 时，要带着原输出重问一次，而不是直接丢掉这篇日记。
func TestDiaryRepairsBadJSON(t *testing.T) {
	st := newTestStore(t, true)
	for i := 0; i < 3; i++ {
		if err := st.AddThinkThought("thought", "今天有点无聊", 0.5); err != nil {
			t.Fatal(err)
		}
	}
	f := &scriptedLLM{replies: []string{
		`{"content":"今天出门走了走","mood":`,
		`{"content":"今天出门走了走，风挺舒服。","mood":"放松","reflections":["多出去走走"]}`,
	}}
	w := &Watcher{store: st, diarist: NewDiarist(f)}

	res, err := w.WriteDiaryNow(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if f.calls != 2 {
		t.Fatalf("应重问一次，实际调用 %d 次", f.calls)
	}
	if res == nil || !strings.Contains(res.Diary.Content, "风挺舒服") {
		t.Fatalf("修复后的日记不对: %+v", res)
	}
}

// 模型坚持不输出 JSON 时，纯文本也可以当日记，不要每小时失败一次。
func TestDiaryFallsBackToPlainText(t *testing.T) {
	st := newTestStore(t, true)
	for i := 0; i < 3; i++ {
		if err := st.AddThinkThought("thought", "今天有点无聊", 0.5); err != nil {
			t.Fatal(err)
		}
	}
	f := &scriptedLLM{replies: []string{
		"今天很普通，随便翻了翻书。",
		"今天很普通，随便翻了翻书。",
	}}
	w := &Watcher{store: st, diarist: NewDiarist(f)}

	res, err := w.WriteDiaryNow(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || !strings.Contains(res.Diary.Content, "随便翻了翻书") {
		t.Fatalf("纯文本回退失败: %+v", res)
	}
}

func TestWriteDiaryNowStoresDiaryAndReflections(t *testing.T) {
	st := newTestStore(t, true)
	if err := st.AddThinkThought("thought", "今天有点无聊", 0.5); err != nil {
		t.Fatal(err)
	}
	if err := st.AddThinkThought("activity_done", "刚看完一个视频", 0.5); err != nil {
		t.Fatal(err)
	}

	f := &thinkLLM{reply: `{"content":"今天看了个视频，感觉还行。","mood":"平静","reflections":["我好像挺吃这一套"]}`}
	w := &Watcher{store: st, diarist: NewDiarist(f)}

	res, err := w.WriteDiaryNow(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Diary.ID == 0 || res.Diary.Content == "" {
		t.Fatalf("unexpected diary result: %+v", res)
	}
	if len(res.Reflections) != 1 {
		t.Fatalf("expected 1 reflection, got %d", len(res.Reflections))
	}

	list, err := st.Diaries(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Content != res.Diary.Content {
		t.Fatalf("diary not stored: %+v", list)
	}

	// 反思应写回念头流
	thoughts, err := st.Thoughts(10)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, th := range thoughts {
		if th.Kind == "reflection" && strings.Contains(th.Content, "吃这一套") {
			found = true
		}
	}
	if !found {
		t.Fatal("reflection should be written to thoughts")
	}
}

func TestDiaryDueNeedsEnoughImportance(t *testing.T) {
	st := newTestStore(t, true)
	for i := 0; i < 2; i++ {
		if err := st.AddThinkThought("thought", "念头", 0.5); err != nil {
			t.Fatal(err)
		}
	}
	w := &Watcher{store: st, diarist: NewDiarist(&thinkLLM{})}

	if w.diaryDue(time.Now()) {
		t.Fatal("2 thoughts should not trigger diary")
	}
}

// 还没有任何日记时，自动（manual=false）也要能写出第一篇，否则自我卡永远没有依据。
func TestWriteFirstDiaryAutomatically(t *testing.T) {
	st := newTestStore(t, true)
	for i := 0; i < 3; i++ {
		if err := st.AddThinkThought("thought", "今天有点无聊", 0.5); err != nil {
			t.Fatal(err)
		}
	}
	f := &thinkLLM{reply: `{"content":"今天看了个视频，感觉还行。","mood":"平静"}`}
	w := &Watcher{store: st, diarist: NewDiarist(f)}

	res, err := w.WriteDiaryNow(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Diary.ID == 0 {
		t.Fatalf("第一篇日记应能自动写入: %+v", res)
	}
}
