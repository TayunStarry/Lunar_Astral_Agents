package desktoppet

// shop_refactor_test.go 悬浮小摊 / 面板吸附 / 30 秒自动折叠 / 投喂飞行 / WebP 食物图标回归测试。

import (
	"bytes"
	"image"
	"image/color"
	"io/fs"
	"path"
	"strings"
	"testing"

	"LunarSubsystem/AssetsEmbed"
	"LunarSubsystem/LunarHarness/engine/petstate"
	"github.com/chai2010/webp"
)

func TestEmbeddedFoodIconsAreWebPAndDecodable(t *testing.T) {
	fsys := assets_embed.DesktoppetFS()
	entries, err := fs.ReadDir(fsys, "items")
	if err != nil {
		t.Fatalf("读取嵌入 items 目录失败: %v", err)
	}
	if len(entries) != 6 {
		t.Fatalf("items 下应有 6 个食物图标，实际 %d", len(entries))
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".webp") {
			t.Fatalf("食物图标应全部为 WebP 扁平文件，发现 %q", entry.Name())
		}
	}
	for _, food := range petstate.Catalog() {
		if !strings.HasSuffix(food.Image, ".webp") {
			t.Errorf("%s 的图标路径不是 WebP: %q", food.Kind, food.Image)
		}
		data, err := fs.ReadFile(fsys, food.Image)
		if err != nil {
			t.Fatalf("缺少嵌入图标 %s: %v", food.Image, err)
		}
		w, h, hasAlpha, err := webp.GetInfo(data)
		if err != nil || w <= 0 || h <= 0 {
			t.Fatalf("%s WebP 文件头异常: %dx%d err=%v", food.Image, w, h, err)
		}
		if !hasAlpha {
			t.Errorf("%s 应保留透明通道", food.Image)
		}
		if _, err := webp.Decode(bytes.NewReader(data)); err != nil {
			t.Fatalf("%s 解码失败: %v", food.Image, err)
		}
		icon := loadFoodIcon(food.Kind, 44)
		if icon == nil {
			t.Fatalf("%s 加载 44px 图标失败", food.Kind)
		}
		if icon.Bounds().Dx() != 44 || icon.Bounds().Dy() != 44 {
			t.Fatalf("%s 图标画布应为 44×44，实际 %v", food.Kind, icon.Bounds())
		}
		content := straightContentBounds(icon)
		if content.Empty() {
			t.Fatalf("%s 图标内容为空", food.Kind)
		}
		if content.Dx() != 44 && content.Dy() != 44 {
			t.Errorf("%s 图标应按长边撑满 44px，实际内容 %v", food.Kind, content)
		}
		rowIcon := loadFoodIcon(food.Kind, 28)
		if rowIcon == nil || rowIcon.Bounds().Dx() != 28 || straightContentBounds(rowIcon).Empty() {
			t.Errorf("%s 库存行 28px 图标加载异常", food.Kind)
		}
		flight := foodFlightPixels(food.Kind)
		if len(flight) != shopFlyWindowSize*shopFlyWindowSize*4 {
			t.Fatalf("%s 飞行图标像素长度异常: %d", food.Kind, len(flight))
		}
		opaque := 0
		for i := 3; i < len(flight); i += 4 {
			if flight[i] > 0 {
				opaque++
			}
		}
		if opaque < shopFlyIconSize*shopFlyIconSize/3 {
			t.Errorf("%s 飞行图标可见像素过少: %d", food.Kind, opaque)
		}
	}
	// 旧的 PNG 食物图标不应再随资源嵌入。
	if _, err := fs.Stat(fsys, path.Join("items", "cake.png")); err == nil {
		t.Fatal("旧 items/cake.png 仍存在，应只保留 WebP 食物资源")
	}
}

func TestEmbeddedStallIconIsWebPAndDecodable(t *testing.T) {
	data, err := fs.ReadFile(assets_embed.DesktoppetFS(), stallIconAsset)
	if err != nil {
		t.Fatalf("缺少悬浮小摊嵌入图标 %s: %v", stallIconAsset, err)
	}
	if !strings.HasSuffix(stallIconAsset, ".webp") {
		t.Fatalf("小摊图标应为 WebP: %s", stallIconAsset)
	}
	w, h, hasAlpha, err := webp.GetInfo(data)
	if err != nil || w <= 0 || h <= 0 {
		t.Fatalf("小摊 WebP 文件头异常: %dx%d err=%v", w, h, err)
	}
	if !hasAlpha {
		t.Fatal("小摊图标应保留圆形徽章外的透明通道")
	}
	if w < 168 || h < 168 {
		t.Fatalf("小摊图标源分辨率过低，至少应为显示尺寸的 2 倍: %dx%d", w, h)
	}
	icon := loadStallIcon(stallArtSize)
	if icon == nil {
		t.Fatal("加载悬浮小摊图标失败")
	}
	if b := icon.Bounds(); b.Dx() != stallArtSize || b.Dy() != stallArtSize {
		t.Fatalf("小摊图标画布应为 %d×%d，实际 %v", stallArtSize, stallArtSize, b)
	}
	content := straightContentBounds(icon)
	if content.Empty() || content.Dx() < stallArtSize-2 || content.Dy() < stallArtSize-2 {
		t.Fatalf("小摊徽章应裁掉透明留白并撑满图标区域，实际内容 %v", content)
	}
}

