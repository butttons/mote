package daemon

import (
	"net/url"
	"strconv"
	"strings"
)

// Walker caps of the native AX readers. When a snapshot reaches the cap the
// tree was probably cut off, so clients are told via "truncated".
const (
	iosAxNodeCap     = 2500
	androidAxNodeCap = 4000
)

// SnapshotQuery narrows a snapshot to the elements a caller asked for, so an
// agent can read "just the buttons" instead of the whole tree. Refs stay valid
// because filtering happens after the cached tree is stored.
type SnapshotQuery struct {
	Role         string
	TextContains string
	ID           string
	MaxNodes     int
	InViewport   bool
	All          bool
}

func ParseSnapshotQuery(values url.Values) SnapshotQuery {
	q := SnapshotQuery{
		Role:         strings.TrimSpace(values.Get("role")),
		TextContains: strings.TrimSpace(values.Get("textContains")),
		ID:           strings.TrimSpace(values.Get("id")),
	}
	if n, err := strconv.Atoi(strings.TrimSpace(values.Get("maxNodes"))); err == nil && n > 0 {
		q.MaxNodes = n
	}
	switch strings.ToLower(values.Get("inViewport")) {
	case "1", "true", "yes":
		q.InViewport = true
	}
	switch strings.ToLower(values.Get("all")) {
	case "1", "true", "yes":
		q.All = true
	}
	return q
}

func (q SnapshotQuery) Active() bool {
	return q.Role != "" || q.TextContains != "" || q.ID != "" || q.MaxNodes > 0 || q.InViewport
}

func (q SnapshotQuery) matches(el AxElement, spaceW, spaceH float64) bool {
	if q.Role != "" && !strings.Contains(strings.ToLower(el.Role), strings.ToLower(q.Role)) {
		return false
	}
	if q.ID != "" && !strings.EqualFold(el.Identifier, q.ID) {
		return false
	}
	if q.TextContains != "" {
		needle := strings.ToLower(q.TextContains)
		hay := strings.ToLower(el.Label + "\n" + el.Value + "\n" + el.Hint + "\n" + el.Identifier)
		if !strings.Contains(hay, needle) {
			return false
		}
	}
	if q.InViewport && spaceW > 0 && spaceH > 0 {
		f := el.Frame
		if f.W <= 0 || f.H <= 0 || f.X+f.W <= 0 || f.Y+f.H <= 0 || f.X >= spaceW || f.Y >= spaceH {
			return false
		}
	}
	return true
}

// ApplySnapshotQuery filters result["elements"] in place and annotates the
// result with truncated / totalElements / matched metadata.
func ApplySnapshotQuery(result map[string]any, platform string, q SnapshotQuery, spaceW, spaceH int) {
	elements, _ := result["elements"].([]AxElement)
	total := len(elements)
	cap := iosAxNodeCap
	if platform == "android" {
		cap = androidAxNodeCap
	}
	result["totalElements"] = total
	result["truncated"] = total >= cap
	// Default Android snapshots to viewport bounds unless caller passes --all.
	if platform == "android" && !q.All && !q.InViewport && spaceW > 0 && spaceH > 0 {
		q.InViewport = true
	}
	if !q.Active() {
		return
	}
	out := make([]AxElement, 0, total)
	offscreenHidden := 0
	for _, el := range elements {
		if q.InViewport && spaceW > 0 && spaceH > 0 {
			f := el.Frame
			if f.W <= 0 || f.H <= 0 || f.X+f.W <= 0 || f.Y+f.H <= 0 || f.X >= float64(spaceW) || f.Y >= float64(spaceH) {
				offscreenHidden++
				continue
			}
		}
		if q.matches(el, float64(spaceW), float64(spaceH)) {
			out = append(out, el)
			if q.MaxNodes > 0 && len(out) >= q.MaxNodes {
				break
			}
		}
	}
	result["elements"] = out
	result["matched"] = len(out)
	if offscreenHidden > 0 {
		result["offscreenHidden"] = offscreenHidden
	}
}
