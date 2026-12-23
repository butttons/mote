package daemon

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

var (
	expoDevClientRegex                 = regexp.MustCompile(`(?i)expo|dev[\s-]?client|dev(?:eloper)?\s+menu|development\s+build|shake\s+(?:your\s+)?device`)
	androidPermissionControllerRegex   = regexp.MustCompile(`(?i)(?:^|[.:/])(?:com\.)?(?:google\.)?android\.permissioncontroller(?:$|[.:/])`)
	androidPermissionAllowIDRegex      = regexp.MustCompile(`(?i)(?:permission_allow_button|permission_allow_foreground_only_button|permission_allow_one_time_button)(?:$|[^A-Za-z0-9_])`)
	androidPermissionForegroundIDRegex = regexp.MustCompile(`(?i)permission_allow_foreground_only_button(?:$|[^A-Za-z0-9_])`)
	androidPermissionAllowIDOnlyRegex  = regexp.MustCompile(`(?i)permission_allow_button(?:$|[^A-Za-z0-9_])`)
	androidPermissionOneTimeIDRegex    = regexp.MustCompile(`(?i)permission_allow_one_time_button(?:$|[^A-Za-z0-9_])`)
	androidPermissionPromptRegex       = regexp.MustCompile(`(?i)\ballow\b.+?\bto\b.+?\b(?:send|access|use|take|record|find|see|connect|receive|show|disable|enable|manage)\b`)
	openInPromptRegex                  = regexp.MustCompile(`(?i)\bopen in\b`)
	androidChromePackageRegex          = regexp.MustCompile(`(?i)\bcom\.android\.chrome\b`)
	androidChromeFRERegex              = regexp.MustCompile(`(?i)welcome to chrome|use without an account|accept & continue|turn on sync|chrome notifications`)
)

func alertHasFrame(element AxElement) bool {
	return element.Enabled && element.Frame.W > 0 && element.Frame.H > 0
}

func isButtonElement(element AxElement) bool {
	return alertHasFrame(element) && regexp.MustCompile(`(?i)button`).MatchString(element.Role)
}

func isAndroidPermissionButtonLabel(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "allow", "while using the app", "allow while using app", "only this time":
		return true
	}
	return false
}

func isAndroidPermissionAllowElement(element AxElement) bool {
	if !alertHasFrame(element) {
		return false
	}
	if androidPermissionAllowIDRegex.MatchString(element.Identifier) {
		return true
	}
	if androidPermissionControllerRegex.MatchString(element.Identifier) && isAndroidPermissionButtonLabel(element.Label) {
		return true
	}
	return false
}

func isAndroidPermissionDialog(elements []AxElement) bool {
	for _, element := range elements {
		combined := element.Identifier + " " + element.Label + " " + element.Value
		if androidPermissionControllerRegex.MatchString(combined) ||
			androidPermissionAllowIDRegex.MatchString(element.Identifier) ||
			androidPermissionPromptRegex.MatchString(element.Label) {
			return true
		}
	}
	return false
}

func IsExpoDevClientWelcome(elements []AxElement) bool {
	for _, element := range elements {
		combined := element.Label + " " + element.Value + " " + element.Identifier
		if expoDevClientRegex.MatchString(combined) {
			return true
		}
	}
	return false
}

func isOpenInPrompt(elements []AxElement) bool {
	for _, element := range elements {
		combined := element.Label + " " + element.Value
		if openInPromptRegex.MatchString(combined) {
			return true
		}
	}
	return false
}

func isAndroidChromeFRE(elements []AxElement) bool {
	for _, element := range elements {
		combined := element.Identifier + " " + element.Label + " " + element.Value
		if androidChromePackageRegex.MatchString(combined) || androidChromeFRERegex.MatchString(combined) {
			return true
		}
	}
	return false
}

// FindSystemAlertButtonForSnapshot prefers SpringBoard ownership telemetry
// when available so generic in-app buttons labeled "Allow" are not auto-tapped.
func FindSystemAlertButtonForSnapshot(snapshot *AxSnapshotResult) *AxElement {
	if snapshot == nil {
		return nil
	}
	return findSystemAlertButton(snapshot.Elements, snapshot.RootPid > 0, snapshot.IsSpringBoard)
}

func FindSystemAlertButton(elements []AxElement) *AxElement {
	return findSystemAlertButton(elements, false, false)
}

