package daemon

import (
	"math"
	"testing"
)

func almostEq(a, b float64) bool {
	return math.Abs(a-b) < 1e-6
}

func TestIosPortraitCoords(t *testing.T) {
	cases := []struct {
		name   string
		orient string
		x, y   float64
		wx, wy float64
	}{
		{"portrait", "portrait", 0.2, 0.8, 0.2, 0.8},
		{"unknown", "", 0.2, 0.8, 0.2, 0.8},
		{"upsideDown", "portraitUpsideDown", 0.2, 0.8, 0.8, 0.2},
		{"landscapeLeft", "landscapeLeft", 0.8924, 0.0796, 0.9204, 0.8924},
		{"landscapeRight", "landscapeRight", 0.8924, 0.0796, 0.0796, 0.1076},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gx, gy := iosPortraitCoords(tc.orient, tc.x, tc.y)
			if !almostEq(gx, tc.wx) || !almostEq(gy, tc.wy) {
				t.Fatalf("iosPortraitCoords(%q, %v, %v) = (%v, %v), want (%v, %v)", tc.orient, tc.x, tc.y, gx, gy, tc.wx, tc.wy)
			}
		})
	}
}

func TestIosPortraitDelta(t *testing.T) {
	cases := []struct {
		orient   string
		dx, dy   float64
		wdx, wdy float64
	}{
		{"portrait", 0.1, -0.2, 0.1, -0.2},
		{"portraitUpsideDown", 0.1, -0.2, -0.1, 0.2},
		{"landscapeLeft", 0.1, -0.2, 0.2, 0.1},
		{"landscapeRight", 0.1, -0.2, -0.2, -0.1},
	}
	for _, tc := range cases {
		gdx, gdy := iosPortraitDelta(tc.orient, tc.dx, tc.dy)
		if !almostEq(gdx, tc.wdx) || !almostEq(gdy, tc.wdy) {
			t.Fatalf("iosPortraitDelta(%q, %v, %v) = (%v, %v), want (%v, %v)", tc.orient, tc.dx, tc.dy, gdx, gdy, tc.wdx, tc.wdy)
		}
	}
}

type orientRecordingIosHid struct {
	touches []struct {
		phase string
		x, y  float64
	}
	multiTouches []struct {
		phase          string
		x1, y1, x2, y2 float64
	}
	scrolls []struct {
		dx, dy, x, y float64
	}
}

func (r *orientRecordingIosHid) IsAlive() bool { return true }
func (r *orientRecordingIosHid) SendTouch(phase string, x, y float64) bool {
	r.touches = append(r.touches, struct {
		phase string
		x, y  float64
	}{phase, x, y})
	return true
}
func (r *orientRecordingIosHid) SendTouchEdge(phase string, x, y float64, _ int) bool {
	return r.SendTouch(phase, x, y)
}
func (r *orientRecordingIosHid) SendMultiTouch(phase string, x1, y1, x2, y2 float64) bool {
	r.multiTouches = append(r.multiTouches, struct {
		phase          string
		x1, y1, x2, y2 float64
	}{phase, x1, y1, x2, y2})
	return true
}
func (r *orientRecordingIosHid) SendScroll(dx, dy, x, y float64) bool {
	r.scrolls = append(r.scrolls, struct {
		dx, dy, x, y float64
	}{dx, dy, x, y})
	return true
}
func (r *orientRecordingIosHid) SendButton(string) bool   { return true }
func (r *orientRecordingIosHid) SendKey(int, string) bool { return true }
func (r *orientRecordingIosHid) Close()                   {}

func TestNativeInputHubOrientationMappingAndGestureStability(t *testing.T) {
	ch := &orientRecordingIosHid{}
	orient := "landscapeLeft"
	scale := 0.0
	hub := NewNativeInputHub(NativeInputHubOptions{
		CreateIosChannel: func(string) IosHidExecutor { return ch },
		IosOrientation:   func(InputSessionTarget) string { return orient },
		GestureTimeScale: &scale,
	})
	target := InputSessionTarget{SessionID: "s1", Platform: "ios", UDID: "u1", Width: 874, Height: 402}

	if !hub.TapNormalized(target, 0.8924, 0.0796) {
		t.Fatal("TapNormalized failed")
	}
	if len(ch.touches) != 2 || !almostEq(ch.touches[0].x, 0.9204) || !almostEq(ch.touches[0].y, 0.8924) {
		t.Fatalf("unexpected tap touches: %+v", ch.touches)
	}

	// Start drag in landscapeLeft, flip to landscapeRight mid-drag, verify move & up keep landscapeLeft.
	ch.touches = nil
	hub.handlePointer(target, "down", 0.2, 0.3, 0)
	orient = "landscapeRight"
	hub.handlePointer(target, "move", 0.5, 0.3, 0)
	hub.handlePointer(target, "up", 0.8, 0.3, 0)
	if len(ch.touches) != 3 {
		t.Fatalf("expected 3 pointer touches, got %d", len(ch.touches))
	}
	for i, wantX := range []float64{0.7, 0.7, 0.7} {
		wantY := []float64{0.2, 0.5, 0.8}[i]
		if !almostEq(ch.touches[i].x, wantX) || !almostEq(ch.touches[i].y, wantY) {
			t.Fatalf("touch[%d] = (%v,%v), want (%v,%v)", i, ch.touches[i].x, ch.touches[i].y, wantX, wantY)
		}
	}

	// Multi-touch & scroll now use landscapeRight.
	hub.handleMultiTouch(target, "down", 0.2, 0.1, 0.8, 0.9)
	if len(ch.multiTouches) != 1 || !almostEq(ch.multiTouches[0].x1, 0.1) || !almostEq(ch.multiTouches[0].y1, 0.8) {
		t.Fatalf("unexpected multitouch: %+v", ch.multiTouches)
	}
	hub.handleScroll(target, 0.0, 0.2, 0.5, 0.5)
	if len(ch.scrolls) != 1 || !almostEq(ch.scrolls[0].dx, 0.2) || !almostEq(ch.scrolls[0].dy, 0.0) {
		t.Fatalf("unexpected scroll: %+v", ch.scrolls)
	}
}
