package version

import (
	"regexp"
	"testing"
)

func TestCurrentVersionFormat(t *testing.T) {
	if !regexp.MustCompile(`^\d{2}\.\d{4}\.\d{4}$`).MatchString(String()) {
		t.Fatalf("版本号 %q 不符合 YY.MMDD.HHmm", String())
	}
	if Tag() != "v"+String() {
		t.Fatalf("Tag() = %q，期望 v%s", Tag(), String())
	}
	if Code() <= 0 {
		t.Fatalf("versionCode 必须大于 0，实际 %d", Code())
	}
}

func TestCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"26.1122.1230", "26.1122.1231", -1},
		{"26.1122.1230", "26.1122.1230", 0},
		{"26.1123.0000", "26.1122.2359", 1},
		{"26.1231.2359", "27.0101.0000", -1},
		{"v26.1122.1230", "26.1122.1230", 0},
	}
	for _, item := range cases {
		if got := Compare(item.a, item.b); got != item.want {
			t.Fatalf("Compare(%q, %q) = %d，期望 %d", item.a, item.b, got, item.want)
		}
	}
}

func TestParseRejectsInvalid(t *testing.T) {
	for _, value := range []string{"1.0.0", "26.1301.0000", "26.0229.0000", "26.1122.2460", "26.1122"} {
		if err := Validate(value); err == nil {
			t.Fatalf("版本号 %q 应判定无效", value)
		}
	}
}
