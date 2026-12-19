package main

import "testing"

func TestCompareTagNatural(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v26.1201.1000", "v26.1201.1001", -1},
		{"v26.1201.1001", "v26.1201.1000", 1},
		{"v26.1201.1000", "v26.1201.1000", 0},
		{"v26.1128.2359", "v26.1201.0000", -1},
		{"v26.999.1", "v26.1000.0", -1},
		{"beta-v26.1201.1000", "v26.1201.1000", 0},
		{"dev-v26.1202.0000", "v26.1201.2359", 1},
		{"v2026.11.22-1230", "v2026.11.22-0900", 1},
	}
	for _, c := range cases {
		if got := CompareTagNatural(c.a, c.b); got != c.want {
			t.Errorf("CompareTagNatural(%q,%q)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestVersionRelation(t *testing.T) {
	if got := VersionRelation("v26.1201.1000", "v26.1201.1001"); got != relationNewer {
		t.Fatalf("want newer, got %s", got)
	}
	if got := VersionRelation("v26.1201.1000", "v26.1201.1000"); got != relationSame {
		t.Fatalf("want same, got %s", got)
	}
	if got := VersionRelation("v26.1201.1001", "v26.1201.1000"); got != relationOlder {
		t.Fatalf("want older, got %s", got)
	}
	if got := VersionRelation("", "v26.1201.1000"); got != relationUnknown {
		t.Fatalf("want unknown, got %s", got)
	}
}

func TestValidateVersion(t *testing.T) {
	ch := &ChannelConfig{ID: "stable", TagPrefix: "v"}
	if err := validateVersion("v26.1201.1000", ch); err != nil {
		t.Fatalf("合法版本被拒绝: %v", err)
	}
	if err := validateVersion("", ch); err == nil {
		t.Fatal("空版本应报错")
	}
	if err := validateVersion("v26/1201", ch); err == nil {
		t.Fatal("含斜杠应报错")
	}
	if err := validateVersion("beta-v26.1201.1000", ch); err == nil {
		t.Fatal("通道前缀不符应报错")
	}
}

func TestNormalizeTag(t *testing.T) {
	cases := map[string]string{
		"v2026.11.22-1230":   "26.1122.1230",
		"beta-v26.1201.1000": "26.1201.1000",
		"dev-v26.1201.1000":  "26.1201.1000",
		"v26.1201.1000":      "26.1201.1000",
	}
	for in, want := range cases {
		if got := normalizeTag(in); got != want {
			t.Errorf("normalizeTag(%q)=%q want %q", in, got, want)
		}
	}
}
