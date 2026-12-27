package Musician

// dump_test.go 音乐 MV 导演的上下文导出：导出必须读自己的上下文。

import (
	"strings"
	"testing"

	"LunarSubsystem/LunarHarness/protocol/agentdump"
)

// TestExportUsesOwnContext 注册后导出返回音乐 MV 导演自己的上下文。
func TestExportUsesOwnContext(t *testing.T) {
	recordRun("写一首月下的电子流行歌", Result{
		Title:       "月海信标",
		Mode:        ModeMV,
		Description: "电子流行 · 68 秒 · 4 幅分镜",
		Duration:    68,
		AudioURL:    "/file/read/multimedia/generated/moonlight/moonlight.wav",
		MVURL:       "/file/read/multimedia/generated/moonlight/mv.html",
		MVPath:      "multimedia/generated/moonlight/mv.html",
		ShotCount:   4,
		Lyrics:      []string{"潮汐把夜色推上岸", "我在月海点亮一盏灯"},
		Summary:     "月华创作了音乐 MV《月海信标》",
	}, nil)

	out, err := agentdump.Export(agentID, false)
	if err != nil {
		t.Fatalf("音乐 MV 导演应已登记导出目标: %v", err)
	}
	if !strings.Contains(out, `"kind": "musician-context"`) {
		t.Fatalf("导出未返回音乐 MV 导演自己的上下文: %s", out)
	}
	if !strings.Contains(out, "月海信标") {
		t.Fatalf("导出应包含本轮曲目: %s", out)
	}
	if !strings.Contains(out, "shot_count") {
		t.Fatalf("导出应包含分镜数量: %s", out)
	}
	if strings.Contains(out, `"lunar"`) {
		t.Fatalf("导出不应回落到对话者上下文: %s", out)
	}
}
