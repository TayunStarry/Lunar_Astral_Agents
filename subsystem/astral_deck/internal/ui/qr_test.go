package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/mattn/go-runewidth"
)

func TestQRBlockIsBlackOnWhiteWithQuietZone(t *testing.T) {
	url := "https://192.168.1.20:36794"
	lines := qrBlockLines(url, 40, 30)
	if len(lines) == 0 {
		t.Fatal("expected QR lines to fit")
	}
	if len(lines) != 15 {
		t.Fatalf("expected 25x25 QR compressed to 13 lines + 2 margin lines, got %d", len(lines))
	}
	if strings.TrimSpace(lines[0]) != "" || strings.TrimSpace(lines[len(lines)-1]) != "" {
		t.Fatalf("expected blank quiet-zone rows at top and bottom: %q", lines)
	}
	if !strings.HasPrefix(lines[1], "  █▀▀▀▀▀█") {
		t.Fatalf("top-left finder pattern should be foreground (dark) blocks after 2-module quiet zone, got %q", lines[1])
	}
	if strings.ContainsRune(lines[1], '\u2591') {
		t.Fatal("unexpected shade glyph")
	}
	// 小终端放不下时返回 nil，由调用方降级为地址文本，而不是裁切二维码。
	if got := qrBlockLines(url, 20, 30); got != nil {
		t.Fatalf("too narrow box should reject QR, got %q", got)
	}
	if got := qrBlockLines(url, 40, 10); got != nil {
		t.Fatalf("too short box should reject QR, got %q", got)
	}
}

func countQRPixels(sim tcell.SimulationScreen, w, h int) (whiteBG, blackFG int) {
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, _, st, _ := sim.GetContent(x, y)
			fg, bg, _ := st.Decompose()
			if bg != tcell.ColorWhite {
				continue
			}
			whiteBG++
			if r != ' ' && fg == tcell.ColorBlack {
				blackFG++
			}
		}
	}
	return whiteBG, blackFG
}

func TestNetworkPagePaintsQRWithWhiteBackground(t *testing.T) {
	for _, size := range [][2]int{{66, 20}, {80, 24}, {100, 30}, {160, 44}} {
		app, sim, _, _ := newTestApp(t, size[0], size[1], NewTheme(false, false))
		pressRune(app, '6')
		text := renderText(app, sim, size[0], size[1])
		if strings.Contains(text, "当前区域") || strings.Contains(text, "终端过小") {
			t.Fatalf("%dx%d should render QR code, got fallback:\n%s", size[0], size[1], text)
		}
		whiteBG, blackFG := countQRPixels(sim, size[0], size[1])
		if whiteBG < 200 || blackFG < 50 {
			t.Fatalf("%dx%d expected QR cells painted white background with black foreground blocks, white=%d black=%d", size[0], size[1], whiteBG, blackFG)
		}
	}
	// 东亚歧义宽度模式下，半块字符仍按 1 个终端列绘制，不得因此误判二维码超宽。
	previousEA := runewidth.EastAsianWidth
	runewidth.EastAsianWidth = true
	t.Cleanup(func() { runewidth.EastAsianWidth = previousEA })
	app, sim, _, _ := newTestApp(t, 180, 30, NewTheme(false, false))
	pressRune(app, '6')
	text := renderText(app, sim, 180, 30)
	if strings.Contains(text, "当前区域") {
		t.Fatalf("EastAsianWidth=true should still render QR at 42-column panel:\n%s", text)
	}
	whiteBG, blackFG := countQRPixels(sim, 180, 30)
	if whiteBG < 200 || blackFG < 50 {
		t.Fatalf("EastAsianWidth=true expected QR cells painted, white=%d black=%d", whiteBG, blackFG)
	}
	runewidth.EastAsianWidth = previousEA
	// 低于最低建议尺寸时明确给出当前区域与所需尺寸，而不是模糊提示。
	app, sim, _, _ = newTestApp(t, 60, 16, NewTheme(false, false))
	pressRune(app, '6')
	text = renderText(app, sim, 60, 16)
	if !strings.Contains(text, "二维码需至少 66×20") || !strings.Contains(text, "60×16") {
		t.Fatalf("60x16 should explain why QR is hidden:\n%s", text)
	}
}
