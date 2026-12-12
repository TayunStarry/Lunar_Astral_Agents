package broadcaster

import (
	"strings"
	"testing"
)

func TestPrepareTTSChunksLeavesShortTextUntouched(t *testing.T) {
	text := "这是一段不需要切片的短文本。"
	chunks := prepareTTSChunks(text, 200, 200)
	if len(chunks) != 1 || chunks[0] != text {
		t.Fatalf("短文本应原样直传，得到 %#v", chunks)
	}
}

func TestSplitTTSTextPreservesEveryRune(t *testing.T) {
	cases := []struct {
		name string
		text string
		max  int
	}{
		{
			name: "中文超长无标点",
			text: strings.Repeat("月华琉璃一起整理记忆", 80),
			max:  37,
		},
		{
			name: "英文长单词无空格",
			text: strings.Repeat("extraordinarylongword", 40),
			max:  23,
		},
		{
			name: "混合换行句末标点与空格",
			text: "第一段在这里结束。\n第二段有疑问？真的吗！\r\nThird sentence ends here. Fourth one is long " +
				strings.Repeat("withoutstop", 20) + "\n最后一段。",
			max: 48,
		},
		{
			name: "中文标点与右引号",
			text: strings.Repeat("“这样真的可以吗？”他轻声问道。", 20),
			max:  31,
		},
		{
			name: "emoji 按字符而不是字节",
			text: strings.Repeat("🌙✨", 120),
			max:  17,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunks := splitTTSText(tc.text, tc.max)
			if len(chunks) < 2 {
				t.Fatalf("超长文本应产生多个片段，实得 %d", len(chunks))
			}
			if got := joinTTSChunks(chunks); got != tc.text {
				t.Fatalf("切片丢失或改写正文：\n原文长度=%d\n还原长度=%d", len([]rune(tc.text)), len([]rune(got)))
			}
			for i, chunk := range chunks {
				if n := len([]rune(chunk)); n > tc.max {
					t.Fatalf("第 %d 段长度 %d 超过上限 %d: %q", i+1, n, tc.max, chunk)
				}
				if chunk == "" {
					t.Fatalf("第 %d 段为空", i+1)
				}
			}
		})
	}
}

func TestSplitTTSTextPrefersNewlineThenSentencePunctuation(t *testing.T) {
	t.Run("换行优先于窗口内句号", func(t *testing.T) {
		text := "首句。\n第二句很长但是没有其他句末标点" + strings.Repeat("字", 20)
		chunks := splitTTSText(text, 24)
		if len(chunks) < 2 {
			t.Fatalf("应切出多个片段: %#v", chunks)
		}
		if chunks[0] != "首句。\n" {
			t.Fatalf("应优先在换行后切分，首段=%q", chunks[0])
		}
	})

	t.Run("句号优先于空格", func(t *testing.T) {
		text := "First sentence. second part has many words " + strings.Repeat("x", 20)
		chunks := splitTTSText(text, 20)
		if len(chunks) < 2 {
			t.Fatalf("应切出多个片段: %#v", chunks)
		}
		if chunks[0] != "First sentence. " {
			t.Fatalf("应在句末标点后切分并保留后续空格，首段=%q", chunks[0])
		}
	})

	t.Run("无标点按上限硬切", func(t *testing.T) {
		text := strings.Repeat("a", 45)
		chunks := splitTTSText(text, 20)
		if len(chunks) != 3 || chunks[0] != strings.Repeat("a", 20) ||
			chunks[1] != strings.Repeat("a", 20) || chunks[2] != "aaaaa" {
			t.Fatalf("硬切结果不符合预期: %#v", chunks)
		}
	})
}

func TestPrepareTTSChunksEnforcesBothThresholdAndSafetyLimit(t *testing.T) {
	text := strings.Repeat("字", 150)

	// 未达 200 的触发阈值，但超过 100 的安全段长，仍必须切片。
	chunks := prepareTTSChunks(text, 200, 100)
	if len(chunks) != 2 || len([]rune(chunks[0])) != 100 || len([]rune(chunks[1])) != 50 {
		t.Fatalf("安全上限应独立生效: %#v", chunks)
	}

	// 达到阈值后按阈值与安全上限的较小值切段：60 字一段，250 字共 5 段。
	chunks = prepareTTSChunks(strings.Repeat("字", 250), 60, 100)
	if len(chunks) != 5 || len([]rune(chunks[0])) != 60 || len([]rune(chunks[4])) != 10 {
		t.Fatalf("应按 min(阈值, 安全上限) 切段: %#v", chunks)
	}

	// 达到阈值但全文可放入第一段时，不制造空片段。
	chunks = prepareTTSChunks(strings.Repeat("字", 60), 60, 100)
	if len(chunks) != 1 || len([]rune(chunks[0])) != 60 {
		t.Fatalf("达到阈值但未超长时应保留一个完整片段: %#v", chunks)
	}
}