func TestCompositeNRGBAOverBGRA(t *testing.T) {
	dst := []byte{
		255, 255, 255, 255, // 不透明白底 (BGRA)
		0, 0, 0, 0, // 全透明底
	}
	src := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	src.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 128})
	src.SetNRGBA(1, 0, color.NRGBA{R: 0, G: 0, B: 255, A: 255})
	compositeNRGBAOverBGRA(dst, 2, 1, src, 0, 0)

	// 半透明红叠白底 → 不透明粉红（R=255, G/B≈127）。
	if dst[3] != 255 || dst[2] < 254 || dst[1] < 126 || dst[1] > 128 || dst[0] < 126 || dst[0] > 128 {
		t.Fatalf("半透明合成结果异常: BGRA=%v", dst[0:4])
	}
	// 不透明蓝叠透明底 → 直通蓝。
	if dst[4] != 255 || dst[5] != 0 || dst[6] != 0 || dst[7] != 255 {
		t.Fatalf("透明底合成结果异常: BGRA=%v", dst[4:8])
	}
	// 越界绘制不应 panic 或破坏画布。
	compositeNRGBAOverBGRA(dst, 2, 1, src, -1, -1)
	compositeNRGBAOverBGRA(dst, 2, 1, src, 99, 99)
}

func TestStallAndPanelGeometry(t *testing.T) {
	// 面板优先贴在小摊右侧，竖直方向夹紧在屏幕内。
	x, y := shopPanelPosForStall(300, 400, 1920, 1080)
	if x != 300+stallIconSize+shopStallPanelGap {
		t.Fatalf("面板应贴在小摊右侧: x=%d", x)
	}
	if y != 8 {
		t.Fatalf("面板顶部应夹紧到 8px 边距: y=%d", y)
	}
	// 右侧放不下时改放左侧。
	x, y = shopPanelPosForStall(1400, 900, 1920, 1080)
	if want := 1400 - shopStallPanelGap - shopPanelWidth; x != want {
		t.Fatalf("右侧放不下应改放左侧: got=%d want=%d", x, want)
	}
	if want := 900 + stallIconSize - shopPanelHeight; y != want {
		t.Fatalf("面板底边应尽量与小摊底边对齐: got=%d want=%d", y, want)
	}
	// 小屏幕也不越界。
	x, y = shopPanelPosForStall(790, 1000, 800, 600)
	if x < 0 || x+shopPanelWidth > 800 || y < 0 {
		t.Fatalf("小屏幕面板位置越界: (%d,%d)", x, y)
	}

	if x, y := clampStallPositionTo(1920, 1080, -50, 2000); x != 0 || y != 1080-stallIconSize {
		t.Fatalf("小摊右下越界夹紧错误: (%d,%d)", x, y)
	}
	if x, y := clampStallPositionTo(1920, 1080, 120, 130); x != 120 || y != 130 {
		t.Fatalf("屏幕内的小摊坐标应保持不变: (%d,%d)", x, y)
	}
}

func TestShopStandPointBesideStallWithoutCovering(t *testing.T) {
	area := petWorkArea{left: 0, top: 0, right: 1920, bottom: 1040}
	stand := shopStandPoint(300, 400, 168, area)
	// 应站在小摊左侧，人物右边缘不盖住小摊左边缘。
	if stand.x+84 > 300-5 {
		t.Fatalf("月华应站在小摊左侧且不遮挡: x=%.1f", stand.x)
	}
	if y := stand.y; y-84 < 0 || y+84 > 1040 {
		t.Fatalf("站位越出工作区: y=%.1f", y)
	}
	if got := stand.y; got != 400+float64(stallIconSize)/2 {
		t.Fatalf("垂直方向应对齐小摊中心: %.1f", got)
	}
	// 左侧空间不足时改站右侧。
	edge := shopStandPoint(4, 400, 168, area)
	if edge.x-84 < 4+stallIconSize+5 {
		t.Fatalf("左侧放不下时应站到小摊右侧: x=%.1f", edge.x)
	}
	// 小摊贴近底部时垂直站位仍夹紧在工作区内。
	bottom := shopStandPoint(300, 1000, 168, area)
	if bottom.y+84 > 1040 || bottom.y-84 < 0 {
		t.Fatalf("靠底站位越界: y=%.1f", bottom.y)
	}
}

