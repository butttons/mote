package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// ocrBox is one Vision text observation, normalized to the image with a
// top-left origin.
type ocrBox struct {
	Text       string  `json:"text"`
	X          float64 `json:"x"`
	Y          float64 `json:"y"`
	W          float64 `json:"w"`
	H          float64 `json:"h"`
	Confidence float64 `json:"confidence"`
}

// ocrAlertButtonRegex matches labels of SpringBoard/system alert buttons that
// the accessibility tree of the frontmost app cannot see.
var ocrAlertButtonRegex = regexp.MustCompile(`(?i)^(allow|allow once|allow while using app|allow while using the app|don[’']?t allow|ask app not to track|allow tracking|open|cancel|ok|not now|continue)$`)

// ocrAllowToRegex matches iOS permission prompts such as
// "Allow “App” to use your location?" or "Allow “App” to access photos".
var ocrAllowToRegex = regexp.MustCompile(`^allow\b.+\bto\b`)

// ocrCaptureFn is overridden in tests. It returns OCR boxes for the simulator's
// current screen.
var ocrCaptureFn = captureIosOcrBoxes

func captureIosOcrBoxes(udid string) ([]ocrBox, error) {
	helper := EnsureIosOcrHelper()
	if helper == "" {
		return nil, fmt.Errorf("ios-ocr helper unavailable")
	}
	dir, err := os.MkdirTemp("", "mote-ocr-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	shot := filepath.Join(dir, "screen.png")
	runner := NewExecCommandRunner()
	if _, err := runner.Run("xcrun", []string{"simctl", "io", udid, "screenshot", shot}, CommandOptions{TimeoutMs: 8000}); err != nil {
		return nil, err
	}
	out, err := runner.Run(helper, []string{shot}, CommandOptions{TimeoutMs: 15000})
	if err != nil {
		return nil, err
	}
	return parseOcrBoxes(out.Stdout)
}

func parseOcrBoxes(data []byte) ([]ocrBox, error) {
	var boxes []ocrBox
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &boxes); err != nil {
		return nil, err
	}
	return boxes, nil
}

// ocrBoxesToElements converts OCR boxes into AX-style elements in the logical
// point space (spaceW x spaceH). Known alert button labels become enabled
// AXButtons; everything else is AXStaticText so alert titles are readable.
func ocrBoxesToElements(boxes []ocrBox, spaceW, spaceH int, firstRef int) []AxElement {
	elements := []AxElement{}
	for _, b := range boxes {
		text := strings.TrimSpace(b.Text)
		if text == "" || b.Confidence < 0.3 {
			continue
		}
		role := "AXStaticText"
		if ocrAlertButtonRegex.MatchString(text) {
			role = "AXButton"
		}
		elements = append(elements, AxElement{
			Ref:     fmt.Sprintf("@e%d", firstRef+len(elements)),
			Role:    role,
			Label:   text,
			Subrole: "ocr",
			Enabled: true,
			Frame: AxElementFrame{
				X: b.X * float64(spaceW), Y: b.Y * float64(spaceH),
				W: b.W * float64(spaceW), H: b.H * float64(spaceH),
			},
		})
	}
	return elements
}

// isSystemAlertOcr reports whether OCR'd text looks like a system alert, so
// buttons from ordinary screens are not injected into every empty snapshot.
func isSystemAlertOcr(boxes []ocrBox) bool {
	hasButton, hasPrompt := false, false
	for _, b := range boxes {
		t := strings.ToLower(b.Text)
		if ocrAlertButtonRegex.MatchString(strings.TrimSpace(b.Text)) {
			hasButton = true
		}
		if strings.Contains(t, "would like to") || strings.Contains(t, "notifications") ||
			strings.Contains(t, "open in") || strings.Contains(t, "track your activity") ||
			ocrAllowToRegex.MatchString(t) {
			hasPrompt = true
		}
	}
	return hasButton && hasPrompt
}
