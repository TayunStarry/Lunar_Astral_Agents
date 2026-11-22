package main

import (
	"regexp"
	"testing"
)

func TestCompareTagNaturalUnifiedScheme(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v26.1122.1230", "v26.1122.1231", -1},
		{"v26.1122.1230", "v26.1122.1230", 0},
		{"v26.1231.2359", "v27.0101.0000", -1},
		// 旧版日历 tag 必须与新格式落在同一数字空间。
		{"v2026.11.22-1230", "v26.1122.1230", 0},
		{"v2026.11.23-0000", "v26.1122.2359", 1},
	}
	for _, item := range cases {
		if got := CompareTagNatural(item.a, item.b); got != item.want {
			t.Fatalf("CompareTagNatural(%q, %q) = %d，期望 %d", item.a, item.b, got, item.want)
		}
	}
}

func TestDefaultTagFormat(t *testing.T) {
	if !regexp.MustCompile(`^v\d{2}\.\d{4}\.\d{4}$`).MatchString(defaultTag()) {
		t.Fatalf("defaultTag() = %q，不符合 vYY.MMDD.HHmm", defaultTag())
	}
}