func TestShopAutoCollapseAfterThirtySeconds(t *testing.T) {
	const start int64 = 100000
	if shopShouldAutoCollapse(start+29999, start, true, false) {
		t.Fatal("未满 30 秒不应折叠")
	}
	if !shopShouldAutoCollapse(start+shopIdleCollapseMS, start, true, false) {
		t.Fatal("满 30 秒无操作应自动折叠")
	}
	if shopShouldAutoCollapse(start+99999, start, true, true) {
		t.Fatal("正在交互（按下/拖拽）时不应折叠")
	}
	if shopShouldAutoCollapse(start+99999, start, false, false) {
		t.Fatal("面板未展开时不应触发折叠")
	}
	if shopShouldAutoCollapse(start+99999, 0, true, false) {
		t.Fatal("无有效操作时间戳时不应折叠")
	}
}

func TestShopIconRectsInsideCardsAndRows(t *testing.T) {
	for i, kind := range shopFoodKinds() {
		card := shopFoodCardRect(i)
		icon := shopFoodCardIconRect(card)
		if icon.x < card.x || icon.y < card.y || icon.x+icon.w > card.x+card.w || icon.y+icon.h > card.y+card.h {
			t.Fatalf("%s 商品图标越出卡片: icon=%+v card=%+v", kind, icon, card)
		}
		if icon.x+icon.w > card.x+62 {
			t.Fatalf("%s 商品图标不应侵入文字区: icon右边缘=%d 文字起点=%d", kind, icon.x+icon.w, card.x+62)
		}
		for _, qty := range []int{1, 5} {
			btn := shopBuyButtonRect(card, qty)
			if rectsOverlap(icon, btn) {
				t.Fatalf("%s 商品图标与买%d按钮重叠", kind, qty)
			}
		}
		row := shopInvRowRect(i)
		rowIcon := shopFoodInvIconRect(row)
		if rowIcon.x < row.x || rowIcon.y < row.y || rowIcon.x+rowIcon.w > row.x+row.w || rowIcon.y+rowIcon.h > row.y+row.h {
			t.Fatalf("%s 库存图标越出库存行: icon=%+v row=%+v", kind, rowIcon, row)
		}
		if rowIcon.x+rowIcon.w > row.x+40 {
			t.Fatalf("%s 库存图标不应侵入名称文字区: icon右边缘=%d", kind, rowIcon.x+rowIcon.w)
		}
		if rectsOverlap(rowIcon, shopFeedButtonRect(row)) {
			t.Fatalf("%s 库存图标与喂按钮重叠", kind)
		}
	}
}

func rectsOverlap(a, b shopRect) bool {
	return a.x < b.x+b.w && a.x+a.w > b.x && a.y < b.y+b.h && a.y+a.h > b.y
}

func TestFoodFlightProgressAndCurve(t *testing.T) {
	if got := shopFeedFlightProgress(0, 99999); got != 0 {
		t.Fatalf("无起飞时间进度应为 0，实际 %v", got)
	}
	if got := shopFeedFlightProgress(1000, 999); got != 0 {
		t.Fatalf("起飞前进度应为 0，实际 %v", got)
	}
	if got := shopFeedFlightProgress(1000, 1000); got != 0 {
		t.Fatalf("起飞瞬间进度应为 0，实际 %v", got)
	}
	if got := shopFeedFlightProgress(1000, 1000+shopFeedFlightMS/2); got < 0.49 || got > 0.51 {
		t.Fatalf("飞行中点进度应约 0.5，实际 %v", got)
	}
	if got := shopFeedFlightProgress(1000, 1000+shopFeedFlightMS); got != 1 {
		t.Fatalf("到达时间进度应为 1，实际 %v", got)
	}
	if got := shopFeedFlightProgress(1000, 1000+shopFeedFlightMS*10); got != 1 {
		t.Fatalf("超时进度应夹紧为 1，实际 %v", got)
	}

	start := petPoint{x: 100, y: 300}
	target := petPoint{x: 500, y: 200}
	if got := shopFeedFlightPoint(start, target, 0); got != start {
		t.Fatalf("t=0 应位于起点: %+v", got)
	}
	if got := shopFeedFlightPoint(start, target, 1); got != target {
		t.Fatalf("t=1 应抵达目标: %+v", got)
	}
	mid := shopFeedFlightPoint(start, target, 0.5)
	if mid.x < start.x || mid.x > target.x {
		t.Fatalf("中点 x 应在起终点之间: %+v", mid)
	}
	if mid.y >= start.y-20 || mid.y >= target.y-20 {
		t.Fatalf("飞行轨迹应向上拱起明显高于两端: mid=%+v start=%+v target=%+v", mid, start, target)
	}
	prevX := start.x
	for i := 1; i <= 10; i++ {
		p := shopFeedFlightPoint(start, target, float64(i)/10)
		if p.x < prevX-0.001 {
			t.Fatalf("飞行 x 应单调向目标推进: step=%d prev=%.2f cur=%.2f", i, prevX, p.x)
		}
		prevX = p.x
	}
}
