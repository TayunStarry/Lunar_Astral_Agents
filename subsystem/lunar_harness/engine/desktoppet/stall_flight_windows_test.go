//go:build windows

package desktoppet

// stall_flight_windows_test.go 悬浮小摊与投喂飞行渲染 / 到达结算回归测试。

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
	"time"

	"LunarSubsystem/LunarHarness/engine/petstate"
	"LunarSubsystem/LunarHarness/internal/testenv"
)

func TestStallAndShopRenderSmokeWithFoodIcons(t *testing.T) {
	idle := renderStallPixels(false, false, 0)
	if len(idle) != stallIconSize*stallIconSize*4 {
		t.Fatalf("小摊图标像素长度异常: %d", len(idle))
	}
	if countNonZeroAlpha(idle) < stallIconSize*stallIconSize/4 {
		t.Fatal("小摊图标疑似空白")
	}
	active := renderStallPixels(true, true, 12)
	if len(active) != len(idle) || countNonZeroAlpha(active) < stallIconSize*stallIconSize/4 {
		t.Fatal("展开/按下/角标态小摊图标渲染异常")
	}
	changed := false
	for i := range idle {
		if idle[i] != active[i] {
			changed = true
			break
		}
	}
	if !changed {
		t.Fatal("展开态小摊图标应与空闲态不同")
	}
	if colors := countDistinctBGRA(idle, stallIconSize, shopRect{x: 12, y: 11, w: 60, h: 60}); colors < 180 {
		t.Fatalf("小摊主体应绘制精致的插画徽章（颜色数过少: %d）", colors)
	}
	pressedOnly := renderStallPixels(false, true, 0)
	if bytes.Equal(idle, pressedOnly) {
		t.Fatal("按下态小摊图标应与空闲态不同")
	}
	activeOnly := renderStallPixels(true, false, 0)
	if bytes.Equal(idle, activeOnly) {
		t.Fatal("仅展开状态也应改变小摊图标（外圈高亮）")
	}

	testenv.Isolate(t)
	petstate.ResetForTest()
	now := time.Now()
	petstate.EnsureDaily(now)
	snap := petstate.Snapshot(now)
	panel := renderShopPixels(&petWindow{}, now, snap)
	if len(panel) != shopPanelWidth*shopPanelHeight*4 {
		t.Fatalf("小卖铺像素长度异常: %d", len(panel))
	}
	if countNonZeroAlpha(panel) < shopPanelWidth*shopPanelHeight/2 {
		t.Fatal("小卖铺面板疑似空白")
	}
	// 商品卡片与库存行的食物图片区域应出现丰富的食物插画颜色，而不是单一文字色块背景。
	for _, kind := range []string{"cake", "burger"} {
		index := shopFoodIndex(kind)
		cardRect := shopFoodCardIconRect(shopFoodCardRect(index))
		if colors := countDistinctBGRA(panel, shopPanelWidth, cardRect); colors < 40 {
			t.Errorf("%s 商品卡片食物图片区域颜色数过少: %d", kind, colors)
		}
		rowRect := shopFoodInvIconRect(shopInvRowRect(index))
		if colors := countDistinctBGRA(panel, shopPanelWidth, rowRect); colors < 25 {
			t.Errorf("%s 库存行食物图片区域颜色数过少: %d", kind, colors)
		}
	}
}

func countDistinctBGRA(pixels []byte, width int, rect shopRect) int {
	seen := map[uint32]struct{}{}
	for y := rect.y; y < rect.y+rect.h; y++ {
		for x := rect.x; x < rect.x+rect.w; x++ {
			di := (y*width + x) * 4
			if di+3 >= len(pixels) {
				continue
			}
			key := uint32(pixels[di]) | uint32(pixels[di+1])<<8 | uint32(pixels[di+2])<<16 | uint32(pixels[di+3])<<24
			seen[key] = struct{}{}
		}
	}
	return len(seen)
}

func newFlightTestPet() *petWindow {
	// 投喂反馈会在当前线程创建并操作状态胶囊窗口；锁住 OS 线程避免 goroutine 迁移导致跨线程窗口调用阻塞。
	runtime.LockOSThread()
	return &petWindow{
		size:    168,
		x:       400,
		y:       300,
		display: newDisplayController(),
	}
}