func findSystemAlertButton(elements []AxElement, knownOwner bool, isSpringBoard bool) *AxElement {
	permissionDialog := isAndroidPermissionDialog(elements)
	buttons := []AxElement{}
	for _, element := range elements {
		if isButtonElement(element) || isAndroidPermissionAllowElement(element) ||
			(permissionDialog && alertHasFrame(element) && isAndroidPermissionButtonLabel(element.Label)) {
			buttons = append(buttons, element)
		}
	}
	if len(buttons) == 0 {
		return nil
	}
	byExactLabel := func(targets ...string) *AxElement {
		targetSet := map[string]bool{}
		for _, t := range targets {
			targetSet[t] = true
		}
		for i := range buttons {
			if targetSet[strings.ToLower(strings.TrimSpace(buttons[i].Label))] {
				el := buttons[i]
				return &el
			}
		}
		return nil
	}
	byIdentifier := func(pattern *regexp.Regexp) *AxElement {
		for i := range buttons {
			if pattern.MatchString(buttons[i].Identifier) {
				el := buttons[i]
				return &el
			}
		}
		return nil
	}
	if att := byExactLabel("ask app not to track"); att != nil {
		return att
	}
	if permissionDialog {
		foreground := byIdentifier(androidPermissionForegroundIDRegex)
		if foreground == nil {
			foreground = byExactLabel("allow while using app", "while using the app")
		}
		if foreground != nil {
			return foreground
		}
		allow := byIdentifier(androidPermissionAllowIDOnlyRegex)
		if allow == nil {
			allow = byExactLabel("allow")
		}
		if allow != nil {
			return allow
		}
		oneTime := byIdentifier(androidPermissionOneTimeIDRegex)
		if oneTime == nil {
			oneTime = byExactLabel("only this time")
		}
		if oneTime != nil {
			return oneTime
		}
	}
	if allowWhile := byExactLabel("allow while using app", "while using the app"); allowWhile != nil {
		return allowWhile
	}
	// Bare "Allow" is safe on SpringBoard, on Android permission dialogs (handled
	// above), or when ownership is unknown (legacy helpers/tests). When we know
	// the tree belongs to a regular iOS app, skip bare "Allow" so we never tap
	// an in-app onboarding button.
	if !knownOwner || isSpringBoard {
		if allow := byExactLabel("allow"); allow != nil {
			return allow
		}
	}
	if isOpenInPrompt(elements) {
		if open := byExactLabel("open"); open != nil {
			return open
		}
	}
	if IsExpoDevClientWelcome(elements) {
		if cont := byExactLabel("continue"); cont != nil {
			return cont
		}
		if gotIt := byExactLabel("got it"); gotIt != nil {
			return gotIt
		}
		if closeBtn := byExactLabel("close"); closeBtn != nil {
			return closeBtn
		}
		if dismissBtn := byExactLabel("dismiss"); dismissBtn != nil {
			return dismissBtn
		}
	}
	if isAndroidChromeFRE(elements) {
		if btn := byExactLabel("use without an account", "accept & continue", "no thanks", "got it"); btn != nil {
			return btn
		}
	}
	return nil
}

type DismissSystemAlertsOptions struct {
	SessionID           string
	AxTarget            AxSessionTarget
	InputTarget         InputSessionTarget
	AxTreeHub           *AxTreeHub
	NativeInputHub      *NativeInputHub
	RecordActivity      func(draft RecordActivityDraft)
	MaxAttempts         int
	SettleDelayMs       *int
	WaitForFirstAlertMs int
}

func shouldFallbackToAlertOcr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unavailable") ||
		strings.Contains(msg, "is closed") ||
		strings.Contains(msg, "unsupported")
}

