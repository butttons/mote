package daemon

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// DuoDisplaySpec describes the known integrated displays and hinge geometry of iPhone Duo.
type DuoDisplaySpec struct {
	OuterDisplayID   int
	InnerDisplayID   int
	OuterResolution  string
	InnerResolution  string
	OuterWidth       int
	OuterHeight      int
	InnerWidth       int
	InnerHeight      int
	PointScale       float64
	DisplaySwapAngle float64
}

var iPhoneDuoSpec = DuoDisplaySpec{
	OuterDisplayID:   1,
	InnerDisplayID:   3,
	OuterResolution:  "1398×2034",
	InnerResolution:  "2853×2007",
	OuterWidth:       1398,
	OuterHeight:      2034,
	InnerWidth:       2853,
	InnerHeight:      2007,
	PointScale:       3.0,
	DisplaySwapAngle: 111.0,
}

// DuoDisplayRotationCW returns the clockwise rotation (in degrees) needed to display
// the given iPhone Duo integrated display upright. On iOS 27.3, the inner display (Screen ID 3)
// renders Landscape Left inside a 2007×2853 portrait framebuffer, so it requires 90° CW rotation.
func DuoDisplayRotationCW(displayID int) int {
	if displayID == iPhoneDuoSpec.InnerDisplayID {
		return 90
	}
	return 0
}

// IsFoldableIosDevice reports whether an iOS device name corresponds to a foldable simulator.
func IsFoldableIosDevice(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "iphone duo") || lower == "duo"
}

