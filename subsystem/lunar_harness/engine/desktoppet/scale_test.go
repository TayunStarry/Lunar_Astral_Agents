package desktoppet

import (
	"image"
	"testing"
)

func TestScaleStraightRGBAPreservesEdgeColor(t *testing.T) {
	// 左半不透明白色、右半透明；缩小后边界必然出现半透明像素。
	// 直通 alpha 缩放必须让半透明边保持接近白色，不能把 RGB 再乘一次 alpha 而发黑。
	src := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 32; x++ {
			i := src.PixOffset(x, y)
			src.Pix[i], src.Pix[i+1], src.Pix[i+2], src.Pix[i+3] = 255, 255, 255, 255
		}
	}
	dst := scaleStraightRGBA(src, 16)
	sawSemi := false
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			i := dst.PixOffset(x, y)
			a := dst.Pix[i+3]
			if a > 0 && a < 255 {
				sawSemi = true
				if dst.Pix[i] < 240 || dst.Pix[i+1] < 240 || dst.Pix[i+2] < 240 {
					t.Fatalf("半透明边 RGB 偏暗: pixel(%d,%d)=%v a=%d", x, y, dst.Pix[i:i+3], a)
				}
			}
		}
	}
	if !sawSemi {
		t.Fatal("测试用例没有产生半透明边界像素")
	}
}
