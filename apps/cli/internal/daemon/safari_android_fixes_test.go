package daemon

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestNormalizeElementsPreservesWebAreaText(t *testing.T) {
	raw := []json.RawMessage{
		json.RawMessage(`{"ref":"@e1","role":"AXWebArea","label":"","value":"Example Domain","frame":{"x":0,"y":0,"w":390,"h":844},"enabled":true}`),
		json.RawMessage(`{"ref":"@e2","role":"AXHeading","label":"","value":"Example Domain","frame":{"x":16,"y":80,"w":300,"h":40},"enabled":true}`),
		json.RawMessage(`{"ref":"@e3","role":"AXStaticText","title":"This domain is for use in illustrative examples.","value":"","frame":{"x":16,"y":130,"w":350,"h":60},"enabled":true}`),
		json.RawMessage(`{"ref":"@e4","role":"AXLink","label":"","value":"More information...","frame":{"x":16,"y":200,"w":180,"h":24},"enabled":true}`),
	}

	got := normalizeElements(raw)
	if len(got) != 4 {
		t.Fatalf("expected 4 elements, got %d", len(got))
	}
	if got[0].Label != "Example Domain" {
		t.Errorf("AXWebArea label = %q, want %q", got[0].Label, "Example Domain")
	}
	if got[1].Label != "Example Domain" {
		t.Errorf("AXHeading label = %q, want %q", got[1].Label, "Example Domain")
	}
	if got[2].Label != "This domain is for use in illustrative examples." {
		t.Errorf("AXStaticText label = %q, want title fallback", got[2].Label)
	}
	if got[3].Label != "More information..." {
		t.Errorf("AXLink label = %q, want %q", got[3].Label, "More information...")
	}
	found := FindElements(got, `text="Example Domain"`)
	if len(found) == 0 {
		t.Fatalf("expected FindElements to match Example Domain")
	}
}

func TestAndroidEmulatorArgsQuickBootAndColdBoot(t *testing.T) {
	t.Setenv("MOTE_ANDROID_COLD_BOOT", "")
	args := androidEmulatorArgs("Pixel_8_API_36", 5554)
	if !slices.Contains(args, "-read-only") {
		t.Errorf("expected -read-only in %v", args)
	}
	if !slices.Contains(args, "-no-snapshot-save") {
		t.Errorf("expected -no-snapshot-save in %v", args)
	}
	if slices.Contains(args, "-no-snapshot-load") {
		t.Errorf("did not expect -no-snapshot-load by default in %v", args)
	}

	t.Setenv("MOTE_ANDROID_COLD_BOOT", "1")
	coldArgs := androidEmulatorArgs("Pixel_8_API_36", 5556)
	if !slices.Contains(coldArgs, "-no-snapshot-load") {
		t.Errorf("expected -no-snapshot-load when MOTE_ANDROID_COLD_BOOT=1 in %v", coldArgs)
	}
	if !slices.Contains(coldArgs, "-no-snapshot-save") {
		t.Errorf("expected -no-snapshot-save when MOTE_ANDROID_COLD_BOOT=1 in %v", coldArgs)
	}
}

func TestFindSystemAlertButtonAndroidChromeFRE(t *testing.T) {
	chromeElements := []AxElement{
		{
			Ref:        "@e1",
			Role:       "TextView",
			Label:      "Welcome to Chrome",
			Identifier: "com.android.chrome:id/title",
			Frame:      AxElementFrame{X: 100, Y: 200, W: 800, H: 80},
			Enabled:    true,
		},
		{
			Ref:        "@e2",
			Role:       "Button",
			Label:      "Use without an account",
			Identifier: "com.android.chrome:id/signin_fre_dismiss_button",
			Frame:      AxElementFrame{X: 100, Y: 1800, W: 800, H: 120},
			Enabled:    true,
		},
	}
	btn := FindSystemAlertButton(chromeElements)
	if btn == nil || btn.Label != "Use without an account" {
		t.Fatalf("expected Chrome FRE button 'Use without an account', got %+v", btn)
	}

	nonChromeElements := []AxElement{
		{
			Ref:        "@e1",
			Role:       "TextView",
			Label:      "Upgrade to Pro",
			Identifier: "com.example.app:id/title",
			Frame:      AxElementFrame{X: 100, Y: 200, W: 800, H: 80},
			Enabled:    true,
		},
		{
			Ref:        "@e2",
			Role:       "Button",
			Label:      "No thanks",
			Identifier: "com.example.app:id/dismiss",
			Frame:      AxElementFrame{X: 100, Y: 1800, W: 800, H: 120},
			Enabled:    true,
		},
	}
	if got := FindSystemAlertButton(nonChromeElements); got != nil {
		t.Fatalf("expected nil for non-Chrome 'No thanks' button, got %+v", got)
	}
}

func TestOpenAppAndroidURLWritesChromeFREFlagBeforeAmStart(t *testing.T) {
	var calls []string
	runner := &scriptRunner{fn: func(command string, args []string, options CommandOptions) (CommandOutput, error) {
		calls = append(calls, command+" "+strings.Join(args, " "))
		return CommandOutput{ExitCode: 0}, nil
	}}
	drv := NewDeviceDriver(&Config{}, runner)

	err := drv.OpenApp(OpenAppParams{
		Platform: "android",
		DeviceID: "emulator-5554",
		Serial:   "emulator-5554",
		App:      "https://example.com",
	})
	if err != nil {
		t.Fatalf("OpenApp returned unexpected error: %v", err)
	}

	freIdx := -1
	startIdx := -1
	for i, c := range calls {
		if strings.Contains(c, "/data/local/tmp/chrome-command-line") && strings.Contains(c, "--disable-fre") {
			freIdx = i
		}
		if strings.Contains(c, "am start -a android.intent.action.VIEW -d") && strings.Contains(c, "https://example.com") {
			startIdx = i
		}
	}
	if freIdx == -1 {
		t.Fatalf("expected chrome-command-line write call, got calls: %v", calls)
	}
	if startIdx == -1 {
		t.Fatalf("expected am start VIEW call, got calls: %v", calls)
	}
	if freIdx >= startIdx {
		t.Fatalf("expected chrome-command-line write (%d) before am start (%d), calls: %v", freIdx, startIdx, calls)
	}
}
