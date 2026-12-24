package daemon

import (
	"fmt"
	"math"
	"os"
	"strings"
	"time"
)

func parseVideoResolution(resolution, platform string) (int, int) {
	return parseResolutionDim(resolution, platform)
}

func videoTargetForSession(session *Session) VideoSessionTarget {
	w, h := parseVideoResolution(session.Device.Resolution, session.Platform)
	target := VideoSessionTarget{
		SessionID: session.ID,
		Platform:  session.Platform,
		Width:     w,
		Height:    h,
	}
	if session.Platform == "ios" {
		target.UDID = session.Device.UDID
		target.DisplayID = session.Device.DisplayID
	} else {
		target.Serial = session.Device.UDID
	}
	return target
}

func videoInputTargetForSession(session *Session) VideoSessionTarget {
	return videoTargetForSession(session)
}

func inputTargetForSession(session *Session) InputSessionTarget {
	w, h := parseVideoResolution(session.Device.Resolution, session.Platform)
	target := InputSessionTarget{
		SessionID: session.ID,
		Platform:  session.Platform,
		Width:     w,
		Height:    h,
	}
	if session.Platform == "ios" {
		target.UDID = session.Device.UDID
	} else {
		target.Serial = session.Device.UDID
	}
	return target
}

func axTargetForSession(session *Session) AxSessionTarget {
	w, h := parseVideoResolution(session.Device.Resolution, session.Platform)
	target := AxSessionTarget{
		SessionID:  session.ID,
		Platform:   session.Platform,
		Width:      w,
		Height:     h,
		DeviceName: session.Device.Name,
	}
	if session.Platform == "ios" {
		target.UDID = session.Device.UDID
	} else {
		target.Serial = session.Device.UDID
	}
	return target
}

func resolveFillFocusSettleMsFromEnv(getenv func(string) string) int {
	if getenv("VITEST") != "" || getenv("NODE_ENV") == "test" {
		return 0
	}
	return 120
}

func ResolveFillFocusSettleMs() int {
	return resolveFillFocusSettleMsFromEnv(os.Getenv)
}

func sleepMillis(ms int) {
	if ms > 0 {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
}

func isUnderTestEnv() bool {
	return os.Getenv("VITEST") != "" || os.Getenv("NODE_ENV") == "test"
}

func bodyObject(raw any) (map[string]any, bool) {
	obj, ok := raw.(map[string]any)
	return obj, ok
}

func numberFromBody(body map[string]any, key string) (float64, bool) {
	raw, exists := body[key]
	if !exists {
		return 0, false
	}
	return numberValue(raw)
}

func numberFromBodyDefault(body map[string]any, keys ...string) (float64, bool) {
	for _, key := range keys {
		if value, exists := body[key]; exists && value != nil {
			return numberValue(value)
		}
	}
	return 0, false
}

func fillTargetShouldClear(currentValue string, explicitClear bool) bool {
	return explicitClear || currentValue != ""
}

func fillVerificationLabel(target resolvedPoint) string {
	if label := strings.TrimSpace(target.Label); label != "" {
		return label
	}
	if target.Ref != "" {
		return target.Ref
	}
	return "target"
}

func findFillTargetElement(elements []AxElement, target resolvedPoint) *AxElement {
	origin := target.Element
	if origin == nil {
		for i := range elements {
			if elements[i].Ref == target.Ref {
				return &elements[i]
			}
		}
		return nil
	}
	if origin.Identifier != "" {
		for i := range elements {
			if elements[i].Identifier == origin.Identifier && (origin.Role == "" || elements[i].Role == origin.Role) {
				return &elements[i]
			}
		}
	}
	for i := range elements {
		if elements[i].Ref == target.Ref && (origin.Role == "" || elements[i].Role == origin.Role) {
			return &elements[i]
		}
	}
	for i := range elements {
		if elements[i].Role != origin.Role {
			continue
		}
		if origin.Label != "" && elements[i].Label != origin.Label {
			continue
		}
		if framesEqual(elements[i].Frame, origin.Frame) {
			return &elements[i]
		}
	}
	for i := range elements {
		if elements[i].Role == origin.Role && framesEqual(elements[i].Frame, origin.Frame) {
			return &elements[i]
		}
	}
	return nil
}

func isKnownEmptyFieldPlaceholder(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "search or enter website",
		"search or enter website name",
		"search or type url",
		"search or type web address":
		return true
	}
	return false
}

func fillElementValueMatches(element *AxElement, text string) bool {
	if text == "" {
		return strings.TrimSpace(element.Value) == ""
	}
	return strings.Contains(element.Value, text)
}

func fillClearMatches(element *AxElement, priorValue string) bool {
	val := strings.TrimSpace(element.Value)
	if val == "" {
		return true
	}
	// If the field reverted from a non-placeholder value to its empty
	// placeholder (e.g. Safari Address bar -> "Search or enter website"),
	// clearing succeeded.
	if strings.TrimSpace(priorValue) != "" && strings.TrimSpace(priorValue) != val {
		if isKnownEmptyFieldPlaceholder(val) {
			return true
		}
		if element.Label != "" && strings.EqualFold(val, strings.TrimSpace(element.Label)) {
			return true
		}
	}
	return false
}

func snapshotContainsText(elements []AxElement, text string) bool {
	if text == "" {
		return true
	}
	for _, element := range elements {
		if strings.Contains(element.Value, text) || strings.Contains(element.Label, text) {
			return true
		}
	}
	return false
}

func verifyFillSnapshot(elements []AxElement, target resolvedPoint, text string, snapshotAvailable bool) (bool, string) {
	label := fillVerificationLabel(target)
	if !snapshotAvailable {
		return false, fmt.Sprintf("Fill could not be verified because the post-fill snapshot for %s was unavailable.", label)
	}
	targetElement := findFillTargetElement(elements, target)
	if targetElement == nil {
		if snapshotContainsText(elements, text) {
			return true, ""
		}
		return false, fmt.Sprintf("Fill may not have stuck: %s disappeared or closed after filling and %q was not found in the post-fill snapshot.", label, text)
	}
	if text == "" {
		if fillClearMatches(targetElement, target.Value) {
			return true, ""
		}
		return false, fmt.Sprintf("Fill may not have stuck: %s still has value %q instead of being empty in the post-fill snapshot.", label, targetElement.Value)
	}
	if fillElementValueMatches(targetElement, text) {
		return true, ""
	}
	return false, fmt.Sprintf("Fill may not have stuck: %s still has value %q instead of containing %q in the post-fill snapshot.", label, targetElement.Value, text)
}

func (s *daemonServer) dismissSystemAlertFromElements(session *Session, elements []AxElement) ([]string, *AxSnapshotResult) {
	return s.dismissSystemAlertFromSnapshot(session, &AxSnapshotResult{Elements: elements})
}

func (s *daemonServer) dismissSystemAlertFromSnapshot(session *Session, snapshot *AxSnapshotResult) ([]string, *AxSnapshotResult) {
	button := FindSystemAlertButtonForSnapshot(snapshot)
	if button == nil {
		return nil, nil
	}
	resolved := s.axTreeHub.ResolveRef(session.ID, button.Ref)
	if resolved == nil {
		spaceW, spaceH, ok := s.axTreeHub.GetCachedSpace(session.ID)
		if !ok {
			spaceW, spaceH = LogicalScreenForTarget(axTargetForSession(session))
		}
		resolved = elementToResolvedPoint(*button, spaceW, spaceH, button.Ref)
	}
	tapStart := nowMillis()
	okTap := s.nativeInputHub.TapNormalized(inputTargetForSession(session), resolved.X, resolved.Y)
	if okTap {
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
	}
	status := "failed"
	if okTap {
		status = "ok"
	}
	duration := nowMillis() - tapStart
	_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
		Kind:       "tap",
		Command:    "auto-dismiss-alert",
		Ref:        resolved.Ref,
		Args:       button.Label,
		Detail:     `auto-dismiss alert "` + button.Label + `"`,
		Status:     status,
		DurationMs: int64Pointer(duration),
		At:         int64Pointer(tapStart),
		Geometry: &InteractionGeometry{
			Kind:       "tap",
			X:          floatPointer(resolved.X),
			Y:          floatPointer(resolved.Y),
			Rect:       &resolved.Rect,
			Ref:        resolved.Ref,
			Label:      resolved.Label,
			DurationMs: int64Pointer(duration),
		},
	})
	if !okTap {
		return nil, nil
	}
	refreshed, err := s.axTreeHub.CaptureSnapshot(axTargetForSession(session))
	if err != nil {
		return []string{button.Label}, nil
	}
	if refreshed.Elements == nil {
		refreshed.Elements = []AxElement{}
	}
	return []string{button.Label}, refreshed
}

