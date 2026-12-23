package daemon

import (
	"net/url"
	"testing"
)

func TestShouldRedactInput(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		explicit bool
		role     string
		label    string
		id       string
		value    string
		want     bool
	}{
		{"explicit flag", "hello", true, "", "", "", "", true},
		{"email pattern", "user@example.com", false, "AXTextField", "Username", "", "", true},
		{"otp field label", "123456", false, "AXTextField", "Enter OTP", "", "", true},
		{"password role", "s3cr3t", false, "AXSecureTextField", "Field", "", "", true},
		{"password identifier", "s3cr3t", false, "AXTextField", "", "login_password", "", true},
		{"normal search text", "tokyo flights", false, "AXTextField", "Search destination", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldRedactInput(tc.text, tc.explicit, tc.role, tc.label, tc.id, tc.value)
			if got != tc.want {
				t.Fatalf("shouldRedactInput(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestNormalizeInputRedactsAndNormalizesIOSPixels(t *testing.T) {
	// Email text should be redacted in detail and geometry.
	norm, err := NormalizeInput(map[string]any{"type": "text", "text": "qa@example.com"}, 1179, 2556, "ios", "iPhone 15")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if norm.Geometry.Text != RedactedMask {
		t.Fatalf("expected redacted geometry text, got %q", norm.Geometry.Text)
	}
	if norm.Detail != `type "`+RedactedMask+`"` {
		t.Fatalf("expected redacted detail, got %q", norm.Detail)
	}
	if norm.Input.Text != "qa@example.com" {
		t.Fatalf("expected underlying input text to remain intact, got %q", norm.Input.Text)
	}

	// Physical iOS pixel coordinates should normalize to logical points (scale 3x).
	tapNorm, tapErr := NormalizeInput(map[string]any{"type": "tap", "x": float64(600), "y": float64(1500)}, 1179, 2556, "ios", "iPhone 15")
	if tapErr != nil {
		t.Fatalf("unexpected tap error: %v", tapErr)
	}
	if tapNorm.Input.X != 200 || tapNorm.Input.Y != 500 {
		t.Fatalf("expected logical (200, 500), got (%v, %v)", tapNorm.Input.X, tapNorm.Input.Y)
	}
}

func TestFindSystemAlertExpoDevMenuCloseFallback(t *testing.T) {
	elements := []AxElement{
		{Ref: "@e1", Role: "AXStaticText", Label: "This is the developer menu", Enabled: true, Frame: AxElementFrame{X: 10, Y: 100, W: 300, H: 40}},
		{Ref: "@e2", Role: "AXButton", Label: "Close", Enabled: true, Frame: AxElementFrame{X: 10, Y: 200, W: 100, H: 44}},
	}
	btn := FindSystemAlertButton(elements)
	if btn == nil || btn.Label != "Close" {
		t.Fatalf("expected Expo Dev Menu Close button, got %+v", btn)
	}
}

func TestAndroidSnapshotDefaultViewportFiltering(t *testing.T) {
	els := []AxElement{
		{Ref: "@e1", Role: "button", Label: "Visible", Frame: AxElementFrame{X: 10, Y: 100, W: 100, H: 50}},
		{Ref: "@e2", Role: "button", Label: "Offscreen", Frame: AxElementFrame{X: 10, Y: 2600, W: 100, H: 50}},
	}
	res := map[string]any{"elements": els}
	ApplySnapshotQuery(res, "android", SnapshotQuery{}, 1080, 2400)
	got := res["elements"].([]AxElement)
	if len(got) != 1 || got[0].Ref != "@e1" {
		t.Fatalf("expected 1 visible android element, got %+v", got)
	}
	if res["offscreenHidden"] != 1 {
		t.Fatalf("expected offscreenHidden=1, got %v", res["offscreenHidden"])
	}

	resAll := map[string]any{"elements": els}
	ApplySnapshotQuery(resAll, "android", ParseSnapshotQuery(url.Values{"all": {"true"}}), 1080, 2400)
	gotAll := resAll["elements"].([]AxElement)
	if len(gotAll) != 2 {
		t.Fatalf("expected 2 elements with all=true, got %d", len(gotAll))
	}
}
