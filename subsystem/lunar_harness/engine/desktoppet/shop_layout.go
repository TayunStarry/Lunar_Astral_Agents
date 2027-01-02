package desktoppet

import (
	"math"

	"LunarSubsystem/LunarHarness/engine/petstate"
)

// shop_layout.go 小卖铺面板的纯几何布局与命中测试（不依赖窗口系统，便于单元测试）。
//
// 布局（620×720）：
//   - 顶部：标题 + 星月币余额胶囊 + 说明；
//   - 左列：商品卡片 2×3（买1 / 买5）+ 库存列表 6 行（喂）；
//   - 右列：最近 30 条购买记录（谁 / 何时 / 什么食物 / 几份）；
//   - 底部：操作反馈（toast）或月华当前饱食 / 心情状态。

// 小卖铺按钮动作标识。
const (
	shopActionBuy1 = "buy1"
	shopActionBuy5 = "buy5"
	shopActionFeed = "feed"
)

// shopRect 面板客户区矩形。
type shopRect struct {
	x, y, w, h int
}

// contains 判断客户区坐标是否落在矩形内。
func (r shopRect) contains(px, py int) bool {
	return px >= r.x && px < r.x+r.w && py >= r.y && py < r.y+r.h
}

// buyerQty 购买动作对应的份数。
func shopActionQty(action string) int {
	switch action {
	case shopActionBuy5:
		return 5
	case shopActionBuy1:
		return 1
	default:
		return 0
	}
}

// shopFoodCardRect 第 index 张食物卡片的矩形。
func shopFoodCardRect(index int) shopRect {
	col := index % 2
	row := index / 2
	return shopRect{
		x: shopLeftX + col*(shopFoodCardW+shopFoodColGap),
		y: shopFoodCardsY + row*(shopFoodCardH+shopFoodRowGap),
		w: shopFoodCardW,
		h: shopFoodCardH,
	}
}

// shopFoodCardIconRect 商品卡片内食物图片的绘制区域（44×44，位于卡片左上角浅色底托上）。
func shopFoodCardIconRect(card shopRect) shopRect {
	return shopRect{x: card.x + 10, y: card.y + 10, w: 44, h: 44}
}

// shopFoodInvIconRect 库存行内食物图片的绘制区域（28×28，位于行首底托上）。
func shopFoodInvIconRect(row shopRect) shopRect {
	return shopRect{x: row.x + 6, y: row.y + 3, w: 28, h: 28}
}

// shopBuyButtonRect 卡片内的购买按钮（qty=1 或 5）。
func shopBuyButtonRect(card shopRect, qty int) shopRect {
	r := shopRect{w: shopBuyBtnW, h: shopBuyBtnH, y: card.y + card.h - 10 - shopBuyBtnH}
	if qty >= 5 {
		r.x = card.x + card.w - 10 - shopBuyBtnW
	} else {
		r.x = card.x + card.w - 10 - shopBuyBtnW - 4 - shopBuyBtnW
	}
	return r
}

// shopInvRowRect 第 index 行库存项矩形。
func shopInvRowRect(index int) shopRect {
	return shopRect{
		x: shopLeftX,
		y: shopInvRowsY + index*(shopInvRowH+shopInvRowGap),
		w: shopLeftW,
		h: shopInvRowH,
	}
}

// shopFeedButtonRect 库存行内的投喂按钮。
func shopFeedButtonRect(row shopRect) shopRect {
	return shopRect{
		x: row.x + row.w - 8 - shopFeedBtnW,
		y: row.y + (row.h-shopFeedBtnH)/2,
		w: shopFeedBtnW,
		h: shopFeedBtnH,
	}
}

// shopBalancePillRect 顶部余额胶囊矩形。
func shopBalancePillRect() shopRect {
	return shopRect{x: shopPanelWidth - shopPad - 176, y: 16, w: 176, h: 34}
}

// shopHit 在客户区坐标处命中的按钮动作与食物种类。
type shopHit struct {
	action string
	kind   string
}

