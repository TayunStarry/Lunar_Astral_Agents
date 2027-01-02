//go:build windows

package desktoppet

// shop_window_windows_test.go 小卖铺窗口层纯逻辑辅助（位置约束、文案、错误提示）测试。

import (
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/petstate"
)

func TestClampShopPositionWithinScreen(t *testing.T) {
	if x, y := clampShopPosition(-500, -500); x != 0 || y != 0 {
		t.Fatalf("左上越界应夹到 (0,0)，实际 (%d,%d)", x, y)
	}
	screenW := int(systemMetric(smCxScreen))
	screenH := int(systemMetric(smCyScreen))
	x, y := clampShopPosition(99999, 99999)
	if x < 0 || y < 0 || x+shopPanelWidth > screenW || y+shopPanelHeight > screenH {
		t.Fatalf("右下越界应夹回屏幕内，实际 (%d,%d) 屏幕 %dx%d", x, y, screenW, screenH)
	}
	mid := 120
	if x, y := clampShopPosition(mid, mid); x != mid || y != mid {
		t.Fatalf("屏幕内的位置应保持不变，实际 (%d,%d)", x, y)
	}
}

func TestShopErrorMessageAndFeedSummary(t *testing.T) {
	cases := map[error]string{
		petstate.ErrInsufficientCoins: "星月币不足",
		petstate.ErrStockFull:         "上限",
		petstate.ErrNoStock:           "没有",
		petstate.ErrUnknownFood:       "未知食物",
		petstate.ErrInvalidQuantity:   "无效",
	}
	for err, want := range cases {
		if got := shopErrorMessage(err); !strings.Contains(got, want) {
			t.Errorf("shopErrorMessage(%v) = %q，应包含 %q", err, got, want)
		}
	}
	if got := shopErrorMessage(error(nil)); got != "操作失败" {
		t.Errorf("未知错误应回落通用提示，实际 %q", got)
	}

	pos := petstate.FeedOutcome{SatietyBefore: 40, SatietyAfter: 75, MoodDelta: 10}
	if got := shopFeedSummary(pos); !strings.Contains(got, "饱食+35") || !strings.Contains(got, "心情+10") || strings.Contains(got, "吃撑") {
		t.Errorf("玩家投喂摘要错误: %q", got)
	}
	neg := petstate.FeedOutcome{SatietyBefore: 85, SatietyAfter: 97, MoodDelta: -12, Overstuffed: true}
	summary := shopFeedSummary(neg)
	if !strings.Contains(summary, "饱食+12") || !strings.Contains(summary, "心情-12") || !strings.Contains(summary, "吃撑了") {
		t.Errorf("吃撑摘要错误: %q", summary)
	}
	zero := petstate.FeedOutcome{SatietyBefore: 20, SatietyAfter: 32, MoodDelta: 0}
	if got := shopFeedSummary(zero); !strings.Contains(got, "饱食+12") || strings.Contains(got, "心情") {
		t.Errorf("无心情变化时不应显示心情项: %q", got)
	}
}

func TestShopBuyerAndRecordHelpers(t *testing.T) {
	old := userDisplayName
	t.Cleanup(func() { userDisplayName = old })
	userDisplayName = func() string { return "   " }
	if got := shopBuyerName(); got != "玩家" {
		t.Fatalf("用户名空白时应回落默认买家，实际 %q", got)
	}
	userDisplayName = func() string { return " 子幽 " }
	if got := shopBuyerName(); got != "子幽" {
		t.Fatalf("应使用规范化后的用户名，实际 %q", got)
	}
	if got := shopRecordBuyer(""); got != "玩家" {
		t.Fatalf("空买家记录应显示玩家，实际 %q", got)
	}
	if got := shopRecordLabel(petstate.PurchaseRecord{Kind: "cake"}); got != "蛋糕" {
		t.Fatalf("记录缺标签时应从目录补齐，实际 %q", got)
	}
	if got := shopRecordLabel(petstate.PurchaseRecord{Kind: "cake", Label: "草莓蛋糕"}); got != "草莓蛋糕" {
		t.Fatalf("记录有标签时应优先使用，实际 %q", got)
	}
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, loc)
	at := time.Date(2027, 1, 1, 9, 5, 0, 0, loc)
	if got := shopRecordTime(at.UnixMilli(), now); got != "01-01 09:05" {
		t.Fatalf("购买记录时间格式错误: %q", got)
	}
	sameDay := time.Date(2027, 1, 1, 18, 30, 0, 0, loc)
	if got := shopExpiryText(sameDay.UnixMilli(), now); got != "至 18:30" {
		t.Fatalf("当日到期时间格式错误: %q", got)
	}
	nextDay := time.Date(2027, 1, 2, 8, 15, 0, 0, loc)
	if got := shopExpiryText(nextDay.UnixMilli(), now); got != "至 01-02 08:15" {
		t.Fatalf("跨日到期时间格式错误: %q", got)
	}
	if got := shopExpiryText(0, now); got != "" {
		t.Fatalf("无到期时间应返回空串，实际 %q", got)
	}
}
