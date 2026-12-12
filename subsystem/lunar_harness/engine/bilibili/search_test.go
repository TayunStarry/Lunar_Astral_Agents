package bilibili

import "testing"

// TestPlainSearchText 检索结果里的高亮标签与 HTML 实体必须还原成纯文本。
func TestPlainSearchText(t *testing.T) {
	got := plainSearchText(`深海<em class="keyword">纪录片</em>&quot;推荐&quot;`)
	want := `深海纪录片"推荐"`
	if got != want {
		t.Fatalf("plainSearchText = %q, want %q", got, want)
	}
}

// TestSearchDurationSeconds 检索结果的时长文案（mm:ss / h:mm:ss）转秒。
func TestSearchDurationSeconds(t *testing.T) {
	cases := map[string]int{
		"199:48":  199*60 + 48,
		"1:02:03": 3723,
		"46:39":   46*60 + 39,
		"":        0,
		"abc":     0,
	}
	for label, want := range cases {
		if got := searchDurationSeconds(label); got != want {
			t.Fatalf("searchDurationSeconds(%q) = %d, want %d", label, got, want)
		}
	}
}