func (s *daemonServer) executeSnapshotAction(session *Session, enrichAppState bool) (map[string]any, *ApiError) {
	startedAt := nowMillis()
	snapshot, err := s.axTreeHub.CaptureSnapshotOrCached(axTargetForSession(session))
	if err != nil {
		duration := nowMillis() - startedAt
		_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       "snapshot",
			Command:    "snapshot",
			Detail:     "snapshot failed: " + err.Error(),
			Status:     "failed",
			DurationMs: int64Pointer(duration),
			Error:      err.Error(),
		})
		return nil, NewApiError(502, "SNAPSHOT_FAILED", err.Error(), nil)
	}
	dismissedAlerts := []string{}
	if s.manager.ShouldAutoDismissAlerts(session.ID) && FindSystemAlertButtonForSnapshot(snapshot) != nil {
		if dismissed, refreshed := s.dismissSystemAlertFromSnapshot(session, snapshot); len(dismissed) > 0 {
			dismissedAlerts = append(dismissedAlerts, dismissed...)
			if refreshed != nil {
				snapshot = refreshed
			}
		}
	}
	result := map[string]any{
		"ok":        true,
		"elapsedMs": snapshot.ElapsedMs,
		"elements":  snapshot.Elements,
	}
	if len(dismissedAlerts) > 0 {
		result["dismissedAlerts"] = dismissedAlerts
	}
	if enrichAppState {
		foregroundHint := ""
		if len(snapshot.Elements) > 0 {
			if session.Platform == "ios" {
				first := snapshot.Elements[0]
				if first.Role == "AXApplication" && strings.TrimSpace(first.Label) != "" {
					foregroundHint = strings.TrimSpace(first.Label)
				}
			} else if session.Platform == "android" {
				foregroundHint = inferAndroidForegroundPackageFromElements(snapshot.Elements)
			}
		}
		appState, appErr := s.manager.CachedAppState(session.ID, foregroundHint)
		if appErr == nil {
			if appState.HasForegroundApp {
				result["foregroundApp"] = appState.ForegroundApp
			}
			if appState.HasInstalledApps {
				result["installedUserApps"] = appState.InstalledUserApps
			}
		} else {
			fg := session.ForegroundApp
			if session.Platform == "android" && foregroundHint != "" && (fg == "" || isAndroidLauncherPackage(fg)) {
				fg = foregroundHint
			}
			if fg != "" {
				result["foregroundApp"] = fg
			}
			if session.InstalledUserApps != nil {
				result["installedUserApps"] = *session.InstalledUserApps
			}
		}
	}
	duration := nowMillis() - startedAt
	_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
		Kind:       "snapshot",
		Command:    "snapshot",
		Detail:     fmt.Sprintf("snapshot (%d elements)", len(snapshot.Elements)),
		Status:     "ok",
		DurationMs: int64Pointer(duration),
	})
	return result, nil
}

func (s *daemonServer) executeDiffAction(session *Session) (map[string]any, *ApiError) {
	startedAt := nowMillis()
	previous := s.axTreeHub.GetLastElements(session.ID)
	snapshot, err := s.axTreeHub.CaptureSnapshot(axTargetForSession(session))
	if err != nil {
		duration := nowMillis() - startedAt
		_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       "snapshot",
			Command:    "diff",
			Detail:     "diff failed: " + err.Error(),
			Status:     "failed",
			DurationMs: int64Pointer(duration),
			Error:      err.Error(),
		})
		return nil, NewApiError(502, "SNAPSHOT_FAILED", err.Error(), nil)
	}
	before := previous
	if before == nil {
		before = []AxElement{}
	}
	diff := DiffSnapshots(before, snapshot.Elements)
	duration := nowMillis() - startedAt
	_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
		Kind:       "snapshot",
		Command:    "diff",
		Detail:     fmt.Sprintf("diff (+%d -%d ~%d)", len(diff.Added), len(diff.Removed), len(diff.Changed)),
		Status:     "ok",
		DurationMs: int64Pointer(duration),
	})
	return map[string]any{
		"ok":          true,
		"hadPrevious": previous != nil,
		"elapsedMs":   snapshot.ElapsedMs,
		"diff":        diff,
		"elements":    snapshot.Elements,
	}, nil
}

func (s *daemonServer) executeWaitAction(session *Session, raw any, allowMsDelay bool) (actionResult map[string]any, actionErr *ApiError) {
	defer func() {
		code := ""
		if actionErr != nil {
			code = actionErr.Code
		}
		s.maybeAutoScreenshot(session.ID, actionErr != nil, false, code)
	}()
	body, ok := bodyObject(raw)
	if !ok {
		return nil, NewApiError(400, "INVALID_REQUEST", `wait requires a JSON object with at least one of "text", "absent", or "selector".`, nil)
	}
	idle, _ := body["idle"].(bool)
	if idle {
		timeoutMs := 10000
		if rawTimeout, exists := body["timeoutMs"]; exists {
			value, ok := numberValue(rawTimeout)
			if !ok || value <= 0 {
				return nil, NewApiError(400, "INVALID_REQUEST", `"timeoutMs" must be a positive finite number.`, nil)
			}
			timeoutMs = int(math.Min(120000, math.Max(50, math.Round(value))))
		}
		quietMs := 300
		if rawQuiet, exists := pickBodyValue(body, "idleMs", "quietMs"); exists {
			if value, ok := numberValue(rawQuiet); ok && value > 0 {
				quietMs = int(math.Min(5000, math.Max(50, math.Round(value))))
			}
		}
		startedAt := nowMillis()
		target := axTargetForSession(session)
		waitResult, waitErr := s.axTreeHub.WaitForIdle(session.ID, &target, timeoutMs, quietMs, 0)
		duration := nowMillis() - startedAt
		if waitErr != nil {
			if timeoutErr, ok := waitErr.(*AxWaitTimeoutError); ok {
				dismissedAlerts := []string{}
				if s.manager.ShouldAutoDismissAlerts(session.ID) && len(timeoutErr.LastElements) > 0 && FindSystemAlertButton(timeoutErr.LastElements) != nil {
					if dismissed, _ := s.dismissSystemAlertFromElements(session, timeoutErr.LastElements); len(dismissed) > 0 {
						dismissedAlerts = append(dismissedAlerts, dismissed...)
					}
				}
				_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
					Kind:       "snapshot",
					Command:    "wait",
					Args:       "idle",
					Detail:     "wait timeout: idle",
					Status:     "failed",
					DurationMs: int64Pointer(duration),
					Error:      timeoutErr.Message,
				})
				details := map[string]any{
					"elapsedMs":        timeoutErr.ElapsedMs,
					"lastElementCount": timeoutErr.LastElementCount,
				}
				if len(dismissedAlerts) > 0 {
					details["dismissedAlerts"] = dismissedAlerts
				}
				return nil, NewApiError(408, "WAIT_TIMEOUT", timeoutErr.Message, details)
			}
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "snapshot",
				Command:    "wait",
				Args:       "idle",
				Detail:     "wait failed: " + waitErr.Error(),
				Status:     "failed",
				DurationMs: int64Pointer(duration),
				Error:      waitErr.Error(),
			})
			return nil, NewApiError(502, "SNAPSHOT_FAILED", waitErr.Error(), nil)
		}
		elements := waitResult.Elements
		dismissedAlerts := []string{}
		if s.manager.ShouldAutoDismissAlerts(session.ID) && FindSystemAlertButton(elements) != nil {
			if dismissed, refreshed := s.dismissSystemAlertFromElements(session, elements); len(dismissed) > 0 {
				dismissedAlerts = append(dismissedAlerts, dismissed...)
				if refreshed != nil {
					elements = refreshed.Elements
				}
			}
		}
		_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       "snapshot",
			Command:    "wait",
			Args:       "idle",
			Detail:     "wait idle",
			Status:     "ok",
			DurationMs: int64Pointer(duration),
		})
		result := map[string]any{
			"ok":        true,
			"matched":   true,
			"idle":      true,
			"elapsedMs": waitResult.ElapsedMs,
			"elements":  elements,
		}
		if len(dismissedAlerts) > 0 {
			result["dismissedAlerts"] = dismissedAlerts
		}
		return result, nil
	}
	text := ""
	if value, ok := body["text"].(string); ok && len(value) > 0 {
		text = value
	}
	absent := ""
	if value, ok := body["absent"].(string); ok && len(value) > 0 {
		absent = value
	}
	selector := ""
	if value, ok := body["selector"].(string); ok && len(strings.TrimSpace(value)) > 0 {
		selector = strings.TrimSpace(value)
	}
	if text == "" && absent == "" && selector == "" {
		if allowMsDelay {
			if rawMs, exists := body["ms"]; exists {
				ms, okMs := numberValue(rawMs)
				if !okMs || ms <= 0 {
					return nil, NewApiError(400, "INVALID_REQUEST", `wait "ms" must be a positive finite number.`, nil)
				}
				delayMs := int(math.Min(30000, math.Max(1, math.Round(ms))))
				startedAt := nowMillis()
				sleepMillis(delayMs)
				return map[string]any{"ok": true, "matched": true, "elapsedMs": nowMillis() - startedAt}, nil
			}
		}
		return nil, NewApiError(400, "INVALID_REQUEST", `wait requires at least one non-empty "text", "absent", or "selector".`, nil)
	}
	timeoutMs := 0
	if rawTimeout, exists := body["timeoutMs"]; exists {
		value, ok := numberValue(rawTimeout)
		if !ok || value <= 0 {
			return nil, NewApiError(400, "INVALID_REQUEST", `"timeoutMs" must be a positive finite number.`, nil)
		}
		timeoutMs = int(math.Min(120000, math.Max(50, math.Round(value))))
	}
	exact, _ := body["exact"].(bool)
	parts := []string{}
	if text != "" {
		encoded, _ := marshalJSON(text)
		parts = append(parts, "text="+string(encoded))
	}
	if absent != "" {
		encoded, _ := marshalJSON(absent)
		parts = append(parts, "absent="+string(encoded))
	}
	if selector != "" {
		parts = append(parts, selector)
	}
	waitDesc := strings.Join(parts, " ")
	startedAt := nowMillis()
	autoDismissEnabled := s.manager.ShouldAutoDismissAlerts(session.ID)
	dismissedAlerts := []string{}
	firstSeenSig := ""
	firstSeenAtMs := int64(0)
	lastDismissSig := ""
	lastDismissAtMs := int64(0)
	sameDismissCount := 0
	alertSettleMs := 350
	alertCooldownMs := 800
	if os.Getenv("VITEST") != "" {
		alertSettleMs = 0
		alertCooldownMs = 0
	}
	options := WaitForConditionOptions{
		Text:      text,
		Absent:    absent,
		Selector:  selector,
		TimeoutMs: timeoutMs,
		Exact:     exact,
	}
	if autoDismissEnabled {
		options.OnPollMiss = func(elements []AxElement) bool {
			button := FindSystemAlertButton(elements)
			if button == nil {
				return false
			}
			sig := fmt.Sprintf("%s|%s,%s,%s,%s", button.Label,
				itoaFloat(button.Frame.X), itoaFloat(button.Frame.Y), itoaFloat(button.Frame.W), itoaFloat(button.Frame.H))
			now := nowMillis()
			if sig != firstSeenSig {
				firstSeenSig = sig
				firstSeenAtMs = now
				return false
			}
			if now-firstSeenAtMs < int64(alertSettleMs) {
				return false
			}
			if sig == lastDismissSig {
				if now-lastDismissAtMs < int64(alertCooldownMs) {
					return false
				}
				if sameDismissCount >= 5 {
					return false
				}
			} else {
				lastDismissSig = sig
				sameDismissCount = 0
			}
			sameDismissCount++
			lastDismissAtMs = nowMillis()
			if dismissed, _ := s.dismissSystemAlertFromElements(session, elements); len(dismissed) > 0 {
				dismissedAlerts = append(dismissedAlerts, dismissed...)
				return true
			}
			return false
		}
	}
	target := axTargetForSession(session)
	waitResult, waitErr := s.axTreeHub.WaitForCondition(session.ID, &target, options)
	duration := nowMillis() - startedAt
	if waitErr != nil {
		if timeoutErr, ok := waitErr.(*AxWaitTimeoutError); ok {
			if autoDismissEnabled && len(timeoutErr.LastElements) > 0 && FindSystemAlertButton(timeoutErr.LastElements) != nil {
				if dismissed, _ := s.dismissSystemAlertFromElements(session, timeoutErr.LastElements); len(dismissed) > 0 {
					dismissedAlerts = append(dismissedAlerts, dismissed...)
				}
			}
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "snapshot",
				Command:    "wait",
				Args:       waitDesc,
				Detail:     "wait timeout: " + waitDesc,
				Status:     "failed",
				DurationMs: int64Pointer(duration),
				Error:      timeoutErr.Message,
			})
			details := map[string]any{
				"elapsedMs":        timeoutErr.ElapsedMs,
				"lastElementCount": timeoutErr.LastElementCount,
			}
			if len(dismissedAlerts) > 0 {
				details["dismissedAlerts"] = dismissedAlerts
			}
			return nil, NewApiError(408, "WAIT_TIMEOUT", timeoutErr.Message, details)
		}
		_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       "snapshot",
			Command:    "wait",
			Args:       waitDesc,
			Detail:     "wait failed: " + waitErr.Error(),
			Status:     "failed",
			DurationMs: int64Pointer(duration),
			Error:      waitErr.Error(),
		})
		return nil, NewApiError(502, "SNAPSHOT_FAILED", waitErr.Error(), nil)
	}
	elements := waitResult.Elements
	if autoDismissEnabled && FindSystemAlertButton(elements) != nil {
		if dismissed, refreshed := s.dismissSystemAlertFromElements(session, elements); len(dismissed) > 0 {
			dismissedAlerts = append(dismissedAlerts, dismissed...)
			if refreshed != nil {
				elements = refreshed.Elements
			}
		}
	}
	_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
		Kind:       "snapshot",
		Command:    "wait",
		Args:       waitDesc,
		Detail:     "wait " + waitDesc,
		Status:     "ok",
		DurationMs: int64Pointer(duration),
	})
	result := map[string]any{
		"ok":        true,
		"matched":   waitResult.Matched,
		"elapsedMs": waitResult.ElapsedMs,
		"elements":  elements,
	}
	if waitResult.Element != nil {
		result["element"] = waitResult.Element
	}
	if len(dismissedAlerts) > 0 {
		result["dismissedAlerts"] = dismissedAlerts
	}
	return result, nil
}

