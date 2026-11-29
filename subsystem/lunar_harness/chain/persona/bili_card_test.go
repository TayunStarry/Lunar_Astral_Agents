package persona

// bili_card_test.go 观影卡片登记位：一次有效、过期作废。

import (
	"testing"
	"time"
)

func TestPendingBiliCardIsOneShot(t *testing.T) {
	SetPendingBiliCard("https://www.bilibili.com/video/BV1xx411c7mD?t=72", "深海记录")
	url, title := takePendingBiliCard(time.Now())
	if url != "https://www.bilibili.com/video/BV1xx411c7mD?t=72" || title != "深海记录" {
		t.Fatalf("应取回登记的卡片，实际 url=%q title=%q", url, title)
	}
	if url, _ := takePendingBiliCard(time.Now()); url != "" {
		t.Fatalf("卡片只能挂一条消息，第二次取应为空，实际 %q", url)
	}
}

func TestPendingBiliCardExpires(t *testing.T) {
	now := time.Now()
	SetPendingBiliCard("https://www.bilibili.com/video/BV1xx411c7mD", "深海记录")
	if url, _ := takePendingBiliCard(now.Add(biliCardTTL + time.Second)); url != "" {
		t.Fatalf("过期卡片不应再挂到下一条消息，实际 %q", url)
	}
	// 过期取走之后登记位应已清空
	if url, _ := takePendingBiliCard(now); url != "" {
		t.Fatalf("过期取走后应保持为空，实际 %q", url)
	}
}
