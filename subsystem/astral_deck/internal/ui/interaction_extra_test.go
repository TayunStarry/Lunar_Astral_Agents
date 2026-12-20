package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

func TestOverlayScrollbarDrag(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 80, 16, NewTheme(false, false))
	app.showHelp()
	_ = renderText(app, sim, 80, 16)
	hit, ok := findHit(app.hits, "scroll.drag", "overlay")
	if !ok {
		t.Fatalf("expected overlay scrollbar hit for long help content")
	}
	if hit.H <= 1 {
		t.Fatalf("scrollbar track too short: %+v", hit)
	}
	// Press near the top, then drag to the bottom.
	app.handleMouse(tcell.NewEventMouse(hit.X, hit.Y+1, tcell.Button1, tcell.ModNone))
	topScroll := app.overlay.Scroll
	app.handleMouse(tcell.NewEventMouse(hit.X, hit.Y+hit.H-1, tcell.Button1, tcell.ModNone))
	if app.overlay.Scroll <= topScroll {
		t.Fatalf("drag down should scroll overlay: top=%d now=%d", topScroll, app.overlay.Scroll)
	}
	if app.overlay.Scroll > app.scrollTracks["overlay"].max {
		t.Fatalf("scroll exceeded max: %d > %d", app.overlay.Scroll, app.scrollTracks["overlay"].max)
	}
	// Drag back to top.
	app.handleMouse(tcell.NewEventMouse(hit.X, hit.Y, tcell.Button1, tcell.ModNone))
	if app.overlay.Scroll != 0 {
		t.Fatalf("drag to top should reset scroll, got %d", app.overlay.Scroll)
	}
	app.handleMouse(tcell.NewEventMouse(hit.X, hit.Y, tcell.ButtonNone, tcell.ModNone))
	if app.dragScroll != "" {
		t.Fatalf("release should clear scrollbar drag")
	}
}

func TestMouseDragSelectionCopiesText(t *testing.T) {
	app, sim, _, _ := newTestApp(t, 96, 30, NewTheme(false, false))
	app.screen = sim
	app.page = PageLogs
	_ = renderText(app, sim, 96, 30)
	app.openFullLog()
	if app.overlay.Kind != OverlayFullLog {
		t.Fatalf("expected full log overlay")
	}
	_ = renderText(app, sim, 96, 30)

	var copied string
	app.clipFn = func(s string) error {
		copied = s
		return nil
	}
	// Find a row with visible content and no clickable hit (like a log text row).
	selY, selX := -1, 3
	for y := 3; y < 28 && selY < 0; y++ {
		if _, hit := app.hitAt(selX, y); hit {
			continue
		}
		for x := selX; x < selX+4; x++ {
			r, _, _, _ := sim.GetContent(x, y)
			if r != 0 && r != ' ' {
				selY = y
				break
			}
		}
	}
	if selY < 0 {
		t.Fatalf("could not find free content row for drag selection")
	}
	app.handleMouse(tcell.NewEventMouse(selX, selY, tcell.Button1, tcell.ModNone))
	if !app.selecting {
		t.Fatalf("drag on free content should start a selection")
	}
	app.handleMouse(tcell.NewEventMouse(selX+26, selY, tcell.Button1, tcell.ModNone))
	_ = renderText(app, sim, 96, 30)
	app.handleMouse(tcell.NewEventMouse(selX+26, selY, tcell.ButtonNone, tcell.ModNone))
	if app.selecting {
		t.Fatalf("release should finish selection")
	}
	if strings.TrimSpace(copied) == "" {
		t.Fatalf("selection copy should produce text")
	}
}

func TestReducedMotionIntervalAndHelp(t *testing.T) {
	th := NewTheme(false, false)
	app, _, _, _ := newTestApp(t, 100, 30, th)
	app.th.ReducedMotion = false
	if app.th.ReducedMotion || app.refreshInterval() != 400*time.Millisecond {
		t.Fatalf("default refresh interval = %v", app.refreshInterval())
	}
	app.th.ReducedMotion = true
	if app.refreshInterval() != time.Second {
		t.Fatalf("reduced-motion refresh interval = %v", app.refreshInterval())
	}
	found := false
	for _, ln := range app.helpLines() {
		if strings.Contains(ln.Text, "--reduced-motion") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("help should document --reduced-motion")
	}
}