func (s *daemonServer) executeFindAction(session *Session, raw any) (map[string]any, *ApiError) {
	body, ok := bodyObject(raw)
	if !ok {
		return nil, NewApiError(400, "INVALID_REQUEST", `find requires a JSON object with "selector" or "text".`, nil)
	}
	selector := ""
	if value, ok := body["selector"].(string); ok && len(strings.TrimSpace(value)) > 0 {
		selector = strings.TrimSpace(value)
	}
	text := ""
	if value, ok := body["text"].(string); ok && len(value) > 0 {
		text = value
	}
	existsOnly, _ := body["existsOnly"].(bool)
	exact, _ := body["exact"].(bool)
	if selector == "" && text == "" {
		return nil, NewApiError(400, "INVALID_REQUEST", `find requires a non-empty "selector" or "text".`, nil)
	}
	startedAt := nowMillis()
	snapshot, err := s.axTreeHub.CaptureSnapshotOrCached(axTargetForSession(session))
	if err != nil {
		duration := nowMillis() - startedAt
		_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       "find",
			Command:    "find",
			Detail:     "find failed: " + err.Error(),
			Status:     "failed",
			DurationMs: int64Pointer(duration),
			Error:      err.Error(),
		})
		return nil, NewApiError(502, "SNAPSHOT_FAILED", err.Error(), nil)
	}
	matches := snapshot.Elements
	if selector != "" {
		matches = FindElements(matches, selector, MatchSelectorOptions{Exact: exact})
	}
	if text != "" {
		matches = FindParsedElements(matches, ParsePlainTextSelector(text), MatchSelectorOptions{Exact: exact})
	}
	duration := nowMillis() - startedAt
	queryDesc := selector
	if queryDesc == "" {
		encoded, _ := marshalJSON(text)
		queryDesc = "text=" + string(encoded)
	}
	_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
		Kind:       "find",
		Command:    "find",
		Args:       queryDesc,
		Detail:     fmt.Sprintf("find %s (%d matched)", queryDesc, len(matches)),
		Status:     "ok",
		DurationMs: int64Pointer(duration),
	})
	result := map[string]any{
		"ok":        true,
		"exists":    len(matches) > 0,
		"count":     len(matches),
		"elapsedMs": snapshot.ElapsedMs,
	}
	if !existsOnly {
		result["elements"] = matches
	}
	return result, nil
}

func (s *daemonServer) executeOpenAction(sessionID string, raw any) (actionResult map[string]any, actionErr *ApiError) {
	defer func() {
		code := ""
		if actionErr != nil {
			code = actionErr.Code
		}
		s.maybeAutoScreenshot(sessionID, actionErr != nil, true, code)
	}()
	body, _ := bodyObject(raw)
	var rawApp any
	var rawAutoDismiss any
	hasAutoDismiss := false
	forceStop := false
	hotReload := false
	if body != nil {
		rawApp = body["app"]
		if value, exists := body["autoDismissAlerts"]; exists {
			rawAutoDismiss = value
			hasAutoDismiss = true
		}
		if value, exists := body["forceStop"]; exists && value != nil {
			b, ok := value.(bool)
			if !ok {
				return nil, NewApiError(400, "INVALID_REQUEST", `"forceStop" must be a boolean when provided.`, nil)
			}
			forceStop = b
		}
		if value, exists := body["hotReload"]; exists && value != nil {
			b, ok := value.(bool)
			if !ok {
				return nil, NewApiError(400, "INVALID_REQUEST", `"hotReload" must be a boolean when provided.`, nil)
			}
			hotReload = b
		}
	}
	if hasAutoDismiss && rawAutoDismiss != nil {
		if _, ok := rawAutoDismiss.(bool); !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `"autoDismissAlerts" must be a boolean when provided.`, nil)
		}
	}
	result, err := s.manager.OpenAppWithOptions(sessionID, rawApp, OpenAppOptions{ForceStop: forceStop, HotReload: hotReload})
	if err != nil {
		return nil, err
	}
	s.axTreeHub.InvalidateSnapshotCache(sessionID)
	sessionAutoDismiss := s.manager.ShouldAutoDismissAlerts(sessionID)
	shouldDismiss := sessionAutoDismiss
	if hasAutoDismiss {
		if value, ok := rawAutoDismiss.(bool); ok {
			shouldDismiss = value
		}
	}
	response := map[string]any{
		"ok":        true,
		"sessionId": result.SessionID,
		"app":       result.App,
		"event":     result.Event,
	}
	if shouldDismiss {
		if session, getErr := s.manager.GetSession(sessionID); getErr == nil {
			dismissed := DismissSystemAlerts(DismissSystemAlertsOptions{
				SessionID:           sessionID,
				AxTarget:            axTargetForSession(session),
				InputTarget:         inputTargetForSession(session),
				AxTreeHub:           s.axTreeHub,
				NativeInputHub:      s.nativeInputHub,
				WaitForFirstAlertMs: 200,
				RecordActivity: func(draft RecordActivityDraft) {
					_, _ = s.manager.RecordActivity(sessionID, draft)
				},
			})
			response["dismissedAlerts"] = dismissed
		}
	}
	return response, nil
}

