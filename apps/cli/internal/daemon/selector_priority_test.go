package daemon

import (
	"testing"
	"time"
)

func TestResolveSelectorFillPrefersEditableRoles(t *testing.T) {
	hub := NewAxTreeHub(AxTreeHubOptions{})
	elements := []AxElement{
		{
			Ref:     "@e1",
			Role:    "AXStaticText",
			Label:   "Email",
			Enabled: true,
			Frame:   AxElementFrame{X: 20, Y: 100, W: 100, H: 24},
		},
		{
			Ref:     "@e2",
			Role:    "AXTextField",
			Label:   "Email address",
			Enabled: true,
			Frame:   AxElementFrame{X: 20, Y: 130, W: 350, H: 44},
		},
	}
	hub.mu.Lock()
	hub.snapshots["sess-fill"] = &cachedSnapshot{
		elements:    elements,
		spaceWidth:  390,
		spaceHeight: 844,
		capturedAt:  time.Now(),
		fresh:       true,
	}
	hub.mu.Unlock()

	resolved := hub.ResolveSelector("sess-fill", "label=Email", MatchSelectorOptions{ActionHint: "fill"})
	if resolved == nil {
		t.Fatal("expected resolved element for fill")
	}
	if resolved.Element == nil || resolved.Element.Role != "AXTextField" {
		t.Fatalf("expected AXTextField for fill, got %+v", resolved.Element)
	}
}

func TestResolveSelectorTapPrefersExactAndInteractive(t *testing.T) {
	hub := NewAxTreeHub(AxTreeHubOptions{})
	elements := []AxElement{
		{
			Ref:     "@e1",
			Role:    "AXStaticText",
			Label:   "Enter your email address to continue",
			Enabled: true,
			Frame:   AxElementFrame{X: 20, Y: 100, W: 350, H: 24},
		},
		{
			Ref:     "@e2",
			Role:    "AXStaticText",
			Label:   "Continue",
			Enabled: true,
			Frame:   AxElementFrame{X: 20, Y: 140, W: 120, H: 24},
		},
		{
			Ref:     "@e3",
			Role:    "AXButton",
			Label:   "Continue with Apple",
			Enabled: true,
			Frame:   AxElementFrame{X: 20, Y: 200, W: 350, H: 44},
		},
		{
			Ref:     "@e4",
			Role:    "AXButton",
			Label:   "Continue",
			Enabled: true,
			Frame:   AxElementFrame{X: 20, Y: 260, W: 350, H: 44},
		},
	}
	hub.mu.Lock()
	hub.snapshots["sess-tap"] = &cachedSnapshot{
		elements:    elements,
		spaceWidth:  390,
		spaceHeight: 844,
		capturedAt:  time.Now(),
		fresh:       true,
	}
	hub.mu.Unlock()

	for _, action := range []string{"tap", "click", "longpress"} {
		resolved := hub.ResolveSelector("sess-tap", "label=Continue", MatchSelectorOptions{ActionHint: action})
		if resolved == nil {
			t.Fatalf("expected resolved element for %s", action)
		}
		if resolved.Element == nil || resolved.Element.Role != "AXButton" || resolved.Element.Label != "Continue" {
			t.Fatalf("expected exact AXButton 'Continue' for %s, got %+v", action, resolved.Element)
		}
	}
}
