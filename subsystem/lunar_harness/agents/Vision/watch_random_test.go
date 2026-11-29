package Vision

// watch_random_test.go 随机切片观看的区间规则：与整段观看共用 60 秒切片，
// 起点落在合法区间内、终点不越过片尾，过短的视频直接拒绝。

import (
	"testing"

	"LunarSubsystem/LunarHarness/engine/multimodal"
)

func TestRandomWatchSegmentBounds(t *testing.T) {
	chunk := float64(multimodal.MediaChunkSeconds)
	cases := []struct {
		name      string
		duration  float64
		pick      func(n int) int
		wantStart float64
		wantEnd   float64
		wantErr   bool
	}{
		{"过短的视频没有可看画面", 0.5, nil, 0, 0, true},
		{"时长不足一片从头看", 25, func(int) int { return 999 }, 0, 25, false},
		{"正好一片只有唯一窗口", chunk, func(n int) int {
			if n != 1 {
				t.Fatalf("时长等于一片时合法起点只有 1 个，实际 %d", n)
			}
			return 0
		}, 0, chunk, false},
		{"起点取下界", 605, func(int) int { return 0 }, 0, chunk, false},
		{"起点取上界", 605, func(n int) int { return n - 1 }, 605 - chunk, 605, false},
		{"随机源越界时夹到上界", 200, func(int) int { return 100000 }, 200 - chunk, 200, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			segment, err := randomWatchSegment(tc.duration, tc.pick)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("应拒绝过短的视频，实际给出 %.0f-%.0f", segment.Start, segment.End)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应失败: %v", err)
			}
			if segment.Start != tc.wantStart || segment.End != tc.wantEnd {
				t.Fatalf("区间应为 %.0f-%.0f，实际 %.0f-%.0f", tc.wantStart, tc.wantEnd, segment.Start, segment.End)
			}
			if segment.End-segment.Start > chunk {
				t.Fatalf("区间不应超过 %.0f 秒，实际 %.0f 秒", chunk, segment.End-segment.Start)
			}
			if segment.End > tc.duration {
				t.Fatalf("区间不应越过片尾：end=%.0f duration=%.0f", segment.End, tc.duration)
			}
		})
	}
}
