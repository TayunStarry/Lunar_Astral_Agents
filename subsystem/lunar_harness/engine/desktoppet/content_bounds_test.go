package desktoppet

// content_bounds_test.go 人物内容边界测量与尺寸补偿算法测试。

import (
	"image"
	"image/color"
	"testing"
)

func newTestSprite(w, h int, rect image.Rectangle, alpha uint8) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 240, G: 128, B: 64, A: alpha})
		}
	}
	return img
}

func TestStraightContentBoundsThreshold(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 80))
	// 极淡光晕（alpha <= 16）不应算入人物边界。
	img.SetNRGBA(2, 2, color.NRGBA{R: 255, G: 255, B: 255, A: petContentAlphaThreshold})
	img.SetNRGBA(10, 12, color.NRGBA{R: 200, G: 100, B: 50, A: petContentAlphaThreshold + 1})
	img.SetNRGBA(30, 40, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	got := straightContentBounds(img)
	want := image.Rect(10, 12, 31, 41)
	if got != want {
		t.Fatalf("内容边界 = %v，期望 %v", got, want)
	}
	empty := image.NewNRGBA(image.Rect(0, 0, 20, 20))
	if b := straightContentBounds(empty); !b.Empty() {
		t.Fatalf("全透明图片应返回空边界，实际 %v", b)
	}
}

func TestScalePetSpriteNormalizesDifferentPadding(t *testing.T) {
	const size = 160
	// 两张画布中的内容高度、宽度完全一致，只是四周透明留白不同。
	a := newTestSprite(512, 512, image.Rect(60, 30, 260, 430), 255)   // 200×400，底部留 82
	b := newTestSprite(512, 512, image.Rect(250, 100, 450, 500), 255) // 200×400，底部贴边
	da := scalePetSprite(a, straightContentBounds(a), size)
	db := scalePetSprite(b, straightContentBounds(b), size)

	ba := straightContentBounds(da)
	bb := straightContentBounds(db)
	if ba != bb {
		t.Fatalf("相同人物内容尺寸经补偿后边界应完全一致: %v vs %v", ba, bb)
	}
	if ba.Dy() != size {
		t.Fatalf("内容高度应映射到画布高度 %d，实际 %d", size, ba.Dy())
	}
	if ba.Dx() != size*200/400 {
		t.Fatalf("内容宽度应按比例缩放为 %d，实际 %d", size*200/400, ba.Dx())
	}
	if ba.Max.Y != size {
		t.Fatalf("人物底边应贴齐画布底部 %d，实际 %d", size, ba.Max.Y)
	}
	if ba.Min.X < 0 || ba.Max.X > size {
		t.Fatalf("水平方向不应越界: %v", ba)
	}
	centerOffset := (ba.Min.X + ba.Max.X) / 2
	if diff := centerOffset - size/2; diff < -1 || diff > 1 {
		t.Fatalf("人物应水平居中，中心偏移 %d", diff)
	}
}

func TestScalePetSpriteWideContentConstrainedByWidth(t *testing.T) {
	const size = 120
	src := newTestSprite(512, 512, image.Rect(100, 200, 400, 300), 255) // 300×100 横向内容
	dst := scalePetSprite(src, straightContentBounds(src), size)
	b := straightContentBounds(dst)
	if b.Dx() != size {
		t.Fatalf("过宽内容应按宽度约束到 %d，实际宽度 %d", size, b.Dx())
	}
	if b.Max.Y != size {
		t.Fatalf("宽内容同样应底边对齐，实际底边 %d", b.Max.Y)
	}
	if b.Dy() < size/3-1 || b.Dy() > size/3+1 {
		t.Fatalf("宽内容高度应按比例缩放约 %d，实际 %d", size/3, b.Dy())
	}
}

func TestScalePetSpriteEmptyBoundsFallsBackToCanvasScale(t *testing.T) {
	src := newTestSprite(64, 64, image.Rect(16, 16, 48, 48), 255)
	dst := scalePetSprite(src, image.Rectangle{}, 32)
	if dst.Bounds().Dx() != 32 || dst.Bounds().Dy() != 32 {
		t.Fatalf("空边界应回退为整图缩放，实际边界 %v", dst.Bounds())
	}
	if b := straightContentBounds(dst); b.Empty() {
		t.Fatal("回退缩放后应保留人物内容")
	}
}

func TestEmbeddedFramesVisualSizeConsistent(t *testing.T) {
	const size = 160
	names := []string{
		"idle_S.webp", "idle_SW.webp", "idle_SE.webp",
		"idle_S_blink.webp", "idle_SW_blink.webp", "idle_SE_blink.webp",
		"cake.webp", "burger.webp", "watermelon.webp", "noodles.webp", "drink.webp", "fruit_tea.webp",
	}
	minH, maxH := size, 0
	for _, name := range names {
		img, err := loadPetFrame(name, size)
		if err != nil {
			t.Fatalf("加载 %s 失败: %v", name, err)
		}
		b := straightContentBounds(img)
		if b.Empty() {
			t.Fatalf("%s 缩放后没有人物内容", name)
		}
		if b.Max.Y != size {
			t.Errorf("%s 人物底边应贴齐画布底部 %d，实际 %d", name, size, b.Max.Y)
		}
		if b.Min.Y != 0 {
			// 绝大多数人物帧以高度为约束，顶部应贴齐画布顶部；若受宽度约束则允许顶部留白。
			if b.Dx() < size {
				t.Errorf("%s 以高度为约束时顶部应贴齐，实际 minY=%d maxY=%d", name, b.Min.Y, b.Max.Y)
			}
		}
		if b.Dy() < minH {
			minH = b.Dy()
		}
		if b.Dy() > maxH {
			maxH = b.Dy()
		}
	}
	if maxH-minH > 2 {
		t.Fatalf("不同状态帧人物视觉高度应一致（误差≤2px），实际范围 %d..%d", minH, maxH)
	}
	if maxH != size {
		t.Fatalf("人物高度应补偿到画布高度 %d，实际最大 %d", size, maxH)
	}
}

func TestEmbeddedAnimatedClipUsesUnionBounds(t *testing.T) {
	const size = 96
	clip, err := loadAnimatedAsset("move-s.webp", size)
	if err != nil {
		t.Fatalf("加载 move-s.webp 失败: %v", err)
	}
	if len(clip.frames) == 0 {
		t.Fatal("动画应包含帧")
	}
	minY := size
	maxY := 0
	maxBottom := 0
	for i, frame := range clip.frames {
		b := straightContentBounds(frame)
		if b.Empty() {
			t.Fatalf("第 %d 帧没有人物内容", i)
		}
		// 所有帧共用并集边界的同一套变换：单帧走路起伏允许底边略高，但不得大幅缩小或越界。
		if b.Dy() < size*3/4 {
			t.Fatalf("第 %d 帧人物高度异常缩小: %d/%d", i, b.Dy(), size)
		}
		if b.Max.Y > size {
			t.Fatalf("第 %d 帧底边越界: %d", i, b.Max.Y)
		}
		if b.Min.Y < minY {
			minY = b.Min.Y
		}
		if b.Max.Y > maxY {
			maxY = b.Max.Y
		}
		if b.Max.Y > maxBottom {
			maxBottom = b.Max.Y
		}
	}
	if maxBottom != size {
		t.Fatalf("动画并集边界应把最底帧贴齐画布底部 %d，实际 %d", size, maxBottom)
	}
	if maxY-minY < size*3/4 {
		t.Fatalf("行走动画应充分占据补偿后的垂直范围: %d..%d", minY, maxY)
	}
}