func TestFeedFlightAppliesOnlyOnArrival(t *testing.T) {
	testenv.Isolate(t)
	petstate.ResetForTest()
	now := time.Now()
	petstate.EnsureDaily(now)
	if _, err := petstate.Buy(now, "测试", "cake", 1); err != nil {
		t.Fatalf("购买蛋糕失败: %v", err)
	}
	before := petstate.Snapshot(now)
	pet := newFlightTestPet()
	startMS := now.UnixMilli()
	pet.feedFlight = &foodFlightState{kind: "cake", startMS: startMS, startX: 100, startY: 100}

	// 飞行途中（300ms）：库存与饱食度、心情均不应提前变化。
	pet.tickFeedFlight(now.Add(300*time.Millisecond), startMS+300)
	if pet.feedFlight == nil {
		t.Fatal("飞行途中不应清除飞行状态")
	}
	mid := petstate.Snapshot(now)
	if mid.InventoryCount("cake") != before.InventoryCount("cake") {
		t.Fatalf("抵达前不应扣减库存: before=%d mid=%d", before.InventoryCount("cake"), mid.InventoryCount("cake"))
	}
	if mid.SatietyOf(petstate.PersonaLunar) != before.SatietyOf(petstate.PersonaLunar) ||
		mid.MoodOf(petstate.PersonaLunar) != before.MoodOf(petstate.PersonaLunar) {
		t.Fatalf("抵达前不应结算进食数值: before=%+v mid=%+v", before, mid)
	}

	// 抵达（700ms）：结算进食，库存扣 1，饱食度恢复，飞行状态清空。
	pet.tickFeedFlight(now.Add(shopFeedFlightMS*time.Millisecond), startMS+shopFeedFlightMS)
	if pet.feedFlight != nil {
		t.Fatal("抵达后应清除飞行状态")
	}
	after := petstate.Snapshot(now)
	if after.InventoryCount("cake") != before.InventoryCount("cake")-1 {
		t.Fatalf("抵达后库存应扣减 1: before=%d after=%d", before.InventoryCount("cake"), after.InventoryCount("cake"))
	}
	if after.SatietyOf(petstate.PersonaLunar) <= before.SatietyOf(petstate.PersonaLunar) {
		t.Fatalf("抵达后应恢复饱食度: before=%d after=%d", before.SatietyOf(petstate.PersonaLunar), after.SatietyOf(petstate.PersonaLunar))
	}
	if pet.shopToast == "" || !strings.Contains(pet.shopToast, "已投喂月华") {
		t.Fatalf("抵达后应设置投喂反馈 toast，实际 %q", pet.shopToast)
	}
	// 再次 tick 不应重复结算。
	pet.tickFeedFlight(now.Add(800*time.Millisecond), startMS+800)
	again := petstate.Snapshot(now)
	if again.InventoryCount("cake") != after.InventoryCount("cake") ||
		again.SatietyOf(petstate.PersonaLunar) != after.SatietyOf(petstate.PersonaLunar) {
		t.Fatal("抵达反馈不应重复结算")
	}
}

func TestFeedFlightStockExpiredBeforeArrival(t *testing.T) {
	testenv.Isolate(t)
	petstate.ResetForTest()
	now := time.Now()
	petstate.EnsureDaily(now)
	if _, err := petstate.Buy(now, "测试", "burger", 1); err != nil {
		t.Fatalf("购买汉堡失败: %v", err)
	}
	before := petstate.Snapshot(now)
	pet := newFlightTestPet()
	startMS := now.UnixMilli()
	pet.feedFlight = &foodFlightState{kind: "burger", startMS: startMS, startX: 100, startY: 100}

	// 一天后再抵达：库存已过期被清理，抵达时按失败处理，不应恢复属性。
	arrival := now.Add(petstate.InventoryShelfLife + time.Minute)
	pet.tickFeedFlight(arrival, startMS+shopFeedFlightMS)
	if pet.feedFlight != nil {
		t.Fatal("过期抵达后应清除飞行状态")
	}
	after := petstate.Snapshot(arrival)
	if after.SatietyOf(petstate.PersonaLunar) != before.SatietyOf(petstate.PersonaLunar) {
		t.Fatalf("库存过期不应结算饱食度: before=%d after=%d", before.SatietyOf(petstate.PersonaLunar), after.SatietyOf(petstate.PersonaLunar))
	}
	if after.InventoryCount("burger") != 0 {
		t.Fatalf("过期库存应被清理，实际 %d", after.InventoryCount("burger"))
	}
	if pet.shopToast == "" || !strings.Contains(pet.shopToast, "没有") {
		t.Fatalf("过期抵达应提示库存没有该食物，实际 %q", pet.shopToast)
	}
	_ = before
}

func TestStartFeedFlightRejectsWhenBusyOrEmpty(t *testing.T) {
	testenv.Isolate(t)
	petstate.ResetForTest()
	now := time.Now()
	petstate.EnsureDaily(now)
	pet := newFlightTestPet()

	// 没有库存：直接拒绝，不进入飞行状态，也不创建飞行窗口。
	if pet.startFeedFlight("cake", now) {
		t.Fatal("库存为空时不应起飞")
	}
	if pet.feedFlight != nil || pet.flyHwnd != 0 {
		t.Fatal("拒绝起飞不应保留飞行状态或窗口")
	}
	if !strings.Contains(pet.shopToast, "没有") {
		t.Fatalf("空库存应提示没有食物，实际 %q", pet.shopToast)
	}

	// 有库存但已有一次飞行进行中：提示等待且不覆盖当前飞行。
	if _, err := petstate.Buy(now, "测试", "cake", 1); err != nil {
		t.Fatalf("购买失败: %v", err)
	}
	pet.feedFlight = &foodFlightState{kind: "cake", startMS: now.UnixMilli()}
	pet.shopToast = ""
	if pet.startFeedFlight("cake", now) {
		t.Fatal("已有飞行时不应重复起飞")
	}
	if pet.feedFlight == nil || pet.feedFlight.startMS != now.UnixMilli() {
		t.Fatal("已有飞行状态不应被覆盖")
	}
	if !strings.Contains(pet.shopToast, "正在吃") {
		t.Fatalf("忙碌时应提示正在吃上一份，实际 %q", pet.shopToast)
	}
}