func DismissSystemAlerts(options DismissSystemAlertsOptions) []string {
	maxAttempts := options.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	settleDelay := 180
	if os.Getenv("VITEST") != "" {
		settleDelay = 10
	}
	if options.SettleDelayMs != nil {
		settleDelay = *options.SettleDelayMs
	}
	dismissed := []string{}
	lastSignature := ""
	sameSignatureCount := 0
	waitDeadline := time.Now().Add(time.Duration(options.WaitForFirstAlertMs) * time.Millisecond)
	vitestOverride := 0
	if os.Getenv("VITEST") != "" {
		vitestOverride = 10
	}
	pollAttempt := 0
	haveValidAppSnapshot := false
	var lastOcrAt time.Time
	for len(dismissed) < maxAttempts {
		if options.AxTreeHub == nil {
			break
		}
		var button *AxElement
		var directResolved *ResolvedRefPoint
		if haveValidAppSnapshot && options.AxTarget.Platform == "ios" && options.AxTarget.UDID != "" {
			// Already captured a valid non-empty app tree on an earlier attempt;
			// poll only the lightweight SpringBoard overlay probe until a prompt
			// appears (or the wait window expires) instead of re-dumping the full
			// AX tree on every iteration.
			if overlay, ovErr := options.AxTreeHub.ProbeIosOverlay(options.AxTarget); ovErr == nil && overlay != nil {
				if overlay.IsSpringBoard && len(overlay.Elements) > 0 {
					w, h := LogicalScreenForTarget(options.AxTarget)
					if found := FindSystemAlertButtonForSnapshot(overlay); found != nil {
						button = found
						directResolved = elementToResolvedPoint(*found, w, h, found.Ref)
					}
				}
				if button == nil {
					if len(dismissed) == 0 && options.WaitForFirstAlertMs > 0 && time.Now().Before(waitDeadline) {
						pollMs := adaptivePollIntervalMs(pollAttempt, vitestOverride)
						pollAttempt++
						time.Sleep(time.Duration(pollMs) * time.Millisecond)
						continue
					}
					break
				}
			}
		}
		if button == nil {
			snapshot, err := options.AxTreeHub.CaptureSnapshot(options.AxTarget)
			if err != nil {
				if len(dismissed) == 0 && options.WaitForFirstAlertMs > 0 && time.Now().Before(waitDeadline) {
					pollMs := adaptivePollIntervalMs(pollAttempt, vitestOverride)
					pollAttempt++
					time.Sleep(time.Duration(pollMs) * time.Millisecond)
					continue
				}
				break
			}
			if len(snapshot.Elements) > 0 && !isEmptyIosAxRoot(snapshot.Elements) {
				haveValidAppSnapshot = true
			}
			button = FindSystemAlertButtonForSnapshot(snapshot)
		}
		if button == nil && options.AxTarget.Platform == "ios" && options.AxTarget.UDID != "" {
			// SpringBoard prompts can sit on top of a non-empty frontmost-app tree.
			// Try the fast AXP HitTest (requestType=6) overlay probe (~2-14ms) first;
			// fall back to throttled Vision OCR only if the persistent driver is
			// genuinely unavailable (not on a transient mid-launch hitTest timeout,
			// which would stall `open` for ~1s).
			if overlay, ovErr := options.AxTreeHub.ProbeIosOverlay(options.AxTarget); ovErr == nil && overlay != nil {
				if overlay.IsSpringBoard && len(overlay.Elements) > 0 {
					w, h := LogicalScreenForTarget(options.AxTarget)
					if found := FindSystemAlertButtonForSnapshot(overlay); found != nil {
						button = found
						directResolved = elementToResolvedPoint(*found, w, h, found.Ref)
					}
				}
			} else if shouldFallbackToAlertOcr(ovErr) && time.Since(lastOcrAt) > 1500*time.Millisecond {
				lastOcrAt = time.Now()
				if boxes, ocrErr := ocrCaptureFn(options.AxTarget.UDID); ocrErr == nil && isSystemAlertOcr(boxes) {
					w, h := LogicalScreenForTarget(options.AxTarget)
					if found := FindSystemAlertButton(ocrBoxesToElements(boxes, w, h, 1)); found != nil {
						button = found
						directResolved = elementToResolvedPoint(*found, w, h, found.Ref)
					}
				}
			}
		}
		if button == nil {
			if len(dismissed) == 0 && options.WaitForFirstAlertMs > 0 && time.Now().Before(waitDeadline) {
				pollMs := adaptivePollIntervalMs(pollAttempt, vitestOverride)
				pollAttempt++
				time.Sleep(time.Duration(pollMs) * time.Millisecond)
				continue
			}
			break
		}
		signature := button.Label + "|" + itoaFloat(button.Frame.X) + "," + itoaFloat(button.Frame.Y) + "," + itoaFloat(button.Frame.W) + "," + itoaFloat(button.Frame.H)
		if signature == lastSignature {
			sameSignatureCount++
			if sameSignatureCount >= 2 {
				break
			}
		} else {
			lastSignature = signature
			sameSignatureCount = 0
		}
		resolved := directResolved
		if resolved == nil {
			resolved = options.AxTreeHub.ResolveRef(options.SessionID, button.Ref)
		}
		if resolved == nil {
			break
		}
		tapStart := time.Now().UnixMilli()
		ok := false
		if options.NativeInputHub != nil {
			ok = options.NativeInputHub.TapNormalized(options.InputTarget, resolved.X, resolved.Y)
		}
		if ok {
			options.AxTreeHub.InvalidateSnapshotCache(options.SessionID)
		}
		durationMs := time.Now().UnixMilli() - tapStart
		detail := `auto-dismiss alert "` + button.Label + `"`
		draft := RecordActivityDraft{
			Kind:       "tap",
			Command:    "auto-dismiss-alert",
			Ref:        resolved.Ref,
			Args:       button.Label,
			Detail:     detail,
			Status:     "ok",
			DurationMs: int64Pointer(durationMs),
			At:         int64Pointer(tapStart),
			Geometry: &InteractionGeometry{
				Kind:       "tap",
				X:          floatPointer(resolved.X),
				Y:          floatPointer(resolved.Y),
				Rect:       &resolved.Rect,
				Ref:        resolved.Ref,
				Label:      resolved.Label,
				DurationMs: int64Pointer(durationMs),
			},
		}
		if !ok {
			draft.Status = "failed"
			draft.Error = `Native tap failed while dismissing alert "` + button.Label + `".`
		}
		if options.RecordActivity != nil {
			options.RecordActivity(draft)
		}
		if !ok {
			break
		}
		dismissed = append(dismissed, button.Label)
		haveValidAppSnapshot = false
		if settleDelay > 0 {
			time.Sleep(time.Duration(settleDelay) * time.Millisecond)
		}
	}
	return dismissed
}

func itoaFloat(v float64) string {
	return fmt.Sprintf("%g", v)
}