type resolvedPoint struct {
	Ref     string
	Rect    NormalizedRect
	Label   string
	X       float64
	Y       float64
	AbsX    int
	AbsY    int
	Value   string
	Element *AxElement
}

func closestElementSummary(elements []AxElement) string {
	parts := make([]string, 0, len(elements))
	for _, element := range elements {
		role := strings.ToLower(strings.TrimPrefix(strings.ToLower(element.Role), "ax"))
		label := strings.TrimSpace(element.Label)
		if label == "" {
			label = strings.TrimSpace(element.Value)
		}
		if label != "" {
			parts = append(parts, fmt.Sprintf("%s [%s] %q", element.Ref, role, label))
		} else {
			parts = append(parts, fmt.Sprintf("%s [%s]", element.Ref, role))
		}
	}
	return strings.Join(parts, ", ")
}

func selectorNotFoundError(selector string, closest []AxElement) *ApiError {
	encoded, _ := marshalJSON(selector)
	message := fmt.Sprintf("No element matched selector %s.", string(encoded))
	if len(closest) > 0 {
		message += " Closest elements: " + closestElementSummary(closest) + "."
	}
	details := map[string]any{"selector": selector, "closestElements": closest, "closest": closest}
	if len(closest) > 0 {
		suggestions := make([]string, 0, len(closest))
		for _, element := range closest {
			suggestions = append(suggestions, fmt.Sprintf("%s %s", element.Ref, element.Label))
		}
		details["suggestions"] = suggestions
	}
	return NewApiError(400, "SELECTOR_NOT_FOUND", message, details)
}

func refNotFoundError(sessionID, ref string, closest []AxElement) *ApiError {
	message := fmt.Sprintf(`Element ref "%s" not found in last snapshot. Call GET /api/sessions/%s/snapshot first.`, ref, sessionID)
	if len(closest) > 0 {
		message += " Closest elements: " + closestElementSummary(closest) + "."
	}
	return NewApiError(400, "REF_NOT_FOUND", message, map[string]any{"ref": ref, "closestElements": closest, "closest": closest})
}

func toResolvedPoint(point *ResolvedRefPoint) resolvedPoint {
	value := ""
	if point.Element != nil {
		value = point.Element.Value
	}
	return resolvedPoint{
		Ref:     point.Ref,
		Rect:    point.Rect,
		Label:   point.Label,
		X:       point.X,
		Y:       point.Y,
		AbsX:    point.AbsX,
		AbsY:    point.AbsY,
		Value:   value,
		Element: point.Element,
	}
}