// ParseDuoPostureAngle converts a posture name or numeric angle string into degrees in [0, 180].
func ParseDuoPostureAngle(raw string) (float64, bool) {
	trimmed := strings.TrimSpace(strings.ToLower(raw))
	switch trimmed {
	case "closed", "folded":
		return 0, true
	case "half", "half-open", "half_open", "partially-open", "partially_open", "partial":
		return 120, true
	case "open", "open-flat", "open_flat", "flat", "unfolded":
		return 180, true
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 180 {
		return 0, false
	}
	return v, true
}

// DuoPostureForAngle maps a hinge angle in degrees to a canonical posture label.
func DuoPostureForAngle(angle float64) string {
	switch {
	case angle < iPhoneDuoSpec.DisplaySwapAngle:
		return "closed"
	case angle < 165.0:
		return "partially-open"
	default:
		return "open"
	}
}

// DuoActiveDisplay summarizes the currently active integrated display reported by CoreDevice displayinfo.
type DuoActiveDisplay struct {
	DisplayID      int
	Name           string // "outer" | "inner" | raw display name
	DeviceName     string
	Width          int
	Height         int
	PointScale     float64
	BacklightState string
}

func parseActiveIosDisplay(payload map[string]any, preferDisplayIDs ...int) (*DuoActiveDisplay, bool) {
	preferID := 0
	if len(preferDisplayIDs) > 0 {
		preferID = preferDisplayIDs[0]
	}
	root := payload
	if nested, ok := payload["displayInfo"].(map[string]any); ok {
		root = nested
	}
	rawDisplays, ok := root["displays"].([]any)
	if !ok || len(rawDisplays) == 0 {
		return nil, false
	}
	var firstActiveOn *DuoActiveDisplay
	var fallback *DuoActiveDisplay
	for _, entry := range rawDisplays {
		m, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if ext, ok := m["external"].(bool); ok && ext {
			continue
		}
		displayID := 0
		if v, ok := numberValue(m["displayId"]); ok {
			displayID = int(v)
		}
		width, height := 0, 0
		if sz, ok := m["nativeSize"].([]any); ok && len(sz) >= 2 {
			if w, ok := numberValue(sz[0]); ok {
				width = int(math.Round(w))
			}
			if h, ok := numberValue(sz[1]); ok {
				height = int(math.Round(h))
			}
		}
		if width <= 0 || height <= 0 {
			continue
		}
		scale := iPhoneDuoSpec.PointScale
		if s, ok := numberValue(m["pointScale"]); ok && s > 0.5 {
			scale = s
		}
		devName, _ := m["deviceName"].(string)
		dispName, _ := m["name"].(string)
		backlight, _ := m["backlightState"].(string)
		activeFlag, _ := m["active"].(bool)

		canonicalName := dispName
		if displayID == iPhoneDuoSpec.OuterDisplayID || devName == "primary" {
			canonicalName = "outer"
		} else if displayID == iPhoneDuoSpec.InnerDisplayID || devName == "primary-1" {
			canonicalName = "inner"
		}
		if DuoDisplayRotationCW(displayID) == 90 {
			width, height = height, width
		}

		info := &DuoActiveDisplay{
			DisplayID:      displayID,
			Name:           canonicalName,
			DeviceName:     devName,
			Width:          width,
			Height:         height,
			PointScale:     scale,
			BacklightState: backlight,
		}
		if backlight == "activeOn" {
			if preferID > 0 && displayID == preferID {
				return info, true
			}
			if firstActiveOn == nil {
				firstActiveOn = info
			}
		}
		if activeFlag && fallback == nil {
			fallback = info
		}
		if fallback == nil {
			fallback = info
		}
	}
	if firstActiveOn != nil {
		return firstActiveOn, true
	}
	if fallback != nil {
		return fallback, true
	}
	return nil, false
}

// IosDisplayID returns the currently selected display ID for an iOS simulator UDID (0 if default).
func (d *DeviceDriver) IosDisplayID(udid string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.iosDisplayIDs[udid]
}

// SetIosDisplayID updates the active display selection for screenshot/video/driver helpers.
func (d *DeviceDriver) SetIosDisplayID(udid string, displayID int) *DeviceError {
	if udid == "" {
		return nil
	}
	d.mu.Lock()
	prev := d.iosDisplayIDs[udid]
	if displayID > 0 {
		d.iosDisplayIDs[udid] = displayID
	} else {
		delete(d.iosDisplayIDs, udid)
	}
	d.mu.Unlock()
	if prev != displayID {
		d.closeIosScreenshotChannel(udid)
	}
	if displayID > 0 {
		if drv := d.getIosPersistentDriver(); drv != nil {
			if _, err := drv.SetDisplay(context.Background(), udid, displayID, DuoDisplayRotationCW(displayID)); err != nil {
				return deviceErrorCode("Failed to select iOS display: "+err.Error(), "DISPLAY_SELECT_FAILED", "")
			}
		}
	}
	return nil
}

// FetchActiveIosDisplay queries CoreDevice displayinfo to find the active integrated display.
func (d *DeviceDriver) FetchActiveIosDisplay(udid string, preferDisplayIDs ...int) (*DuoActiveDisplay, *DeviceError) {
	payload, err := d.runDeviceControl(udid, "display-info")
	if err != nil {
		return nil, err
	}
	info, ok := parseActiveIosDisplay(payload, preferDisplayIDs...)
	if !ok {
		return nil, deviceErrorCode("display-info did not report an active integrated display", "DEVICE_OVERRIDE_FAILED", "")
	}
	return info, nil
}

// SetHingeAngle sets the hinge angle (0..180 degrees) on a foldable iOS simulator and returns the active display.
func (d *DeviceDriver) SetHingeAngle(udid string, angle float64) (*DuoActiveDisplay, *DeviceError) {
	if math.IsNaN(angle) || math.IsInf(angle, 0) || angle < 0 || angle > 180 {
		return nil, deviceErrorCode("hingeAngle must be a number between 0 and 180.", "INVALID_REQUEST", "")
	}
	if _, err := d.runDeviceControl(udid, "set-hinge", formatGoNumber(angle)); err != nil {
		return nil, deviceErrorCode(fmt.Sprintf("Failed to set hinge angle on iOS simulator: %s", err.Message), "DEVICE_OVERRIDE_FAILED", err.Stderr)
	}
	expectedDisplayID := iPhoneDuoSpec.OuterDisplayID
	if angle >= iPhoneDuoSpec.DisplaySwapAngle {
		expectedDisplayID = iPhoneDuoSpec.InnerDisplayID
	}
	var lastInfo *DuoActiveDisplay
	var lastErr *DeviceError
	for attempt := 0; attempt < 8; attempt++ {
		info, err := d.FetchActiveIosDisplay(udid, expectedDisplayID)
		if err == nil && info != nil {
			lastInfo = info
			if info.DisplayID == expectedDisplayID {
				return info, nil
			}
		} else {
			lastErr = err
		}
		time.Sleep(200 * time.Millisecond)
	}
	if lastInfo != nil {
		return lastInfo, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, deviceErrorCode("Failed to read active display after setting hinge angle.", "DEVICE_OVERRIDE_FAILED", "")
}

// SetDisplay switches the active framebuffer descriptor inside the persistent ios-driver process.
func (d *IosPersistentDriver) SetDisplay(ctx context.Context, udid string, screenID int, rotateCW int) (*iosDriverResponse, error) {
	payload := map[string]any{"screenId": screenID}
	if rotateCW != 0 {
		payload["rotate"] = rotateCW
	}
	return d.request(ctx, udid, "display", payload, 5*time.Second)
}
