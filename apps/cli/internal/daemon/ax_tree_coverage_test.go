package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

func normalizeTestElements(t *testing.T, items ...map[string]any) []AxElement {
	t.Helper()
	raw := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		encoded, err := json.Marshal(item)
		if err != nil {
			t.Fatalf("marshal element: %v", err)
		}
		raw = append(raw, encoded)
	}
	return normalizeElements(raw)
}

func TestNormalizeElementsReactNativeTabBarAndTraits(t *testing.T) {
	elements := normalizeTestElements(t,
		map[string]any{
			"ref": "e1", "role": "AXApplication",
			"frame": map[string]any{"x": 0, "y": 0, "w": 402, "h": 874},
		},
		map[string]any{
			"ref": "e2", "role": "AXGroup", "label": "Tab Bar",
			"frame": map[string]any{"x": 0, "y": 790, "w": 402, "h": 84},
		},
		map[string]any{
			"ref": "e3", "role": "AXGenericElement", "label": "Radar",
			"identifier": "tab.radar", "traits": float64(axTraitButton | axTraitSelected),
			"frame": map[string]any{"x": 0, "y": 790, "w": 100, "h": 84},
		},
		map[string]any{
			"ref": "e4", "role": "AXStaticText", "label": "Wishlist",
			"identifier": "tab.wishlist", "traits": float64(axTraitLink | axTraitSelectedAlt),
			"frame": map[string]any{"x": 100, "y": 790, "w": 100, "h": 84},
		},
		map[string]any{
			"ref": "e5", "role": "AXGenericElement", "label": "Vault",
			"identifier": "tab.vault", "traits": "1",
			"frame": map[string]any{"x": 200, "y": 790, "w": 100, "h": 84},
		},
	)
	if len(elements) != 5 {
		t.Fatalf("expected all tab bar elements preserved, got %d: %#v", len(elements), elements)
	}
	if elements[1].Role != "AXGroup" || elements[1].Label != "Tab Bar" {
		t.Fatalf("tab bar container = %#v", elements[1])
	}
	if elements[2].Role != "AXButton" || !elements[2].Selected || elements[2].Identifier != "tab.radar" {
		t.Fatalf("Radar tab = %#v", elements[2])
	}
	if elements[3].Role != "AXLink" || !elements[3].Selected || elements[3].Label != "Wishlist" {
		t.Fatalf("Wishlist tab = %#v", elements[3])
	}
	if elements[4].Role != "AXButton" || elements[4].Label != "Vault" {
		t.Fatalf("Vault tab = %#v", elements[4])
	}
}

func TestNormalizeElementsPreservesUnlabeledActionableControls(t *testing.T) {
	elements := normalizeTestElements(t,
		map[string]any{
			"ref": "@e1", "role": "AXButton", "label": "", "value": "",
			"identifier": "new-reminder",
			"frame":      map[string]any{"x": 350, "y": 800, "w": 44, "h": 44},
			"enabled":    true,
		},
		map[string]any{
			"ref": "@e2", "role": "AXButton", "label": "", "value": "",
			"hint":    "Add reminder",
			"frame":   map[string]any{"x": 20, "y": 100, "w": 30, "h": 30},
			"enabled": true,
		},
		map[string]any{
			"ref": "@e3", "role": "AXGenericElement", "label": "", "value": "",
			"traits": float64(axTraitButton), "identifier": "row.checkbox",
			"frame":   map[string]any{"x": 16, "y": 150, "w": 24, "h": 24},
			"enabled": true,
		},
	)
	if len(elements) != 3 {
		t.Fatalf("unlabeled actionable controls were dropped: %#v", elements)
	}
	if elements[0].Role != "AXButton" || elements[0].Label != "new-reminder" || elements[0].Identifier != "new-reminder" {
		t.Fatalf("unlabeled button fallback = %#v", elements[0])
	}
	if elements[1].Role != "AXButton" || elements[1].Label != "Add reminder" || elements[1].Hint != "Add reminder" {
		t.Fatalf("hint fallback button = %#v", elements[1])
	}
	if elements[2].Role != "AXButton" || elements[2].Label != "row.checkbox" || elements[2].Identifier != "row.checkbox" {
		t.Fatalf("trait-promoted control = %#v", elements[2])
	}
}