func (s *daemonServer) executeInputAction(sessionID string, raw any) (actionResult map[string]any, actionErr *ApiError) {
	defer func() {
		code := ""
		if actionErr != nil {
			code = actionErr.Code
		}
		s.maybeAutoScreenshot(sessionID, actionErr != nil, true, code)
	}()
	record, ok := bodyObject(raw)
	if !ok {
		return nil, NewApiError(400, "INVALID_INPUT", `Request body must be a JSON object with a "_tag" or "type" field.`, nil)
	}
	kind := ""
	if typeString, ok := record["type"].(string); ok {
		kind = typeString
	} else if tagString, ok := record["_tag"].(string); ok {
		kind = tagString
	}
	wantsSettle, _ := record["settle"].(bool)
	var settleQuietMs *int
	if value, ok := numberValue(record["settleQuietMs"]); ok {
		ms := int(value)
		settleQuietMs = &ms
	}
	var settleTimeoutMs *int
	if value, ok := numberValue(record["settleTimeoutMs"]); ok {
		ms := int(value)
		settleTimeoutMs = &ms
	}
	_, hasTagString := record["_tag"].(string)
	_, hasTypeString := record["type"].(string)
	isNormalizedTag := hasTagString && !hasTypeString

	getRunning := func() (*Session, *ApiError) {
		return s.getRunningSession(sessionID)
	}
	captureBeforeForSettle := func(session *Session) ([]AxElement, *ApiError) {
		if !wantsSettle {
			return []AxElement{}, nil
		}
		snapshot, err := s.axTreeHub.CaptureSnapshotOrCached(axTargetForSession(session))
		if err != nil {
			return nil, NewApiError(502, "SNAPSHOT_FAILED", err.Error(), nil)
		}
		return snapshot.Elements, nil
	}
	finalizeMaybeSettled := func(session *Session, payload map[string]any, beforeElements []AxElement) (map[string]any, *ApiError) {
		if !wantsSettle {
			return payload, nil
		}
		target := axTargetForSession(session)
		options := SettleSnapshotOptions{BeforeElements: beforeElements}
		if settleQuietMs != nil {
			options.QuietMs = *settleQuietMs
		}
		if settleTimeoutMs != nil {
			options.TimeoutMs = *settleTimeoutMs
		}
		settled, err := s.axTreeHub.SettleSnapshot(session.ID, &target, options)
		if err != nil {
			return nil, NewApiError(502, "SNAPSHOT_FAILED", err.Error(), nil)
		}
		changed := len(settled.Diff.Added) > 0 || len(settled.Diff.Removed) > 0 || len(settled.Diff.Changed) > 0
		payload["ok"] = true
		payload["diff"] = settled.Diff
		payload["elements"] = settled.Snapshot.Elements
		payload["settled"] = settled.Settled
		payload["changed"] = changed
		return payload, nil
	}
	resolveTargetPoint := func(session *Session, rawRef any, hasRef bool, rawSelector any, hasSelector bool, actionName string) (resolvedPoint, *ApiError) {
		if hasSelector {
			selector, ok := rawSelector.(string)
			if !ok || strings.TrimSpace(selector) == "" {
				return resolvedPoint{}, NewApiError(400, "INVALID_INPUT", fmt.Sprintf(`%s requires a non-empty string "selector".`, actionName), nil)
			}
			selector = strings.TrimSpace(selector)
			if strings.HasPrefix(selector, "@") {
				resolved := s.axTreeHub.ResolveRef(session.ID, selector)
				if resolved == nil {
					closest := s.axTreeHub.ClosestElements(session.ID, selector, 3)
					return resolvedPoint{}, refNotFoundError(session.ID, selector, closest)
				}
				return toResolvedPoint(resolved), nil
			}
			var resolved *ResolvedRefPoint
			resolveOpts := MatchSelectorOptions{ActionHint: actionName}
			if s.axTreeHub.HasFreshSnapshot(session.ID) {
				resolved = s.axTreeHub.ResolveSelector(session.ID, selector, resolveOpts)
			}
			if resolved == nil {
				if _, err := s.axTreeHub.CaptureSnapshot(axTargetForSession(session)); err != nil {
					return resolvedPoint{}, NewApiError(502, "SNAPSHOT_FAILED", err.Error(), nil)
				}
				resolved = s.axTreeHub.ResolveSelector(session.ID, selector, resolveOpts)
			}
			if resolved == nil {
				closest := s.axTreeHub.ClosestElements(session.ID, selector, 3)
				return resolvedPoint{}, selectorNotFoundError(selector, closest)
			}
			return toResolvedPoint(resolved), nil
		}
		refString, ok := rawRef.(string)
		if !hasRef || !ok || strings.TrimSpace(refString) == "" {
			return resolvedPoint{}, NewApiError(400, "INVALID_INPUT", fmt.Sprintf(`%s requires a non-empty string "ref" or "selector".`, actionName), nil)
		}
		ref := strings.TrimSpace(refString)
		resolved := s.axTreeHub.ResolveRef(session.ID, ref)
		if resolved == nil {
			closest := s.axTreeHub.ClosestElements(session.ID, ref, 3)
			return resolvedPoint{}, refNotFoundError(session.ID, ref, closest)
		}
		return toResolvedPoint(resolved), nil
	}
	normalizeCoordPoint := func(x, y float64, forceNormalized bool, spaceW, spaceH, pixelW, pixelH int) (float64, float64, int, int) {
		if forceNormalized || (x <= 1 && y <= 1) {
			nx := clamp01(x)
			ny := clamp01(y)
			return nx, ny, int(math.Round(nx * float64(spaceW))), int(math.Round(ny * float64(spaceH)))
		}
		if x <= float64(spaceW) && y <= float64(spaceH) {
			return clamp01(x / math.Max(1, float64(spaceW))), clamp01(y / math.Max(1, float64(spaceH))), int(math.Round(x)), int(math.Round(y))
		}
		if x <= float64(pixelW) && y <= float64(pixelH) {
			return clamp01(x / math.Max(1, float64(pixelW))), clamp01(y / math.Max(1, float64(pixelH))), int(math.Round(x)), int(math.Round(y))
		}
		return clamp01(x / math.Max(1, float64(spaceW))), clamp01(y / math.Max(1, float64(spaceH))), int(math.Round(x)), int(math.Round(y))
	}
	normalizeSwipeCoords := func(x1, y1, x2, y2 float64, forceNormalized bool, spaceW, spaceH, pixelW, pixelH int) (float64, float64, float64, float64, int, int, int, int) {
		if forceNormalized || (x1 <= 1 && y1 <= 1 && x2 <= 1 && y2 <= 1) {
			nx1, ny1 := clamp01(x1), clamp01(y1)
			nx2, ny2 := clamp01(x2), clamp01(y2)
			return nx1, ny1, nx2, ny2,
				int(math.Round(nx1 * float64(spaceW))), int(math.Round(ny1 * float64(spaceH))),
				int(math.Round(nx2 * float64(spaceW))), int(math.Round(ny2 * float64(spaceH)))
		}
		maxX := math.Max(x1, x2)
		maxY := math.Max(y1, y2)
		denomW := float64(spaceW)
		denomH := float64(spaceH)
		if !(maxX <= float64(spaceW) && maxY <= float64(spaceH)) && (maxX <= float64(pixelW) && maxY <= float64(pixelH)) {
			denomW = float64(pixelW)
			denomH = float64(pixelH)
		}
		if denomW <= 0 {
			denomW = 1
		}
		if denomH <= 0 {
			denomH = 1
		}
		return clamp01(x1 / denomW), clamp01(y1 / denomH), clamp01(x2 / denomW), clamp01(y2 / denomH),
			int(math.Round(x1)), int(math.Round(y1)), int(math.Round(x2)), int(math.Round(y2))
	}
	getSpace := func(session *Session) (int, int, int, int) {
		target := axTargetForSession(session)
		w, h, ok := s.axTreeHub.GetCachedSpace(session.ID)
		if !ok {
			w, h = LogicalScreenForTarget(target)
		}
		pw, ph := parseVideoResolution(session.Device.Resolution, session.Platform)
		return w, h, pw, ph
	}

	_, hasRef := record["ref"]
	_, hasSelector := record["selector"]
	isTargetTap := kind == "tap" && (hasRef || hasSelector)
	isCoordTap := kind == "tap" && !isTargetTap
	isFill := kind == "fill"
	isScroll := kind == "scroll"
	isLongPress := kind == "longpress"
	isSwipe := kind == "swipe"
	isText := kind == "text" || kind == "type"
	isButton := kind == "button"
	isKey := kind == "key"

	if isTargetTap || isFill {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		fillText := ""
		explicitClear := false
		if isFill {
			value, ok := record["text"].(string)
			if !ok {
				return nil, NewApiError(400, "INVALID_INPUT", `fill requires string "text".`, nil)
			}
			fillText = value
			explicitClear, _ = record["clear"].(bool)
		}
		beforeElements := []AxElement{}
		isNonRefSelector := hasSelector
		if rawSelector, ok := record["selector"].(string); ok && strings.HasPrefix(strings.TrimSpace(rawSelector), "@") {
			isNonRefSelector = false
		}
		if wantsSettle && isNonRefSelector {
			captured, capErr := captureBeforeForSettle(session)
			if capErr != nil {
				return nil, capErr
			}
			beforeElements = captured
		}
		resolved, resolveErr := resolveTargetPoint(session, record["ref"], hasRef, record["selector"], hasSelector, kind)
		if resolveErr != nil {
			return nil, resolveErr
		}
		if wantsSettle && !isNonRefSelector {
			captured, capErr := captureBeforeForSettle(session)
			if capErr != nil {
				return nil, capErr
			}
			beforeElements = captured
		}
		target := inputTargetForSession(session)
		text := ""
		if isFill {
			text = fillText
		}
		targetRole, targetID := "", ""
		if resolved.Element != nil {
			targetRole = resolved.Element.Role
			targetID = resolved.Element.Identifier
		}
		redact := isFill && shouldRedactInput(text, explicitRedactFlag(record), targetRole, resolved.Label, targetID, resolved.Value)
		preview := formatInputPreview(text, redact)
		geomText := text
		if redact {
			geomText = RedactedMask
		}
		detail := ""
		if isFill {
			detail = fmt.Sprintf(`fill %s "%s"`, resolved.Ref, preview)
		} else {
			detail = fmt.Sprintf("tap %s (%d, %d)", resolved.Ref, resolved.AbsX, resolved.AbsY)
		}
		tapStart := nowMillis()
		okTap := s.nativeInputHub.TapNormalized(target, resolved.X, resolved.Y)
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		shouldClear := false
		if okTap && isFill {
			settleMs := ResolveFillFocusSettleMs()
			if settleMs > 0 && session.Platform != "android" {
				sleepMillis(settleMs)
			}
			shouldClear = fillTargetShouldClear(resolved.Value, explicitClear)
			okTap = s.nativeInputHub.FillFocusedNormalizedAtWithClear(target, resolved.X, resolved.Y, text, shouldClear)
		}
		durationMs := nowMillis() - tapStart
		geomKind := "tap"
		if isFill {
			geomKind = "fill"
		}
		geometry := InteractionGeometry{
			Kind:       geomKind,
			X:          floatPointer(resolved.X),
			Y:          floatPointer(resolved.Y),
			Rect:       &resolved.Rect,
			Ref:        resolved.Ref,
			Label:      resolved.Label,
			DurationMs: int64Pointer(durationMs),
		}
		if isFill {
			geometry.Text = geomText
		}
		activityKind := "tap"
		command := "tap"
		args := fmt.Sprintf("%d, %d", resolved.AbsX, resolved.AbsY)
		if isFill {
			activityKind = "fill"
			command = "fill"
			args = preview
		}
		if !okTap {
			message := fmt.Sprintf("Native %s input failed for %s on %s.", kind, resolved.Ref, session.Platform)
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       activityKind,
				Command:    command,
				Ref:        resolved.Ref,
				Args:       args,
				Detail:     detail,
				Status:     "failed",
				DurationMs: int64Pointer(durationMs),
				Error:      message,
				Geometry:   &geometry,
				At:         int64Pointer(tapStart),
			})
			return nil, NewApiError(502, "INPUT_FAILED", message, map[string]any{"inputType": kind, "ref": resolved.Ref})
		}
		if isFill && !isUnderTestEnv() && session.Platform != "android" {
			sleepMillis(180)
		}
		event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       activityKind,
			Command:    command,
			Ref:        resolved.Ref,
			Args:       args,
			Detail:     detail,
			Status:     "ok",
			DurationMs: int64Pointer(durationMs),
			Geometry:   &geometry,
			At:         int64Pointer(tapStart),
		})
		if recErr != nil {
			return nil, recErr
		}
		payload := map[string]any{"ok": true, "sessionId": session.ID, "event": event}
		result, finalErr := finalizeMaybeSettled(session, payload, beforeElements)
		if finalErr != nil {
			return nil, finalErr
		}
		if isFill {
			elements, haveElements := result["elements"].([]AxElement)
			if !haveElements {
				snapshot, snapErr := s.axTreeHub.CaptureSnapshot(axTargetForSession(session))
				if snapErr == nil {
					elements = snapshot.Elements
					haveElements = true
				}
				s.axTreeHub.InvalidateSnapshotCache(session.ID)
			}
			verified, warning := verifyFillSnapshot(elements, resolved, text, haveElements)
			if !verified && session.Platform == "android" {
				// On Android, tapping a fake/collapsed search bar (e.g. Chrome's
				// NTP box) can animate focus to a moved EditText whose bounds no
				// longer contain the pre-tap coordinates. Wait briefly for focus
				// to settle, then retry once directly on the currently focused
				// EditText and re-verify.
				if !isUnderTestEnv() {
					sleepMillis(250)
				}
				if s.nativeInputHub.FillFocusedNormalizedWithClear(target, text, shouldClear) {
					s.axTreeHub.InvalidateSnapshotCache(session.ID)
					if !isUnderTestEnv() {
						sleepMillis(200)
					}
					if retrySnap, retryErr := s.axTreeHub.CaptureSnapshot(axTargetForSession(session)); retryErr == nil {
						elements = retrySnap.Elements
						haveElements = true
						verified, warning = verifyFillSnapshot(elements, resolved, text, haveElements)
						if _, hasElems := result["elements"]; hasElems {
							result["elements"] = retrySnap.Elements
						}
					}
					s.axTreeHub.InvalidateSnapshotCache(session.ID)
				}
			}
			result["verified"] = verified
			if warning != "" {
				result["warning"] = warning
			}
		}
		return result, nil
	}

	if isCoordTap {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		x, okX := numberFromBody(record, "x")
		y, okY := numberFromBody(record, "y")
		if !okX || !okY {
			return nil, NewApiError(400, "INVALID_INPUT", `tap requires numeric "x" and "y".`, nil)
		}
		if isNormalizedTag && (x < 0 || x > 1 || y < 0 || y > 1) {
			return nil, NewApiError(400, "INVALID_INPUT", `tap requires normalized 0..1 "x" and "y".`, nil)
		}
		if x < 0 || y < 0 {
			return nil, NewApiError(400, "INVALID_INPUT", `tap requires non-negative numeric "x" and "y".`, nil)
		}
		spaceW, spaceH, pixelW, pixelH := getSpace(session)
		nx, ny, absX, absY := normalizeCoordPoint(x, y, isNormalizedTag, spaceW, spaceH, pixelW, pixelH)
		beforeElements, capErr := captureBeforeForSettle(session)
		if capErr != nil {
			return nil, capErr
		}
		target := inputTargetForSession(session)
		tapStart := nowMillis()
		okTap := s.nativeInputHub.TapNormalized(target, nx, ny)
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		durationMs := nowMillis() - tapStart
		argsText := fmt.Sprintf("%d, %d", absX, absY)
		detail := fmt.Sprintf("tap %d, %d", absX, absY)
		geometry := InteractionGeometry{Kind: "tap", X: floatPointer(nx), Y: floatPointer(ny), DurationMs: int64Pointer(durationMs)}
		if okTap {
			event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "tap",
				Command:    "tap",
				Args:       argsText,
				Detail:     detail,
				Status:     "ok",
				DurationMs: int64Pointer(durationMs),
				Geometry:   &geometry,
				At:         int64Pointer(tapStart),
			})
			if recErr != nil {
				return nil, recErr
			}
			return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": session.ID, "event": event}, beforeElements)
		}
		if session.Platform == "ios" {
			message := fmt.Sprintf("Native tap (%d, %d) failed on ios.", absX, absY)
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "tap",
				Command:    "tap",
				Args:       argsText,
				Detail:     detail,
				Status:     "failed",
				DurationMs: int64Pointer(durationMs),
				Error:      message,
				Geometry:   &geometry,
				At:         int64Pointer(tapStart),
			})
			return nil, NewApiError(502, "INPUT_FAILED", message, map[string]any{"inputType": "tap"})
		}
		fallback, fallbackErr := s.manager.SendInput(session.ID, record, inputActorArgs(record)...)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": fallback.SessionID, "event": fallback.Event}, beforeElements)
	}

	if isScroll {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		rawDirection := ""
		if directionString, ok := record["direction"].(string); ok {
			rawDirection = strings.ToLower(strings.TrimSpace(directionString))
		}
		if !IsScrollDirection(rawDirection) {
			return nil, NewApiError(400, "INVALID_INPUT", `scroll requires "direction" to be one of "up", "down", "left", "right", "top", "bottom", or "refresh".`, nil)
		}
		var amount *float64
		if rawAmount, exists := record["amount"]; exists && rawAmount != nil {
			value, ok := numberValue(rawAmount)
			if !ok || value < 0.1 || value > 1.0 {
				return nil, NewApiError(400, "INVALID_INPUT", `scroll "amount" must be a number between 0.1 and 1.0.`, nil)
			}
			amount = &value
		}
		beforeElements, capErr := captureBeforeForSettle(session)
		if capErr != nil {
			return nil, capErr
		}
		target := inputTargetForSession(session)
		startedAt := nowMillis()
		okScroll := false
		if amount != nil {
			okScroll = s.nativeInputHub.ScrollNormalized(target, rawDirection, *amount)
		} else {
			okScroll = s.nativeInputHub.ScrollNormalized(target, rawDirection)
		}
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		durationMs := nowMillis() - startedAt
		argsText := rawDirection
		if amount != nil {
			argsText = rawDirection + " " + formatGoNumber(*amount)
		}
		detail := "scroll " + argsText
		var swipes []NormalizedSwipeStep
		if amount != nil {
			swipes = ComputeScrollSwipes(rawDirection, *amount)
		} else {
			swipes = ComputeScrollSwipes(rawDirection)
		}
		geometry := InteractionGeometry{Kind: "scroll", Direction: rawDirection, DurationMs: int64Pointer(durationMs)}
		if len(swipes) > 0 {
			geometry.X = floatPointer(swipes[0].X1)
			geometry.Y = floatPointer(swipes[0].Y1)
			geometry.X2 = floatPointer(swipes[0].X2)
			geometry.Y2 = floatPointer(swipes[0].Y2)
		}
		if !okScroll {
			message := fmt.Sprintf("Native scroll (%s) failed on %s.", rawDirection, session.Platform)
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "swipe",
				Command:    "scroll",
				Args:       argsText,
				Detail:     detail,
				Status:     "failed",
				DurationMs: int64Pointer(durationMs),
				Error:      message,
				Geometry:   &geometry,
			})
			return nil, NewApiError(502, "INPUT_FAILED", message, map[string]any{"inputType": "scroll", "direction": rawDirection})
		}
		event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       "swipe",
			Command:    "scroll",
			Args:       argsText,
			Detail:     detail,
			Status:     "ok",
			DurationMs: int64Pointer(durationMs),
			Geometry:   &geometry,
		})
		if recErr != nil {
			return nil, recErr
		}
		return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": session.ID, "event": event}, beforeElements)
	}

	if isLongPress {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		durationParam := 800
		if rawDuration, exists := record["durationMs"]; exists && rawDuration != nil {
			value, ok := numberValue(rawDuration)
			if !ok || value <= 0 {
				return nil, NewApiError(400, "INVALID_INPUT", `longpress "durationMs" must be a positive finite number.`, nil)
			}
			durationParam = int(math.Min(30000, math.Max(50, math.Round(value))))
		}
		hasRefOrSelector := hasRef || hasSelector
		nx, ny := 0.0, 0.0
		absX, absY := 0, 0
		resolvedRef := ""
		resolvedLabel := ""
		var resolvedRect *NormalizedRect
		beforeElements := []AxElement{}
		if hasRefOrSelector {
			isNonRefSelector := hasSelector
			if rawSelector, ok := record["selector"].(string); ok && strings.HasPrefix(strings.TrimSpace(rawSelector), "@") {
				isNonRefSelector = false
			}
			if wantsSettle && isNonRefSelector {
				captured, capErr := captureBeforeForSettle(session)
				if capErr != nil {
					return nil, capErr
				}
				beforeElements = captured
			}
			resolved, resolveErr := resolveTargetPoint(session, record["ref"], hasRef, record["selector"], hasSelector, "longpress")
			if resolveErr != nil {
				return nil, resolveErr
			}
			if wantsSettle && !isNonRefSelector {
				captured, capErr := captureBeforeForSettle(session)
				if capErr != nil {
					return nil, capErr
				}
				beforeElements = captured
			}
			nx, ny = resolved.X, resolved.Y
			absX, absY = resolved.AbsX, resolved.AbsY
			resolvedRef = resolved.Ref
			resolvedLabel = resolved.Label
			rectCopy := resolved.Rect
			resolvedRect = &rectCopy
		} else {
			x, okX := numberFromBody(record, "x")
			y, okY := numberFromBody(record, "y")
			if !okX || !okY || x < 0 || y < 0 {
				return nil, NewApiError(400, "INVALID_INPUT", `longpress requires "ref", "selector", or non-negative numeric "x" and "y".`, nil)
			}
			spaceW, spaceH, pixelW, pixelH := getSpace(session)
			nx, ny, absX, absY = normalizeCoordPoint(x, y, false, spaceW, spaceH, pixelW, pixelH)
			captured, capErr := captureBeforeForSettle(session)
			if capErr != nil {
				return nil, capErr
			}
			beforeElements = captured
		}
		target := inputTargetForSession(session)
		startedAt := nowMillis()
		okLong := s.nativeInputHub.LongPressNormalized(target, nx, ny, durationParam)
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		elapsedMs := nowMillis() - startedAt
		detail := fmt.Sprintf("longpress %d, %d (%dms)", absX, absY, durationParam)
		argsText := fmt.Sprintf("%d, %d %dms", absX, absY, durationParam)
		if resolvedRef != "" {
			detail = fmt.Sprintf("longpress %s (%dms)", resolvedRef, durationParam)
			argsText = fmt.Sprintf("%s %dms", resolvedRef, durationParam)
		}
		geometry := InteractionGeometry{
			Kind:       "longpress",
			X:          floatPointer(nx),
			Y:          floatPointer(ny),
			Rect:       resolvedRect,
			Ref:        resolvedRef,
			Label:      resolvedLabel,
			DurationMs: int64Pointer(elapsedMs),
		}
		if !okLong {
			message := fmt.Sprintf("Native longpress failed on %s.", session.Platform)
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "press",
				Command:    "longpress",
				Ref:        resolvedRef,
				Args:       argsText,
				Detail:     detail,
				Status:     "failed",
				DurationMs: int64Pointer(elapsedMs),
				Error:      message,
				Geometry:   &geometry,
			})
			details := map[string]any{"inputType": "longpress"}
			if resolvedRef != "" {
				details["ref"] = resolvedRef
			}
			return nil, NewApiError(502, "INPUT_FAILED", message, details)
		}
		event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
			Kind:       "press",
			Command:    "longpress",
			Ref:        resolvedRef,
			Args:       argsText,
			Detail:     detail,
			Status:     "ok",
			DurationMs: int64Pointer(elapsedMs),
			Geometry:   &geometry,
		})
		if recErr != nil {
			return nil, recErr
		}
		return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": session.ID, "event": event}, beforeElements)
	}

	if isSwipe {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		x1, ok1 := numberFromBodyDefault(record, "x1", "fromX")
		y1, ok2 := numberFromBodyDefault(record, "y1", "fromY")
		x2, ok3 := numberFromBodyDefault(record, "x2", "toX")
		y2, ok4 := numberFromBodyDefault(record, "y2", "toY")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil, NewApiError(400, "INVALID_INPUT", `swipe requires numeric "x1", "y1", "x2", "y2" (or fromX/fromY/toX/toY).`, nil)
		}
		if isNormalizedTag && (x1 < 0 || x1 > 1 || y1 < 0 || y1 > 1 || x2 < 0 || x2 > 1 || y2 < 0 || y2 > 1) {
			return nil, NewApiError(400, "INVALID_INPUT", "swipe requires normalized 0..1 coordinates.", nil)
		}
		if x1 < 0 || y1 < 0 || x2 < 0 || y2 < 0 {
			return nil, NewApiError(400, "INVALID_INPUT", "swipe requires non-negative numeric coordinates.", nil)
		}
		var durationMs *int
		if rawDuration, exists := record["durationMs"]; exists && rawDuration != nil {
			value, ok := numberValue(rawDuration)
			if !ok || value < 0 {
				return nil, NewApiError(400, "INVALID_INPUT", `swipe "durationMs" must be a non-negative finite number.`, nil)
			}
			ms := int(math.Round(value))
			durationMs = &ms
		} else if rawDuration, exists := record["duration"]; exists && rawDuration != nil {
			value, ok := numberValue(rawDuration)
			if !ok || value < 0 {
				return nil, NewApiError(400, "INVALID_INPUT", `swipe "durationMs" must be a non-negative finite number.`, nil)
			}
			ms := int(math.Round(value))
			durationMs = &ms
		}
		spaceW, spaceH, pixelW, pixelH := getSpace(session)
		nx1, ny1, nx2, ny2, ax1, ay1, ax2, ay2 := normalizeSwipeCoords(x1, y1, x2, y2, isNormalizedTag, spaceW, spaceH, pixelW, pixelH)
		beforeElements, capErr := captureBeforeForSettle(session)
		if capErr != nil {
			return nil, capErr
		}
		target := inputTargetForSession(session)
		startedAt := nowMillis()
		okSwipe := false
		if durationMs != nil {
			okSwipe = s.nativeInputHub.SwipeNormalized(target, nx1, ny1, nx2, ny2, *durationMs)
		} else {
			okSwipe = s.nativeInputHub.SwipeNormalized(target, nx1, ny1, nx2, ny2)
		}
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		elapsedMs := nowMillis() - startedAt
		argsText := fmt.Sprintf("%d, %d → %d, %d", ax1, ay1, ax2, ay2)
		detail := fmt.Sprintf("swipe %d,%d -> %d,%d", ax1, ay1, ax2, ay2)
		swipeDuration := elapsedMs
		if durationMs != nil {
			swipeDuration = int64(*durationMs)
		}
		geometry := InteractionGeometry{
			Kind:       "swipe",
			X:          floatPointer(nx1),
			Y:          floatPointer(ny1),
			X2:         floatPointer(nx2),
			Y2:         floatPointer(ny2),
			Direction:  directionBetween(nx1, ny1, nx2, ny2),
			DurationMs: int64Pointer(swipeDuration),
		}
		if okSwipe {
			event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "swipe",
				Command:    "swipe",
				Args:       argsText,
				Detail:     detail,
				Status:     "ok",
				DurationMs: int64Pointer(elapsedMs),
				Geometry:   &geometry,
			})
			if recErr != nil {
				return nil, recErr
			}
			return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": session.ID, "event": event}, beforeElements)
		}
		if session.Platform == "ios" {
			message := fmt.Sprintf("Native swipe (%s) failed on ios.", detail)
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "swipe",
				Command:    "swipe",
				Args:       argsText,
				Detail:     detail,
				Status:     "failed",
				DurationMs: int64Pointer(elapsedMs),
				Error:      message,
				Geometry:   &geometry,
			})
			return nil, NewApiError(502, "INPUT_FAILED", message, map[string]any{"inputType": "swipe"})
		}
		fallback, fallbackErr := s.manager.SendInput(session.ID, record, inputActorArgs(record)...)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": fallback.SessionID, "event": fallback.Event}, beforeElements)
	}

	if isText {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		textRaw, ok := record["text"].(string)
		if !ok {
			return nil, NewApiError(400, "INVALID_INPUT", `text requires string "text".`, nil)
		}
		text := textRaw
		redact := shouldRedactInput(text, explicitRedactFlag(record), "", "", "", "")
		preview := formatInputPreview(text, redact)
		geomText := text
		if redact {
			geomText = RedactedMask
		}
		detail := fmt.Sprintf(`type "%s"`, preview)
		beforeElements, capErr := captureBeforeForSettle(session)
		if capErr != nil {
			return nil, capErr
		}
		target := inputTargetForSession(session)
		startedAt := nowMillis()
		okType := s.nativeInputHub.TypeText(target, text)
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		durationMs := nowMillis() - startedAt
		geometry := InteractionGeometry{Kind: "type", Text: geomText, DurationMs: int64Pointer(durationMs)}
		if okType {
			event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "type",
				Command:    "type",
				Detail:     detail,
				Status:     "ok",
				DurationMs: int64Pointer(durationMs),
				Geometry:   &geometry,
			})
			if recErr != nil {
				return nil, recErr
			}
			return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": session.ID, "event": event}, beforeElements)
		}
		if session.Platform == "ios" {
			message := "Native text input failed on ios."
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "type",
				Command:    "type",
				Detail:     detail,
				Status:     "failed",
				DurationMs: int64Pointer(durationMs),
				Error:      message,
				Geometry:   &geometry,
			})
			return nil, NewApiError(502, "INPUT_FAILED", message, map[string]any{"inputType": "text"})
		}
		normalizedBody := record
		if kind == "type" {
			copyBody := map[string]any{}
			for k, v := range record {
				copyBody[k] = v
			}
			copyBody["type"] = "text"
			normalizedBody = copyBody
		}
		fallback, fallbackErr := s.manager.SendInput(session.ID, normalizedBody, inputActorArgs(record)...)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": fallback.SessionID, "event": fallback.Event}, beforeElements)
	}

	if isButton {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		button, _ := record["button"].(string)
		isNativeButton := button == "home" || button == "back" || button == "app_switcher" || button == "lock" || button == "unlock"
		if !isNativeButton && button != "rotate" {
			return nil, NewApiError(400, "INVALID_INPUT", `button must be "home", "back", "app_switcher", "lock", "unlock", or "rotate".`, nil)
		}
		beforeElements, capErr := captureBeforeForSettle(session)
		if capErr != nil {
			return nil, capErr
		}
		target := inputTargetForSession(session)
		detail := "button " + button
		if isNativeButton {
			startedAt := nowMillis()
			okButton := s.nativeInputHub.SendButton(target, button)
			s.axTreeHub.InvalidateSnapshotCache(session.ID)
			durationMs := nowMillis() - startedAt
			if okButton {
				if button == "home" {
					if session.Platform == "ios" {
						s.manager.SetForegroundApp(session.ID, "com.apple.springboard")
					} else {
						s.manager.SetForegroundApp(session.ID, "")
					}
				}
				geometry := InteractionGeometry{Kind: "button", Label: button, DurationMs: int64Pointer(durationMs)}
				event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
					Kind:       "press",
					Command:    "button",
					Args:       button,
					Detail:     detail,
					Status:     "ok",
					DurationMs: int64Pointer(durationMs),
					Geometry:   &geometry,
				})
				if recErr != nil {
					return nil, recErr
				}
				return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": session.ID, "event": event}, beforeElements)
			}
			if session.Platform == "ios" {
				message := fmt.Sprintf("Native button (%s) failed on ios.", button)
				geometry := InteractionGeometry{Kind: "button", Label: button, DurationMs: int64Pointer(durationMs)}
				_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
					Kind:       "press",
					Command:    "button",
					Args:       button,
					Detail:     detail,
					Status:     "failed",
					DurationMs: int64Pointer(durationMs),
					Error:      message,
					Geometry:   &geometry,
				})
				return nil, NewApiError(502, "INPUT_FAILED", message, map[string]any{"inputType": "button", "button": button})
			}
		}
		fallback, fallbackErr := s.manager.SendInput(session.ID, record, inputActorArgs(record)...)
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": fallback.SessionID, "event": fallback.Event}, beforeElements)
	}

	if isKey {
		session, err := getRunning()
		if err != nil {
			return nil, err
		}
		keyRaw, ok := record["key"].(string)
		if !ok || strings.TrimSpace(keyRaw) == "" {
			return nil, NewApiError(400, "INVALID_INPUT", `key requires a non-empty string "key".`, nil)
		}
		key := strings.TrimSpace(keyRaw)
		modifiers := []string{}
		if rawList, ok := record["modifiers"].([]any); ok {
			for _, item := range rawList {
				if s, ok := item.(string); ok {
					modifiers = append(modifiers, s)
				}
			}
		}
		suffix := ""
		if len(modifiers) > 0 {
			suffix = " (" + strings.Join(modifiers, "+") + ")"
		}
		argsText := key + suffix
		detail := "key " + argsText
		beforeElements, capErr := captureBeforeForSettle(session)
		if capErr != nil {
			return nil, capErr
		}
		target := inputTargetForSession(session)
		startedAt := nowMillis()
		okKey := s.nativeInputHub.SendKey(target, key, modifiers...)
		s.axTreeHub.InvalidateSnapshotCache(session.ID)
		durationMs := nowMillis() - startedAt
		keyGeometry := InteractionGeometry{Kind: "button", Label: "key " + argsText, DurationMs: int64Pointer(durationMs)}
		if okKey {
			event, recErr := s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "press",
				Command:    "press",
				Args:       argsText,
				Detail:     detail,
				Status:     "ok",
				DurationMs: int64Pointer(durationMs),
				Geometry:   &keyGeometry,
			})
			if recErr != nil {
				return nil, recErr
			}
			return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": session.ID, "event": event}, beforeElements)
		}
		if session.Platform == "ios" {
			message := fmt.Sprintf("Native key (%s) failed on ios.", argsText)
			_, _ = s.manager.RecordActivity(session.ID, RecordActivityDraft{
				Kind:       "press",
				Command:    "press",
				Args:       argsText,
				Detail:     detail,
				Status:     "failed",
				DurationMs: int64Pointer(durationMs),
				Error:      message,
				Geometry:   &keyGeometry,
			})
			return nil, NewApiError(502, "INPUT_FAILED", message, map[string]any{"inputType": "key", "key": key})
		}
		fallback, fallbackErr := s.manager.SendInput(session.ID, record, inputActorArgs(record)...)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		return finalizeMaybeSettled(session, map[string]any{"ok": true, "sessionId": fallback.SessionID, "event": fallback.Event}, beforeElements)
	}

	return nil, NewApiError(400, "INVALID_INPUT", `Input "_tag"/"type" must be one of "tap", "fill", "scroll", "longpress", "swipe", "text", "type", "key", "button".`, nil)
}

