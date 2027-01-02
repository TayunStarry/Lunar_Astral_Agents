package desktoppet

// shop_layout_test.go 小卖铺面板布局、按钮命中与窗口内约束测试（纯几何，无窗口依赖）。

import "testing"

func TestShopLayoutBoundsAndNoOverlap(t *testing.T) {
	if shops := shopFoodKinds(); len(shops) != 6 {
		t.Fatalf("小卖铺应展示 6 种食物，实际 %d: %v", len(shops), shops)
	}
	seen := map[string]bool{}
	for i, kind := range shopFoodKinds() {
		if seen[kind] {
			t.Fatalf("食物种类重复: %s", kind)
		}
		seen[kind] = true
		card := shopFoodCardRect(i)
		if card.x < 0 || card.y < 0 || card.x+card.w > shopPanelWidth || card.y+card.h > shopPanelHeight {
			t.Errorf("第 %d 张食物卡片越界: %+v", i, card)
		}
		buy1 := shopBuyButtonRect(card, 1)
		buy5 := shopBuyButtonRect(card, 5)
		for _, btn := range []shopRect{buy1, buy5} {
			if btn.x < card.x || btn.y < card.y || btn.x+btn.w > card.x+card.w || btn.y+btn.h > card.y+card.h {
				t.Errorf("购买按钮超出卡片范围: card=%+v btn=%+v", card, btn)
			}
		}
		if buy1.x+buy1.w > buy5.x {
			t.Errorf("买1与买5按钮重叠: %+v %+v", buy1, buy5)
		}
		// 不同卡片不应重叠。
		for j := 0; j < i; j++ {
			other := shopFoodCardRect(j)
			if card.x < other.x+other.w && other.x < card.x+card.w && card.y < other.y+other.h && other.y < card.y+card.h {
				t.Errorf("卡片 %d 与 %d 重叠: %+v %+v", i, j, card, other)
			}
		}
		row := shopInvRowRect(i)
		if row.x < 0 || row.y < 0 || row.x+row.w > shopPanelWidth || row.y+row.h > shopPanelHeight {
			t.Errorf("第 %d 行库存越界: %+v", i, row)
		}
		if row.y < card.y+card.h {
			t.Errorf("库存行 %d 应位于商品卡片下方: row=%+v card=%+v", i, row, card)
		}
		feed := shopFeedButtonRect(row)
		if feed.x < row.x || feed.x+feed.w > row.x+row.w || feed.y < row.y || feed.y+feed.h > row.y+row.h {
			t.Errorf("喂食按钮超出库存行: row=%+v feed=%+v", row, feed)
		}
	}
}

func TestShopHitTestActionsAndDragArea(t *testing.T) {
	foods := shopFoodKinds()
	for i, kind := range foods {
		card := shopFoodCardRect(i)
		buy1 := shopBuyButtonRect(card, 1)
		hit, ok := shopHitTest(foods, buy1.x+buy1.w/2, buy1.y+buy1.h/2)
		if !ok || hit.action != shopActionBuy1 || hit.kind != kind {
			t.Fatalf("买1按钮命中错误: %+v ok=%v", hit, ok)
		}
		if qty := shopActionQty(hit.action); qty != 1 {
			t.Fatalf("买1对应份数=%d，期望 1", qty)
		}
		buy5 := shopBuyButtonRect(card, 5)
		hit, ok = shopHitTest(foods, buy5.x+buy5.w/2, buy5.y+buy5.h/2)
		if !ok || hit.action != shopActionBuy5 || hit.kind != kind {
			t.Fatalf("买5按钮命中错误: %+v ok=%v", hit, ok)
		}
		if qty := shopActionQty(hit.action); qty != 5 {
			t.Fatalf("买5对应份数=%d，期望 5", qty)
		}
		row := shopInvRowRect(i)
		feed := shopFeedButtonRect(row)
		hit, ok = shopHitTest(foods, feed.x+feed.w/2, feed.y+feed.h/2)
		if !ok || hit.action != shopActionFeed || hit.kind != kind {
			t.Fatalf("投喂按钮命中错误: %+v ok=%v", hit, ok)
		}
		// 卡片/行内的非按钮区域应留给拖动。
		if _, ok := shopHitTest(foods, card.x+4, card.y+4); ok {
			t.Errorf("商品卡片空白处不应触发按钮命中")
		}
		if _, ok := shopHitTest(foods, row.x+10, row.y+row.h/2); ok {
			t.Errorf("库存行空白处不应触发按钮命中")
		}
	}
	// 标题、记录栏、底部应作为拖动区域。
	for _, p := range [][2]int{{10, 10}, {shopRecordsX + 10, shopRecordsY + 10}, {shopPanelWidth / 2, shopFooterY}} {
		if hit, ok := shopHitTest(foods, p[0], p[1]); ok {
			t.Errorf("坐标 (%d,%d) 不应命中按钮，实际 %+v", p[0], p[1], hit)
		}
	}
	if qty := shopActionQty("unknown"); qty != 0 {
		t.Fatalf("未知动作份数应为 0，实际 %d", qty)
	}
}

func TestShopBalancePillLayout(t *testing.T) {
	pill := shopBalancePillRect()
	if pill.x < 0 || pill.y < 0 || pill.x+pill.w > shopPanelWidth || pill.y+pill.h > shopHeaderLineY+8 {
		t.Fatalf("余额胶囊应在标题栏内: %+v", pill)
	}
	if pill.x <= shopPad+200 {
		t.Fatalf("余额胶囊不应与左侧标题文字重叠: %+v", pill)
	}
	// 右栏记录区不应与左侧商品/库存区域重叠。
	if shopRecordsX <= shopLeftX+shopLeftW {
		t.Fatalf("记录栏 x=%d 与左列重叠（左列结束于 %d）", shopRecordsX, shopLeftX+shopLeftW)
	}
	if shopRecordsX+shopRecordsW > shopPanelWidth-shopPad+shopPad {
		t.Fatalf("记录栏越界: x=%d w=%d", shopRecordsX, shopRecordsW)
	}
	// 30 条记录行高之和应容纳在记录栏高度内。
	if shopRecordTopY+shopRecordRows*shopRecordLineH > shopRecordsY+shopRecordsH {
		t.Fatalf("30 条记录总高度 %d 超出记录栏底边 %d", shopRecordTopY+shopRecordRows*shopRecordLineH, shopRecordsY+shopRecordsH)
	}
}
