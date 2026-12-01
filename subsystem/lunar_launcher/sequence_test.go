package main

import "testing"

func TestRandomDelaySecondsInRange(t *testing.T) {
	const min, max = 5, 15
	for i := 0; i < 500; i++ {
		if got := randomDelaySeconds(min, max); got < min || got > max {
			t.Fatalf("随机等待越界: %d（期望 %d-%d）", got, min, max)
		}
	}
}

func TestRandomDelaySecondsDegenerateRange(t *testing.T) {
	if got := randomDelaySeconds(7, 7); got != 7 {
		t.Errorf("上下限相同时应固定返回 7，实际 %d", got)
	}
	if got := randomDelaySeconds(9, 3); got != 9 {
		t.Errorf("上限小于下限时应返回下限 9，实际 %d", got)
	}
}