func (s *daemonServer) executeBatchAction(session *Session, raw any) (map[string]any, *ApiError) {
	body, ok := bodyObject(raw)
	if !ok {
		return nil, NewApiError(400, "INVALID_REQUEST", `batch requires a JSON object with an "actions" array.`, nil)
	}
	rawActions, ok := body["actions"].([]any)
	if !ok || len(rawActions) == 0 {
		return nil, NewApiError(400, "INVALID_REQUEST", `batch "actions" must be a non-empty array.`, nil)
	}
	if len(rawActions) > 100 {
		return nil, NewApiError(400, "INVALID_REQUEST", `batch supports at most 100 actions per request.`, nil)
	}
	stopOnError := true
	if rawStop, exists := body["stopOnError"]; exists && rawStop != nil {
		value, ok := rawStop.(bool)
		if !ok {
			return nil, NewApiError(400, "INVALID_REQUEST", `batch "stopOnError" must be a boolean when provided.`, nil)
		}
		stopOnError = value
	}
	snapshotOnError := true
	if rawSnapshot, exists := body["snapshotOnError"]; exists && rawSnapshot != nil {
		if value, ok := rawSnapshot.(bool); ok {
			snapshotOnError = value
		}
	}
	batchStart := nowMillis()
	results := []map[string]any{}
	stoppedAt := -1
	var errorSnapshot map[string]any
	captureErrorSnapshot := func() {
		if !snapshotOnError || errorSnapshot != nil {
			return
		}
		snapshotResult, err := s.executeSnapshotAction(session, false)
		if err != nil {
			return
		}
		elements, _ := snapshotResult["elements"].([]AxElement)
		summary := fmt.Sprintf("%d element", len(elements))
		if len(elements) != 1 {
			summary = fmt.Sprintf("%d elements", len(elements))
		}
		snapshotCopy := map[string]any{}
		for k, v := range snapshotResult {
			snapshotCopy[k] = v
		}
		snapshotCopy["summary"] = summary
		errorSnapshot = snapshotCopy
	}
	for index, rawAction := range rawActions {
		stepStart := nowMillis()
		action, ok := rawAction.(map[string]any)
		if !ok {
			results = append(results, map[string]any{
				"index":     index,
				"type":      "unknown",
				"ok":        false,
				"elapsedMs": nowMillis() - stepStart,
				"code":      "INVALID_ACTION",
				"error":     "Each batch action must be a JSON object.",
			})
			if stopOnError {
				stoppedAt = index
				captureErrorSnapshot()
				break
			}
			continue
		}
		rawType := ""
		if value, ok := action["type"].(string); ok {
			rawType = strings.ToLower(strings.TrimSpace(value))
		} else if value, ok := action["_tag"].(string); ok {
			rawType = strings.ToLower(strings.TrimSpace(value))
		}
		var stepResult map[string]any
		var stepErr *ApiError
		switch rawType {
		case "wait":
			stepResult, stepErr = s.executeWaitAction(session, action, true)
		case "snapshot":
			includeApp, _ := action["includeAppState"].(bool)
			stepResult, stepErr = s.executeSnapshotAction(session, includeApp)
		case "find":
			stepResult, stepErr = s.executeFindAction(session, action)
		case "diff":
			stepResult, stepErr = s.executeDiffAction(session)
		case "open":
			stepResult, stepErr = s.executeOpenAction(session.ID, action)
		case "screenshot":
			options := CaptureScreenshotOptions{}
			if rawWindow, exists := action["window"]; exists {
				if window, ok := rawWindow.(bool); ok {
					options.Window = window
				} else {
					stepErr = NewApiError(400, "INVALID_REQUEST", `batch screenshot "window" must be a boolean.`, nil)
					break
				}
			}
			shot, err := s.manager.CaptureScreenshotWithOptions(session.ID, options)
			if err != nil {
				stepErr = err
			} else {
				stepResult = map[string]any{"ok": true, "screenshot": shot}
			}
		case "home", "back":
			copyAction := map[string]any{}
			for k, v := range action {
				if k == "_tag" {
					continue
				}
				copyAction[k] = v
			}
			copyAction["type"] = "button"
			copyAction["button"] = rawType
			stepResult, stepErr = s.executeInputAction(session.ID, copyAction)
		case "tap", "fill", "scroll", "longpress", "swipe", "text", "type", "key", "button":
			stepResult, stepErr = s.executeInputAction(session.ID, action)
		default:
			typeLabel := rawType
			if typeLabel == "" {
				typeLabel = "(missing)"
			}
			stepErr = NewApiError(400, "INVALID_ACTION", fmt.Sprintf(`Unsupported batch action type "%s".`, typeLabel), nil)
		}
		stepElapsed := nowMillis() - stepStart
		if stepErr == nil && stepResult != nil {
			merged := map[string]any{}
			for k, v := range stepResult {
				merged[k] = v
			}
			merged["index"] = index
			merged["type"] = rawType
			merged["ok"] = true
			merged["elapsedMs"] = stepElapsed
			results = append(results, merged)
		} else {
			errorCode := "UNKNOWN"
			errorMessage := ""
			if stepErr != nil {
				errorCode = stepErr.Code
				errorMessage = stepErr.Message
			}
			typeLabel := rawType
			if typeLabel == "" {
				typeLabel = "unknown"
			}
			results = append(results, map[string]any{
				"index":     index,
				"type":      typeLabel,
				"ok":        false,
				"elapsedMs": stepElapsed,
				"code":      errorCode,
				"error":     errorMessage,
			})
			if stopOnError {
				stoppedAt = index
				captureErrorSnapshot()
				break
			}
		}
	}
	allOK := len(results) == len(rawActions)
	for _, item := range results {
		if ok, _ := item["ok"].(bool); !ok {
			allOK = false
			break
		}
	}
	response := map[string]any{
		"ok":        allOK,
		"results":   results,
		"elapsedMs": nowMillis() - batchStart,
	}
	if stoppedAt >= 0 {
		value := stoppedAt
		response["stoppedAt"] = value
	}
	if errorSnapshot != nil {
		response["errorSnapshot"] = errorSnapshot
	}
	return response, nil
}

// inputActorArgs reads who sent an HTTP input. The viewer's fallback path (used
// when its WebSocket isn't connected yet) sets `actor: "human"` plus an optional
// `clientLabel` / `clientId`; everything else (CLI, MCP, API) is an agent.
func inputActorArgs(body map[string]any) []string {
	if actor, _ := body["actor"].(string); actor == "human" {
		label, _ := body["clientLabel"].(string)
		id, _ := body["clientId"].(string)
		return []string{"human", strings.TrimSpace(label), strings.TrimSpace(id)}
	}
	return []string{"agent"}
}
