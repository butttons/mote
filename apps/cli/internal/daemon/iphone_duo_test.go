package daemon

import (
	"encoding/json"
	"testing"
)

func TestIsFoldableIosDevice(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"iPhone Duo", true},
		{"iphone duo", true},
		{"Duo", true},
		{"iPhone 17 Pro", false},
		{"iPad Pro (13-inch)", false},
	}
	for _, tc := range cases {
		if got := IsFoldableIosDevice(tc.name); got != tc.want {
			t.Errorf("IsFoldableIosDevice(%q) = %v; want %v", tc.name, got, tc.want)
		}
	}
}

func TestResolutionForIosDuo(t *testing.T) {
	if got := ResolutionForIos("iPhone Duo"); got != "1398×2034" {
		t.Fatalf("ResolutionForIos(iPhone Duo) = %q; want 1398×2034", got)
	}
}

func TestParseDuoPostureAngleAndPostureForAngle(t *testing.T) {
	valid := []struct {
		raw  string
		want float64
	}{
		{"closed", 0},
		{"folded", 0},
		{"half-open", 120},
		{"partially-open", 120},
		{"open", 180},
		{"open-flat", 180},
		{"0", 0},
		{"111.5", 111.5},
		{"180", 180},
	}
	for _, tc := range valid {
		got, ok := ParseDuoPostureAngle(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ParseDuoPostureAngle(%q) = (%v, %v); want (%v, true)", tc.raw, got, ok, tc.want)
		}
	}
	for _, bad := range []string{"", "-1", "181", "NaN", "sideways"} {
		if _, ok := ParseDuoPostureAngle(bad); ok {
			t.Errorf("ParseDuoPostureAngle(%q) unexpectedly succeeded", bad)
		}
	}

	if got := DuoPostureForAngle(0); got != "closed" {
		t.Fatalf("DuoPostureForAngle(0) = %q; want closed", got)
	}
	if got := DuoPostureForAngle(110); got != "closed" {
		t.Fatalf("DuoPostureForAngle(110) = %q; want closed", got)
	}
	if got := DuoPostureForAngle(120); got != "partially-open" {
		t.Fatalf("DuoPostureForAngle(120) = %q; want partially-open", got)
	}
	if got := DuoPostureForAngle(180); got != "open" {
		t.Fatalf("DuoPostureForAngle(180) = %q; want open", got)
	}
}

func TestParseActiveIosDisplay(t *testing.T) {
	fixture := `{
		"ok": true,
		"displayInfo": {
			"displays": [
				{
					"displayId": 1,
					"name": "LCD",
					"deviceName": "primary",
					"external": false,
					"active": false,
					"backlightState": "off",
					"nativeSize": [1398, 2034],
					"pointScale": 3
				},
				{
					"displayId": 2,
					"name": "TVOut",
					"deviceName": "external-0",
					"external": true,
					"active": false,
					"backlightState": "off",
					"nativeSize": [0, 0],
					"pointScale": 1
				},
				{
					"displayId": 3,
					"name": "LCD-1",
					"deviceName": "primary-1",
					"external": false,
					"active": true,
					"backlightState": "activeOn",
					"nativeSize": [2007, 2853],
					"pointScale": 3
				}
			]
		}
	}`
	var payload map[string]any
	if err := json.Unmarshal([]byte(fixture), &payload); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	info, ok := parseActiveIosDisplay(payload)
	if !ok {
		t.Fatalf("parseActiveIosDisplay returned ok=false")
	}
	if info.DisplayID != 3 || info.Name != "inner" || info.Width != 2853 || info.Height != 2007 || info.BacklightState != "activeOn" {
		t.Fatalf("unexpected active display: %+v", info)
	}
}
