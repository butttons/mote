package daemon

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// AddMark records a named clip bookmark (kind: "mark") on the session's active
// recording and activity timeline.
func (s *SessionManager) AddMark(sessionID, label, actor string) (RecordingMarker, *ApiError) {
	label = strings.TrimSpace(label)
	if label == "" {
		return RecordingMarker{}, NewApiError(400, "INVALID_REQUEST", `"label" is required and must be non-empty.`, nil)
	}
	if actor == "" {
		actor = "agent"
	}

	s.mu.Lock()
	record := s.records[sessionID]
	if record == nil {
		s.mu.Unlock()
		return RecordingMarker{}, NewApiError(404, "SESSION_NOT_FOUND", fmt.Sprintf("Session %s not found.", sessionID), nil)
	}
	active := s.activeRecordings[sessionID]
	s.mu.Unlock()

	if active == nil {
		_, _ = s.RecordActivity(sessionID, RecordActivityDraft{
			Kind:   "mark",
			Detail: label,
			Status: "ok",
			Actor:  actor,
		})
		return RecordingMarker{
			Kind:  "mark",
			Label: label,
			OK:    true,
			Actor: actor,
		}, nil
	}

	active.mu.Lock()
	if active.finalized {
		active.mu.Unlock()
		return RecordingMarker{}, NewApiError(409, "RECORDING_FINALIZED", "Recording has already been finalized.", nil)
	}
	origin := active.RecordedAtMs
	if active.firstFrameAtMs != nil {
		origin = *active.firstFrameAtMs
	}
	atMs := active.nowMs()
	active.mu.Unlock()

	var t float64
	if atMs-origin > 0 {
		t = math.Round(float64(atMs-origin)) / 1000.0
	}
	// RecordActivity appends the marker to the active recording once and writes
	// markers.json/meta.json; do not append a second copy here.
	_, _ = s.RecordActivity(sessionID, RecordActivityDraft{
		At:     &atMs,
		Kind:   "mark",
		Detail: label,
		Status: "ok",
		Actor:  actor,
	})
	return RecordingMarker{
		T:     t,
		Kind:  "mark",
		Label: label,
		OK:    true,
		Actor: actor,
	}, nil
}

// ResolveMarkTimestamp looks up a "@<label>" bookmark reference in markers.
// Exact match takes priority; falls back to case-insensitive match.
func ResolveMarkTimestamp(markers []RecordingMarker, ref string) (float64, *ApiError) {
	label := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(ref), "@"))
	if label == "" {
		return 0, NewApiError(400, "INVALID_REQUEST", fmt.Sprintf("invalid mark reference %q", ref), nil)
	}
	available := []string{}
	var ciMatch *float64
	for _, m := range markers {
		if m.Kind != "mark" {
			continue
		}
		if m.Label != "" {
			available = append(available, m.Label)
		}
		if m.Label == label {
			return m.T, nil
		}
		if ciMatch == nil && strings.EqualFold(m.Label, label) {
			t := m.T
			ciMatch = &t
		}
	}
	if ciMatch != nil {
		return *ciMatch, nil
	}
	sort.Strings(available)
	if len(available) == 0 {
		return 0, NewApiError(400, "MARK_NOT_FOUND", fmt.Sprintf("mark %q not found (no marks recorded in this session)", label), nil)
	}
	return 0, NewApiError(400, "MARK_NOT_FOUND", fmt.Sprintf("mark %q not found (available marks: %s)", label, strings.Join(available, ", ")), nil)
}