func TestNormalizeElementsPreservesAXWebAreaDescendants(t *testing.T) {
	elements := normalizeTestElements(t,
		map[string]any{
			"ref": "@e1", "role": "AXWebArea", "label": "Hacker News",
			"frame": map[string]any{"x": 0, "y": 100, "w": 402, "h": 774},
		},
		map[string]any{
			"ref": "@e2", "role": "AXStaticText", "label": "Hacker News",
			"traits": float64(axTraitStaticText), "frame": map[string]any{"x": 16, "y": 120, "w": 120, "h": 24},
		},
		map[string]any{
			"ref": "@e3", "role": "AXLink", "label": "story link",
			"frame": map[string]any{"x": 16, "y": 160, "w": 300, "h": 24},
		},
		map[string]any{
			"ref": "@e4", "role": "AXButton", "label": "", "value": "",
			"identifier": "web.more", "frame": map[string]any{"x": 200, "y": 200, "w": 40, "h": 40},
		},
	)
	if len(elements) != 4 {
		t.Fatalf("AXWebArea descendants were pruned: %#v", elements)
	}
	if elements[0].Role != "AXWebArea" {
		t.Fatalf("web area root = %#v", elements[0])
	}
	if elements[1].Role != "AXStaticText" || elements[2].Role != "AXLink" {
		t.Fatalf("web area descendants = %#v", elements[1:])
	}
	if elements[3].Role != "AXButton" || elements[3].Label != "web.more" {
		t.Fatalf("unlabeled web button = %#v", elements[3])
	}
}

func TestIosAxNativeHelpersStayInSync(t *testing.T) {
	axTree, err := nativeSources.ReadFile("native/ios-ax-tree.m")
	if err != nil {
		t.Fatalf("read ios-ax-tree.m: %v", err)
	}
	driver, err := nativeSources.ReadFile("native/ios-driver.m")
	if err != nil {
		t.Fatalf("read ios-driver.m: %v", err)
	}
	sharedRequirements := []string{
		"kAXPAttrTraits = 77",
		"kAXPAttrHelp = 23",
		"kAXPAttrIsSelected = 30",
		"kAXTraitButton = 1ULL << 0",
		"kAXTraitLink = 1ULL << 1",
		"kAXTraitSelected = 1ULL << 3",
		"kAXTraitSelectedCompat = 1ULL << 10",
		"kAXTraitTabBar = 1ULL << 15",
		"axRoleForNode",
		"labelIndicatesContainer",
		`@"tab bar"`,
		`@"toolbar"`,
		"kAXRoleWebArea",
		"kAXPAttrChildrenInNavigationOrder",
	}
	for _, source := range []struct {
		name string
		body []byte
	}{
		{"ios-ax-tree.m", axTree},
		{"ios-driver.m", driver},
	} {
		text := string(source.body)
		for _, want := range sharedRequirements {
			if !strings.Contains(text, want) {
				t.Fatalf("%s missing %q", source.name, want)
			}
		}
	}
	if !strings.Contains(string(axTree), "kMaxDepth = 64") || !strings.Contains(string(axTree), "kMaxNodes = 2500") {
		t.Fatal("ios-ax-tree.m depth/node limits were not raised for WebArea/RN trees")
	}
	if !strings.Contains(string(driver), "kAxMaxDepth = 64") || !strings.Contains(string(driver), "kAxMaxNodes = 2500") {
		t.Fatal("ios-driver.m depth/node limits were not raised for WebArea/RN trees")
	}
}