// shopHitTest 检测面板坐标是否命中可点击按钮；未命中返回 ok=false（用于拖拽面板）。
func shopHitTest(foods []string, px, py int) (shopHit, bool) {
	for index, kind := range foods {
		card := shopFoodCardRect(index)
		if shopBuyButtonRect(card, 1).contains(px, py) {
			return shopHit{action: shopActionBuy1, kind: kind}, true
		}
		if shopBuyButtonRect(card, 5).contains(px, py) {
			return shopHit{action: shopActionBuy5, kind: kind}, true
		}
	}
	for index, kind := range foods {
		row := shopInvRowRect(index)
		if shopFeedButtonRect(row).contains(px, py) {
			return shopHit{action: shopActionFeed, kind: kind}, true
		}
	}
	return shopHit{}, false
}

// shopFoodKinds 按目录顺序返回全部食物种类标识。
func shopFoodKinds() []string {
	catalog := petstate.Catalog()
	kinds := make([]string, len(catalog))
	for i, food := range catalog {
		kinds[i] = food.Kind
	}
	return kinds
}

// shopPanelPosForStall 计算展开面板的屏幕位置：优先贴在小摊右侧，放不下改放左侧；
// 水平与垂直方向都夹紧在屏幕 8px 边距内，面板底边尽量与小摊底边对齐。
func shopPanelPosForStall(stallX, stallY, screenW, screenH int) (int, int) {
	const margin = 8
	maxX := screenW - shopPanelWidth - margin
	if maxX < 0 {
		maxX = 0
	}
	x := stallX + stallIconSize + shopStallPanelGap
	if x+shopPanelWidth > screenW-margin {
		x = stallX - shopStallPanelGap - shopPanelWidth
	}
	if x < margin {
		x = margin
	}
	if x > maxX {
		x = maxX
	}
	minY := margin
	maxY := screenH - shopPanelHeight - margin
	if maxY < minY {
		maxY = minY
	}
	y := stallY + stallIconSize - shopPanelHeight
	if y < minY {
		y = minY
	}
	if y > maxY {
		y = maxY
	}
	return x, y
}

// clampStallPositionTo 把小摊图标左上角约束在屏幕内（允许放到桌面任意位置）。
func clampStallPositionTo(screenW, screenH, x, y int) (int, int) {
	maxX := screenW - stallIconSize
	maxY := screenH - stallIconSize
	if maxX < 0 {
		maxX = 0
	}
	if maxY < 0 {
		maxY = 0
	}
	if x < 0 {
		x = 0
	} else if x > maxX {
		x = maxX
	}
	if y < 0 {
		y = 0
	} else if y > maxY {
		y = maxY
	}
	return x, y
}

// shopStandPoint 计算月华到小摊后的站位中心点：优先站在小摊左侧，左侧放不下改站右侧，
// 不遮挡小摊图标；垂直方向与小摊中心对齐并夹紧在工作区内。
func shopStandPoint(stallX, stallY, petSize int, area petWorkArea) petPoint {
	const margin = 8.0
	const gap = 6.0
	half := float64(petSize) / 2
	minCX := area.left + margin + half
	maxCX := area.right - margin - half
	if maxCX < minCX {
		maxCX = minCX
	}
	leftCenter := float64(stallX) - gap - half
	rightCenter := float64(stallX+stallIconSize) + gap + half
	cx := leftCenter
	if cx < minCX {
		cx = rightCenter
	}
	if cx > maxCX {
		if leftCenter >= minCX && leftCenter <= maxCX {
			cx = leftCenter
		} else if cx > maxCX {
			cx = math.Max(minCX, math.Min(maxCX, cx))
		}
	}
	if cx < minCX {
		cx = minCX
	}
	minCY := area.top + margin + half
	maxCY := area.bottom - margin - half
	if maxCY < minCY {
		maxCY = minCY
	}
	cy := float64(stallY + stallIconSize/2)
	if cy < minCY {
		cy = minCY
	} else if cy > maxCY {
		cy = maxCY
	}
	return petPoint{x: cx, y: cy}
}

// shopShouldAutoCollapse 展开面板在无操作达到 shopIdleCollapseMS（30 秒）后应自动折叠。
func shopShouldAutoCollapse(nowMS, lastInteractMS int64, expanded, interacting bool) bool {
	if !expanded || interacting || lastInteractMS <= 0 {
		return false
	}
	return nowMS-lastInteractMS >= shopIdleCollapseMS
}
