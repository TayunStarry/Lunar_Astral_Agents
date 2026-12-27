package Musician

// stage_plan_test.go 校验分段创作的体量约束：300 秒的曲子必须落到足够行数的
// 歌词与足够数量的分镜，否则成品会在一两分钟处自然收尾。

import (
	"strings"
	"testing"
)

func TestLyricLineTargetMatchesDuration(t *testing.T) {
	cases := []struct {
		duration float64
		minLines int
	}{
		{60, minLyricLines},
		{180, 20},
		{300, 44},
		{360, 44},
	}
	for _, c := range cases {
		if got := lyricLineTarget(c.duration); got < c.minLines {
			t.Fatalf("%.0f 秒需要至少 %d 行歌词，实际 %d", c.duration, c.minLines, got)
		}
	}
	if lyricLineTarget(300) < lyricLineTarget(180) {
		t.Fatalf("长曲的歌词行数不应少于短曲")
	}
}

func TestDefaultSectionsFillsTargetLines(t *testing.T) {
	got := defaultSections(defaultDuration)
	if total := sectionsLines(got); total != lyricLineTarget(defaultDuration) {
		t.Fatalf("默认曲式的演唱行数应等于目标 %d，实际 %d", lyricLineTarget(defaultDuration), total)
	}
	// 器乐段不能占演唱行数，否则时间轴会把前奏算成歌词。
	for _, section := range got {
		if sectionLead(section.Name) > 0 && section.Lines != 0 {
			t.Fatalf("器乐段 %s 的行数应为 0，实际 %d", section.Name, section.Lines)
		}
	}
}

func TestNormalizeSectionsFillsMissingLineCounts(t *testing.T) {
	// 模型只给了标签没给行数时，按目标行数均摊，不能整首只剩标签。
	raw := []songSection{{Name: "intro"}, {Name: "verse"}, {Name: "chorus"}, {Name: "outro"}}
	got := normalizeSections(raw, defaultDuration)
	if total := sectionsLines(got); total != lyricLineTarget(defaultDuration) {
		t.Fatalf("补行数后应为目标 %d 行，实际 %d", lyricLineTarget(defaultDuration), total)
	}
	// 模型给出空数组时用默认曲式，而不是报错或空歌。
	if total := sectionsLines(normalizeSections(nil, defaultDuration)); total == 0 {
		t.Fatal("空曲式应补成默认曲式")
	}
}

func TestSplitSectionsKeepsAllSections(t *testing.T) {
	sections := defaultSections(defaultDuration)
	parts := splitSections(sections)
	if len(parts) != lyricHalfSplit {
		t.Fatalf("应切成 %d 批，实际 %d 批", lyricHalfSplit, len(parts))
	}
	merged := 0
	for _, part := range parts {
		if len(part) == 0 {
			t.Fatal("不应出现空批")
		}
		merged += sectionsLines(part)
	}
	if merged != sectionsLines(sections) {
		t.Fatalf("切批后行数应守恒：%d → %d", sectionsLines(sections), merged)
	}
}

func TestShotTargetScalesWithDuration(t *testing.T) {
	if got := shotTarget(defaultDuration); got != maxShots {
		t.Fatalf("300 秒应排满 %d 幅分镜，实际 %d", maxShots, got)
	}
	if got := shotTarget(60); got < minShots {
		t.Fatalf("短曲分镜不应少于 %d 幅，实际 %d", minShots, got)
	}
}

func TestOutlineRequestCarriesLineBudget(t *testing.T) {
	request := outlineRequest("写一首关于月背来信的歌", defaultDuration, ModeSong)
	target := lyricLineTarget(defaultDuration)
	if !strings.Contains(request, "行") || !strings.Contains(request, "300") {
		t.Fatalf("曲式请求必须写清时长与行数预算: %s", request)
	}
	if !strings.Contains(request, strconvItoa(target)) {
		t.Fatalf("曲式请求应包含目标行数 %d: %s", target, request)
	}
}

// strconvItoa 测试用的小工具（避免为一个数字引入 strconv）。
func strconvItoa(v int) string {
	if v == 0 {
		return "0"
	}
	digits := make([]byte, 0, 8)
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	return string(digits)
}
