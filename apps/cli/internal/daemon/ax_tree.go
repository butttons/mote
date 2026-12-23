package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ---------------------------------------------------------------------------
// Selector parsing and matching

type SelectorKey string

const (
	SelectorID      SelectorKey = "id"
	SelectorRole    SelectorKey = "role"
	SelectorText    SelectorKey = "text"
	SelectorLabel   SelectorKey = "label"
	SelectorValue   SelectorKey = "value"
	SelectorEnabled SelectorKey = "enabled"
	SelectorRef     SelectorKey = "ref"
	SelectorAny     SelectorKey = "any"
)

type SelectorOperator string

const (
	SelectorEqual      SelectorOperator = "="
	SelectorEqualExact SelectorOperator = "=="
)

type SelectorClause struct {
	Key   SelectorKey
	Op    SelectorOperator
	Value string
}

type ParsedSelector struct {
	Kind    string // "ref" or "clauses"
	Ref     string
	Clauses []SelectorClause
}

type MatchSelectorOptions struct {
	Exact      bool
	ActionHint string
}

type selectorToken struct {
	text          string
	quoted        bool
	quotedAtStart bool
}

var selectorClauseRegex = regexp.MustCompile(`(?is)^(id|role|text|label|value|enabled|ref)(==|=)(.*)$`)
var refSelectorRegex = regexp.MustCompile(`^@\S+$`)

func tokenizeSelector(input string) []selectorToken {
	runes := []rune(input)
	tokens := []selectorToken{}
	i := 0
	length := len(runes)
	isSpace := func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
	}
	for i < length {
		for i < length && isSpace(runes[i]) {
			i++
		}
		if i >= length {
			break
		}
		buf := make([]rune, 0)
		quoted := false
		quotedAtStart := false
		var activeQuote rune
		for i < length {
			ch := runes[i]
			if activeQuote != 0 {
				if ch == '\\' && i+1 < length {
					buf = append(buf, runes[i+1])
					i += 2
					continue
				}
				if ch == activeQuote {
					activeQuote = 0
					i++
					continue
				}
				buf = append(buf, ch)
				i++
				continue
			}
			if isSpace(ch) {
				break
			}
			if ch == '"' || ch == '\'' {
				if len(buf) == 0 || (len(buf) > 0 && buf[len(buf)-1] == '=') {
					if len(buf) == 0 {
						quotedAtStart = true
					}
					activeQuote = ch
					quoted = true
					i++
					continue
				}
				buf = append(buf, ch)
				i++
				continue
			}
			buf = append(buf, ch)
			i++
		}
		tokens = append(tokens, selectorToken{text: string(buf), quoted: quoted, quotedAtStart: quotedAtStart})
	}
	return tokens
}

func ParseSelector(raw string) ParsedSelector {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ParsedSelector{Kind: "clauses", Clauses: []SelectorClause{}}
	}
	if refSelectorRegex.MatchString(trimmed) {
		return ParsedSelector{Kind: "ref", Ref: trimmed}
	}
	tokens := tokenizeSelector(trimmed)
	clauses := []SelectorClause{}
	foundClause := false
	for _, token := range tokens {
		match := selectorClauseRegex.FindStringSubmatch(token.text)
		if match != nil && !token.quotedAtStart {
			foundClause = true
			clauses = append(clauses, SelectorClause{
				Key:   SelectorKey(strings.ToLower(match[1])),
				Op:    SelectorOperator(match[2]),
				Value: match[3],
			})
		} else if foundClause && len(clauses) > 0 {
			prev := &clauses[len(clauses)-1]
			if len(prev.Value) > 0 {
				prev.Value = prev.Value + " " + token.text
			} else {
				prev.Value = token.text
			}
		} else {
			unquoted := trimmed
			if len(tokens) == 1 && tokens[0].quoted {
				unquoted = tokens[0].text
			} else if len(trimmed) >= 2 && ((trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'') || (trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"')) {
				unquoted = trimmed[1 : len(trimmed)-1]
			}
			return ParsedSelector{Kind: "clauses", Clauses: []SelectorClause{{Key: SelectorAny, Op: SelectorEqual, Value: unquoted}}}
		}
	}
	if len(clauses) == 1 && clauses[0].Key == SelectorRef {
		rawRef := strings.TrimSpace(clauses[0].Value)
		if !strings.HasPrefix(rawRef, "@") {
			rawRef = "@" + rawRef
		}
		return ParsedSelector{Kind: "ref", Ref: rawRef}
	}
	return ParsedSelector{Kind: "clauses", Clauses: clauses}
}

func stripAxRolePrefix(value string) string {
	if len(value) >= 2 && strings.EqualFold(value[:2], "ax") {
		return strings.ToLower(value[2:])
	}
	return strings.ToLower(value)
}

func matchTextValue(actual, needle string, exact bool) bool {
	if exact {
		return actual == needle
	}
	if len(needle) == 0 {
		return len(actual) == 0
	}
	return strings.Contains(strings.ToLower(actual), strings.ToLower(needle))
}

func matchesClause(element AxElement, clause SelectorClause, exactOverride bool) bool {
	exact := exactOverride || clause.Op == SelectorEqualExact
	switch clause.Key {
	case SelectorRef:
		target := strings.TrimSpace(clause.Value)
		normalized := target
		if !strings.HasPrefix(normalized, "@") {
			normalized = "@" + normalized
		}
		return element.Ref == target || element.Ref == normalized
	case SelectorID:
		actual := element.Identifier
		if actual == "" {
			return false
		}
		return matchTextValue(actual, clause.Value, exact)
	case SelectorRole:
		needle := strings.TrimSpace(clause.Value)
		if needle == "" {
			return false
		}
		lowerNeedle := strings.ToLower(needle)
		strippedNeedle := stripAxRolePrefix(needle)
		matchesRole := func(actual string) bool {
			if actual == "" {
				return false
			}
			lowerActual := strings.ToLower(actual)
			if exact {
				return lowerActual == lowerNeedle ||
					(strippedNeedle != "" && stripAxRolePrefix(actual) == strippedNeedle)
			}
			return strings.Contains(lowerActual, lowerNeedle) ||
				(strippedNeedle != "" && strings.Contains(stripAxRolePrefix(actual), strippedNeedle))
		}
		return matchesRole(element.Role) || matchesRole(element.Subrole)
	case SelectorLabel:
		return matchTextValue(element.Label, clause.Value, exact)
	case SelectorValue:
		return matchTextValue(element.Value, clause.Value, exact)
	case SelectorText:
		return matchTextValue(element.Label, clause.Value, exact) ||
			matchTextValue(element.Value, clause.Value, exact)
	case SelectorAny:
		return matchTextValue(element.Label, clause.Value, exact) ||
			matchTextValue(element.Value, clause.Value, exact) ||
			matchTextValue(element.Identifier, clause.Value, exact)
	case SelectorEnabled:
		normalized := strings.ToLower(strings.TrimSpace(clause.Value))
		if normalized == "true" {
			return element.Enabled
		}
		if normalized == "false" {
			return !element.Enabled
		}
		return false
	}
	return false
}

func MatchesSelector(element AxElement, selector string, options ...MatchSelectorOptions) bool {
	return MatchesParsedSelector(element, ParseSelector(selector), options...)
}

func MatchesParsedSelector(element AxElement, parsed ParsedSelector, options ...MatchSelectorOptions) bool {
	exact := false
	if len(options) > 0 {
		exact = options[0].Exact
	}
	if parsed.Kind == "ref" {
		normalized := parsed.Ref
		if !strings.HasPrefix(normalized, "@") {
			normalized = "@" + normalized
		}
		return element.Ref == parsed.Ref || element.Ref == normalized
	}
	if len(parsed.Clauses) == 0 {
		return false
	}
	for _, clause := range parsed.Clauses {
		if !matchesClause(element, clause, exact) {
			return false
		}
	}
	return true
}

func FindElements(elements []AxElement, selector string, options ...MatchSelectorOptions) []AxElement {
	return FindParsedElements(elements, ParseSelector(selector), options...)
}

func FindParsedElements(elements []AxElement, parsed ParsedSelector, options ...MatchSelectorOptions) []AxElement {
	out := []AxElement{}
	for _, element := range elements {
		if MatchesParsedSelector(element, parsed, options...) {
			out = append(out, element)
		}
	}
	return out
}

// ParsePlainTextSelector builds a fuzzy selector that matches label, value, or identifier.
func ParsePlainTextSelector(raw string) ParsedSelector {
	return ParsedSelector{Kind: "clauses", Clauses: []SelectorClause{{Key: SelectorAny, Op: SelectorEqual, Value: strings.TrimSpace(raw)}}}
}

func selectorDistance(a, b string) int {
	aRunes, bRunes := []rune(strings.ToLower(a)), []rune(strings.ToLower(b))
	if len(aRunes) == 0 {
		return len(bRunes)
	}
	if len(bRunes) == 0 {
		return len(aRunes)
	}
	prev := make([]int, len(bRunes)+1)
	cur := make([]int, len(bRunes)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(aRunes); i++ {
		cur[0] = i
		for j := 1; j <= len(bRunes); j++ {
			cost := 1
			if aRunes[i-1] == bRunes[j-1] {
				cost = 0
			}
			cur[j] = minInt(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(bRunes)]
}

func minInt(values ...int) int {
	best := values[0]
	for _, value := range values[1:] {
		if value < best {
			best = value
		}
	}
	return best
}

func elementClosestScore(element AxElement, query string) float64 {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return 0
	}
	fields := []string{element.Label, element.Value, element.Identifier, element.Role, element.Subrole}
	best := 0.0
	for _, field := range fields {
		if strings.TrimSpace(field) == "" {
			continue
		}
		lower := strings.ToLower(field)
		score := 0.0
		switch {
		case lower == q:
			score = 2.0
		case strings.HasPrefix(lower, q) || strings.HasPrefix(q, lower):
			score = 1.4
		case strings.Contains(lower, q) || strings.Contains(q, lower):
			score = 1.0
		}
		distance := selectorDistance(lower, q)
		maxLen := len([]rune(lower))
		if len([]rune(q)) > maxLen {
			maxLen = len([]rune(q))
		}
		if maxLen > 0 {
			similarity := 1.0 - float64(distance)/float64(maxLen)
			if similarity > 0 {
				score += similarity
			}
		}
		if score > best {
			best = score
		}
	}
	return best
}

// ClosestElements returns up to limit elements most similar to query, preserving snapshot order on ties.
func ClosestElements(elements []AxElement, query string, limit int) []AxElement {
	if limit <= 0 {
		limit = 3
	}
	type scored struct {
		index int
		score float64
		elem  AxElement
	}
	ranked := make([]scored, 0, len(elements))
	for i, element := range elements {
		ranked = append(ranked, scored{index: i, score: elementClosestScore(element, query), elem: element})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].index < ranked[j].index
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	out := make([]AxElement, 0, len(ranked))
	for _, item := range ranked {
		out = append(out, item.elem)
	}
	return out
}

func (h *AxTreeHub) ClosestElements(sessionID, query string, limit int) []AxElement {
	h.mu.Lock()
	cached := h.snapshots[sessionID]
	var elements []AxElement
	if cached != nil {
		elements = append([]AxElement{}, cached.elements...)
	}
	h.mu.Unlock()
	if len(elements) == 0 {
		return []AxElement{}
	}
	return ClosestElements(elements, query, limit)
}

// ---------------------------------------------------------------------------
// Diffing

func elementsEqualIgnoringRef(a, b AxElement) bool {
	return a.Role == b.Role &&
		a.Label == b.Label &&
		a.Value == b.Value &&
		a.Enabled == b.Enabled &&
		a.Selected == b.Selected &&
		a.Identifier == b.Identifier &&
		a.Subrole == b.Subrole &&
		a.Frame.X == b.Frame.X &&
		a.Frame.Y == b.Frame.Y &&
		a.Frame.W == b.Frame.W &&
		a.Frame.H == b.Frame.H
}

func framesEqual(a, b AxElementFrame) bool {
	return a.X == b.X && a.Y == b.Y && a.W == b.W && a.H == b.H
}

func DiffSnapshots(before, after []AxElement) AxSnapshotDiff {
	matchedBefore := map[int]bool{}
	matchedAfter := map[int]bool{}
	pairs := []struct{ before, after int }{}

	matchByKey := func(keyFn func(AxElement) string) {
		buckets := map[string][]int{}
		for i, el := range before {
			if matchedBefore[i] {
				continue
			}
			key := keyFn(el)
			if key == "" {
				continue
			}
			buckets[key] = append(buckets[key], i)
		}
		for j, el := range after {
			if matchedAfter[j] {
				continue
			}
			key := keyFn(el)
			if key == "" {
				continue
			}
			list := buckets[key]
			if len(list) == 0 {
				continue
			}
			i := list[0]
			buckets[key] = list[1:]
			matchedBefore[i] = true
			matchedAfter[j] = true
			pairs = append(pairs, struct{ before, after int }{i, j})
		}
	}

	matchByKey(func(el AxElement) string {
		if el.Identifier != "" {
			return "id:" + el.Role + "\x00" + el.Identifier
		}
		return ""
	})
	matchByKey(func(el AxElement) string {
		if el.Label != "" {
			return "lbl:" + el.Role + "\x00" + el.Label
		}
		return ""
	})
	for i, b := range before {
		if matchedBefore[i] {
			continue
		}
		for j, a := range after {
			if matchedAfter[j] {
				continue
			}
			if b.Role == a.Role && framesEqual(b.Frame, a.Frame) {
				matchedBefore[i] = true
				matchedAfter[j] = true
				pairs = append(pairs, struct{ before, after int }{i, j})
				break
			}
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].after < pairs[j].after })
	changed := []AxElementChange{}
	for _, pair := range pairs {
		b := before[pair.before]
		a := after[pair.after]
		if !elementsEqualIgnoringRef(b, a) {
			changed = append(changed, AxElementChange{Before: b, After: a})
		}
	}
	removed := []AxElement{}
	for i, el := range before {
		if !matchedBefore[i] {
			removed = append(removed, el)
		}
	}
	added := []AxElement{}
	for j, el := range after {
		if !matchedAfter[j] {
			added = append(added, el)
		}
	}
	return AxSnapshotDiff{Added: added, Removed: removed, Changed: changed}
}

func IsDiffEmpty(diff AxSnapshotDiff) bool {
	return len(diff.Added) == 0 && len(diff.Removed) == 0 && len(diff.Changed) == 0
}

// ---------------------------------------------------------------------------
// Android uiautomator XML parsing

var nodeRegex = regexp.MustCompile(`(?s)<node\b([^>]*?)/?\s*>`)
var attrRegex = regexp.MustCompile(`([A-Za-z0-9_:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
var boundsRegex = regexp.MustCompile(`^\[\s*(-?\d+)\s*,\s*(-?\d+)\s*\]\[\s*(-?\d+)\s*,\s*(-?\d+)\s*\]$`)

func decodeXMLEntities(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); {
		if text[i] == '&' {
			end := strings.IndexByte(text[i:], ';')
			if end != -1 {
				entity := text[i+1 : i+end]
				replaced := ""
				handled := true
				switch {
				case strings.HasPrefix(entity, "#x") || strings.HasPrefix(entity, "#X"):
					if code, err := strconv.ParseInt(entity[2:], 16, 32); err == nil {
						replaced = string(rune(code))
					}
				case strings.HasPrefix(entity, "#"):
					if code, err := strconv.ParseInt(entity[1:], 10, 32); err == nil {
						replaced = string(rune(code))
					}
				default:
					switch entity {
					case "quot":
						replaced = `"`
					case "apos":
						replaced = `'`
					case "lt":
						replaced = "<"
					case "gt":
						replaced = ">"
					case "amp":
						replaced = "&"
					default:
						handled = false
					}
				}
				if handled {
					out.WriteString(replaced)
					i += end + 1
					continue
				}
			}
		}
		out.WriteByte(text[i])
		i++
	}
	return out.String()
}

func parseXMLAttributes(raw string) map[string]string {
	attrs := map[string]string{}
	matches := attrRegex.FindAllStringSubmatch(raw, -1)
	for _, match := range matches {
		rawValue := match[2]
		if rawValue == "" && len(match) > 3 {
			rawValue = match[3]
		}
		attrs[match[1]] = decodeXMLEntities(rawValue)
	}
	return attrs
}

func parseAndroidBounds(bounds string) AxElementFrame {
	if bounds == "" {
		return AxElementFrame{}
	}
	match := boundsRegex.FindStringSubmatch(strings.TrimSpace(bounds))
	if match == nil {
		return AxElementFrame{}
	}
	x1, _ := strconv.ParseFloat(match[1], 64)
	y1, _ := strconv.ParseFloat(match[2], 64)
	x2, _ := strconv.ParseFloat(match[3], 64)
	y2, _ := strconv.ParseFloat(match[4], 64)
	return AxElementFrame{X: x1, Y: y1, W: math.Max(0, x2-x1), H: math.Max(0, y2-y1)}
}

func androidRoleFromClass(className string) string {
	trimmed := strings.TrimSpace(className)
	if trimmed == "" {
		return "View"
	}
	parts := strings.Split(trimmed, ".")
	return parts[len(parts)-1]
}

func ParseAndroidUiAutomatorXML(rawOutput string) []AxElement {
	startIdx := strings.Index(rawOutput, "<hierarchy")
	endIdx := strings.LastIndex(rawOutput, "</hierarchy>")
	xml := rawOutput
	if startIdx != -1 && endIdx > startIdx {
		xml = rawOutput[startIdx : endIdx+len("</hierarchy>")]
	}
	elements := []AxElement{}
	matches := nodeRegex.FindAllStringSubmatch(xml, -1)
	for _, match := range matches {
		attrs := parseXMLAttributes(match[1])
		role := androidRoleFromClass(attrs["class"])
		contentDesc := strings.TrimSpace(attrs["content-desc"])
		text := attrs["text"]
		resourceID := strings.TrimSpace(attrs["resource-id"])
		isEditable := androidEditableRoleRegex.MatchString(role)
		label := contentDesc
		if label == "" {
			label = text
		}
		value := ""
		if isEditable {
			value = text
		} else if contentDesc != "" && text != "" && text != contentDesc {
			value = text
		}
		enabled := attrs["enabled"] != "false"
		elements = append(elements, AxElement{
			Ref:        fmt.Sprintf("@e%d", len(elements)+1),
			Role:       role,
			Label:      label,
			Value:      value,
			Frame:      parseAndroidBounds(attrs["bounds"]),
			Enabled:    enabled,
			Identifier: resourceID,
		})
	}
	return elements
}

// ---------------------------------------------------------------------------
// iOS ax-tree channel

type axSnapshotResultError struct {
	message string
}

func (e *axSnapshotResultError) Error() string { return e.message }

type axChannelResult struct {
	result *AxSnapshotResult
	err    error
}

type axQueueItem struct {
	resCh chan axChannelResult
}

type axInFlight struct {
	item  *axQueueItem
	timer *time.Timer
}

type IosAxChannel struct {
	udid         string
	helperBin    string
	helperArgs   []string
	timeout      time.Duration
	readyTimeout time.Duration

	mu        sync.Mutex
	proc      *managedProcess
	stdin     io.WriteCloser
	started   bool
	ready     bool
	closed    bool
	dead      bool
	readyCh   chan struct{}
	readyOnce sync.Once
	stdoutBuf string
	queue     []*axQueueItem
	inFlight  *axInFlight
}

const (
	iosAxReadyTimeoutMs    = 6000
	iosAxSnapshotTimeoutMs = 15000
)

func NewIosAxChannel(udid, helperBin string) *IosAxChannel {
	return NewIosAxChannelWithArgs(udid, helperBin, []string{udid, "--daemon"}, time.Duration(iosAxSnapshotTimeoutMs)*time.Millisecond)
}

func NewIosAxChannelWithArgs(udid, helperBin string, args []string, timeout time.Duration) *IosAxChannel {
	if timeout <= 0 {
		timeout = time.Duration(iosAxSnapshotTimeoutMs) * time.Millisecond
	}
	if len(args) == 0 {
		args = []string{udid, "--daemon"}
	}
	return &IosAxChannel{
		udid:         udid,
		helperBin:    helperBin,
		helperArgs:   append([]string{}, args...),
		timeout:      timeout,
		readyTimeout: time.Duration(iosAxReadyTimeoutMs) * time.Millisecond,
		readyCh:      make(chan struct{}),
	}
}

func (c *IosAxChannel) IsAlive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && !c.dead
}

func (c *IosAxChannel) closeReadyLocked() {
	c.readyOnce.Do(func() {
		if c.readyCh != nil {
			close(c.readyCh)
		}
	})
}

func (c *IosAxChannel) failAllPendingLocked(err error) {
	if c.inFlight != nil {
		if c.inFlight.timer != nil {
			c.inFlight.timer.Stop()
		}
		item := c.inFlight.item
		c.inFlight = nil
		item.resCh <- axChannelResult{err: err}
	}
	for _, item := range c.queue {
		item.resCh <- axChannelResult{err: err}
	}
	c.queue = nil
}

func (c *IosAxChannel) markDead(reason string) {
	c.mu.Lock()
	if c.dead || c.closed {
		c.mu.Unlock()
		return
	}
	c.dead = true
	c.ready = false
	err := fmt.Errorf("%s", reason)
	c.failAllPendingLocked(err)
	proc := c.proc
	c.proc = nil
	c.stdin = nil
	c.closeReadyLocked()
	c.mu.Unlock()
	if proc != nil {
		proc.Terminate()
	}
}

func (c *IosAxChannel) ensureStarted() bool {
	c.mu.Lock()
	if c.closed || c.dead {
		c.mu.Unlock()
		return false
	}
	if c.ready && c.proc != nil && !c.proc.Exited() {
		c.mu.Unlock()
		return true
	}
	if c.started {
		ch := c.readyCh
		c.mu.Unlock()
		timer := time.NewTimer(c.readyTimeout)
		defer timer.Stop()
		select {
		case <-ch:
		case <-timer.C:
			return false
		}
		c.mu.Lock()
		ok := c.ready && !c.dead && !c.closed
		c.mu.Unlock()
		return ok
	}
	c.started = true
	cmd := exec.Command(c.helperBin, c.helperArgs...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	proc, err := startManagedProcess(cmd)
	if err != nil {
		c.dead = true
		c.closeReadyLocked()
		c.mu.Unlock()
		return false
	}
	c.proc = proc
	c.stdin = stdin
	ch := c.readyCh
	c.mu.Unlock()

	go c.readStdout(stdout)
	go c.readStderr(stderr)
	go func() {
		<-proc.Done()
		c.mu.Lock()
		current := c.proc == proc
		c.mu.Unlock()
		if current {
			c.markDead(fmt.Sprintf("ios-ax-tree process exited for %s.", c.udid))
		}
	}()

	timer := time.NewTimer(c.readyTimeout)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
	}
	c.mu.Lock()
	ok := c.ready && !c.dead && !c.closed
	if !ok && !c.dead && !c.closed {
		c.dead = true
		c.ready = false
		c.failAllPendingLocked(fmt.Errorf("iOS accessibility channel for %s is closed.", c.udid))
		c.closeReadyLocked()
		proc := c.proc
		c.proc = nil
		c.stdin = nil
		c.mu.Unlock()
		if proc != nil {
			proc.Terminate()
		}
		return false
	}
	c.mu.Unlock()
	return ok
}

func (c *IosAxChannel) readStderr(reader io.Reader) {
	buf := make([]byte, 4096)
	var acc strings.Builder
	readyRe := regexp.MustCompile(`\bready\b`)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			acc.Write(buf[:n])
			if readyRe.MatchString(acc.String()) {
				c.mu.Lock()
				if !c.ready && !c.dead && !c.closed {
					c.ready = true
					c.closeReadyLocked()
				}
				c.mu.Unlock()
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *IosAxChannel) readStdout(reader io.Reader) {
	scanner := bufio.NewReader(reader)
	for {
		line, err := scanner.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				c.handleResponseLine(trimmed)
			}
		}
		if err != nil {
			return
		}
	}
}

func (c *IosAxChannel) handleResponseLine(line string) {
	c.mu.Lock()
	active := c.inFlight
	if active == nil {
		c.mu.Unlock()
		return
	}
	if active.timer != nil {
		active.timer.Stop()
	}
	c.inFlight = nil
	c.mu.Unlock()

	var parsed struct {
		OK            *bool             `json:"ok"`
		ElapsedMs     *float64          `json:"elapsedMs"`
		Elements      []json.RawMessage `json:"elements"`
		RootPid       int               `json:"rootPid,omitempty"`
		IsSpringBoard bool              `json:"isSpringBoard,omitempty"`
		Error         string            `json:"error"`
	}
	if err := json.Unmarshal([]byte(line), &parsed); err != nil {
		active.item.resCh <- axChannelResult{err: fmt.Errorf("Invalid JSON from ios-ax-tree: %v", err)}
	} else if parsed.OK == nil || !*parsed.OK {
		msg := parsed.Error
		if msg == "" {
			msg = "iOS accessibility snapshot failed."
		}
		active.item.resCh <- axChannelResult{err: &axSnapshotResultError{message: msg}}
	} else {
		elements := normalizeElements(parsed.Elements)
		elapsed := 0.0
		if parsed.ElapsedMs != nil {
			elapsed = *parsed.ElapsedMs
		}
		active.item.resCh <- axChannelResult{result: &AxSnapshotResult{
			OK:            true,
			ElapsedMs:     elapsed,
			Elements:      elements,
			RootPid:       parsed.RootPid,
			IsSpringBoard: parsed.IsSpringBoard,
		}}
	}
	c.mu.Lock()
	c.drainLocked()
	c.mu.Unlock()
}

const (
	axTraitButton      uint64 = 1 << 0
	axTraitLink        uint64 = 1 << 1
	axTraitSelected    uint64 = 1 << 3
	axTraitStaticText  uint64 = 1 << 6
	axTraitSelectedAlt uint64 = 1 << 10
	axTraitTabBar      uint64 = 1 << 15
	axTraitWebContent  uint64 = 1 << 17
	axTraitRadioButton uint64 = 1 << 20
	axTraitTabButton   uint64 = 1 << 28
	axTraitToggle      uint64 = 1 << 53
)

func parseAXTraitsValue(raw any) (uint64, bool) {
	switch v := raw.(type) {
	case float64:
		if !isFinite(v) || v < 0 || v > float64(^uint64(0)) {
			return 0, false
		}
		return uint64(v), true
	case json.Number:
		if n, err := strconv.ParseUint(string(v), 10, 64); err == nil {
			return n, true
		}
		if f, err := strconv.ParseFloat(string(v), 64); err == nil && isFinite(f) && f >= 0 {
			return uint64(f), true
		}
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			return 0, false
		}
		if n, err := strconv.ParseUint(trimmed, 10, 64); err == nil {
			return n, true
		}
	}
	return 0, false
}

func effectiveAXRoleForTraits(role string, traits uint64) string {
	if role != "AXGenericElement" && role != "AXStaticText" && role != "AXUnknown" {
		return role
	}
	if traits&(axTraitButton|axTraitTabButton) != 0 {
		return "AXButton"
	}
	if traits&axTraitLink != 0 {
		return "AXLink"
	}
	if traits&axTraitRadioButton != 0 {
		return "AXRadioButton"
	}
	if traits&axTraitToggle != 0 {
		return "AXButton"
	}
	return role
}

func axTraitsSelected(traits uint64) bool {
	return traits&(axTraitSelected|axTraitSelectedAlt) != 0
}

func isWebTextRole(role string) bool {
	switch role {
	case "AXHeading", "AXStaticText", "AXLink", "AXWebArea":
		return true
	}
	return false
}

func normalizeElements(raw []json.RawMessage) []AxElement {
	elements := make([]AxElement, 0, len(raw))
	for i, item := range raw {
		var rec map[string]any
		if err := json.Unmarshal(item, &rec); err != nil {
			continue
		}
		ref, _ := rec["ref"].(string)
		if ref == "" {
			ref = fmt.Sprintf("@e%d", i+1)
		}
		role, _ := rec["role"].(string)
		if role == "" {
			role = "AXUnknown"
		}
		traits := uint64(0)
		for _, key := range []string{"traits", "accessibilityTraits", "axTraits"} {
			if parsed, ok := parseAXTraitsValue(rec[key]); ok {
				traits = parsed
				break
			}
		}
		role = effectiveAXRoleForTraits(role, traits)
		label, _ := rec["label"].(string)
		value, _ := rec["value"].(string)
		identifier, _ := rec["identifier"].(string)
		hint := ""
		for _, key := range []string{"hint", "accessibilityHint", "help"} {
			if v, ok := rec[key].(string); ok && v != "" {
				hint = v
				break
			}
		}
		if label == "" {
			for _, key := range []string{"title", "accessibilityLabel", "description"} {
				if v, ok := rec[key].(string); ok && strings.TrimSpace(v) != "" {
					label = strings.TrimSpace(v)
					break
				}
			}
		}
		if label == "" && hint != "" {
			label = hint
		}
		if label == "" && identifier != "" {
			label = identifier
		}
		if label == "" && value != "" && isWebTextRole(role) {
			label = value
		}
		frame := AxElementFrame{}
		if rawFrame, ok := rec["frame"].(map[string]any); ok {
			number := func(key string) float64 {
				if v, ok := rawFrame[key].(float64); ok && isFinite(v) {
					return v
				}
				return 0
			}
			frame = AxElementFrame{X: number("x"), Y: number("y"), W: number("w"), H: number("h")}
		}
		enabled := true
		if v, ok := rec["enabled"].(bool); ok {
			enabled = v
		}
		subrole, _ := rec["subrole"].(string)
		selected := axTraitsSelected(traits)
		if v, ok := rec["selected"].(bool); ok && v {
			selected = true
		}
		element := AxElement{
			Ref:        ref,
			Role:       role,
			Label:      label,
			Value:      value,
			Frame:      frame,
			Enabled:    enabled,
			Selected:   selected,
			Subrole:    subrole,
			Identifier: identifier,
			Hint:       hint,
			Traits:     traits,
		}
		elements = append(elements, element)
	}
	return elements
}

func (c *IosAxChannel) drainLocked() {
	if c.closed || c.dead || !c.ready || c.inFlight != nil || len(c.queue) == 0 {
		return
	}
	next := c.queue[0]
	c.queue = c.queue[1:]
	if c.stdin == nil {
		next.resCh <- axChannelResult{err: fmt.Errorf("ios-ax-tree stdin is not writable for %s.", c.udid)}
		go c.markDead(fmt.Sprintf("ios-ax-tree stdin closed for %s.", c.udid))
		return
	}
	active := &axInFlight{item: next}
	c.inFlight = active
	stdin := c.stdin
	active.timer = time.AfterFunc(c.timeout, func() {
		c.mu.Lock()
		if c.inFlight == active {
			c.inFlight = nil
			c.mu.Unlock()
			next.resCh <- axChannelResult{err: fmt.Errorf("iOS accessibility snapshot timed out after %dms.", c.timeout.Milliseconds())}
			c.markDead(fmt.Sprintf("ios-ax-tree timed out for %s.", c.udid))
			return
		}
		c.mu.Unlock()
	})
	if _, err := stdin.Write([]byte("{}\n")); err != nil {
		if active.timer != nil {
			active.timer.Stop()
		}
		if c.inFlight == active {
			c.inFlight = nil
		}
		next.resCh <- axChannelResult{err: fmt.Errorf("Failed writing snapshot request to ios-ax-tree for %s.", c.udid)}
		go c.markDead(fmt.Sprintf("ios-ax-tree write failed for %s.", c.udid))
	}
}

func (c *IosAxChannel) Snapshot() (*AxSnapshotResult, error) {
	c.mu.Lock()
	if c.closed || c.dead {
		c.mu.Unlock()
		return nil, fmt.Errorf("iOS accessibility channel for %s is closed.", c.udid)
	}
	item := &axQueueItem{resCh: make(chan axChannelResult, 1)}
	c.queue = append(c.queue, item)
	c.mu.Unlock()

	if !c.ensureStarted() {
		c.mu.Lock()
		c.failAllPendingLocked(fmt.Errorf("Failed to start ios-ax-tree helper for %s.", c.udid))
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.drainLocked()
	c.mu.Unlock()
	res := <-item.resCh
	if res.err != nil {
		return nil, res.err
	}
	return res.result, nil
}

func (c *IosAxChannel) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.ready = false
	err := fmt.Errorf("iOS accessibility channel for %s was closed.", c.udid)
	c.failAllPendingLocked(err)
	proc := c.proc
	stdin := c.stdin
	c.proc = nil
	c.stdin = nil
	c.closeReadyLocked()
	c.mu.Unlock()
	if stdin != nil {
		_ = stdin.Close()
	}
	if proc != nil {
		proc.Terminate()
	}
}

// ---------------------------------------------------------------------------
// AxTreeHub

type AxSessionTarget struct {
	SessionID     string
	Platform      string
	UDID          string
	Serial        string
	Width         int
	Height        int
	DeviceName    string
	ForegroundApp string
}

type ResolvedRefPoint struct {
	Ref     string
	Frame   AxElementFrame
	X       float64
	Y       float64
	Rect    NormalizedRect
	Label   string
	AbsX    int
	AbsY    int
	Element *AxElement
}

type AxWaitTimeoutError struct {
	Message          string
	ElapsedMs        float64
	LastElementCount int
	LastElements     []AxElement
}

func (e *AxWaitTimeoutError) Error() string { return e.Message }

type WaitForConditionOptions struct {
	Text           string
	Absent         string
	Selector       string
	TimeoutMs      int
	PollIntervalMs int
	Exact          bool
	OnPollMiss     func(elements []AxElement) bool
}

type SettleSnapshotOptions struct {
	QuietMs        int
	TimeoutMs      int
	PollIntervalMs int
	BeforeElements []AxElement
}

type SettleSnapshotResult struct {
	Snapshot *AxSnapshotResult
	Diff     AxSnapshotDiff
	Settled  bool
}

type cachedSnapshot struct {
	refs        map[string]AxElement
	elements    []AxElement
	spaceWidth  int
	spaceHeight int
	capturedAt  time.Time
	elapsedMs   float64
	fresh       bool
}

type AxTreeHubOptions struct {
	Config              *Config
	Runner              CommandRunner
	CreateIosChannel    func(udid string) *IosAxChannel
	DumpAndroidXml      func(serial string) (string, error)
	DumpAndroidDriver   func(serial string) (string, error)
	AndroidDriver       AndroidAccessibilityDriver
	IosPersistentDriver *IosPersistentDriver
	ResolveTarget       func(sessionID string) (*AxSessionTarget, error)
	RestartIosBridge    func(udid string) error
	CacheTTL            time.Duration
	NowFn               func() time.Time
	SleepFn             func(time.Duration)
}

type AxTreeHub struct {
	iosChannels         map[string]*IosAxChannel
	snapshots           map[string]*cachedSnapshot
	targets             map[string]AxSessionTarget
	bridgeRestartAt     map[string]time.Time
	config              *Config
	runner              CommandRunner
	createIos           func(udid string) *IosAxChannel
	dumpAndroidXml      func(serial string) (string, error)
	dumpAndroidDriver   func(serial string) (string, error)
	androidDriver       AndroidAccessibilityDriver
	iosPersistentDriver *IosPersistentDriver
	resolveTargetFn     func(sessionID string) (*AxSessionTarget, error)
	restartBridgeFn     func(udid string) error
	cacheTTL            time.Duration
	nowFn               func() time.Time
	sleepFn             func(time.Duration)
	mu                  sync.Mutex
}

func NewAxTreeHub(options AxTreeHubOptions) *AxTreeHub {
	cacheTTL := options.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultAxCacheTTL
	}
	hub := &AxTreeHub{
		iosChannels:         map[string]*IosAxChannel{},
		snapshots:           map[string]*cachedSnapshot{},
		targets:             map[string]AxSessionTarget{},
		bridgeRestartAt:     map[string]time.Time{},
		config:              options.Config,
		runner:              options.Runner,
		dumpAndroidXml:      options.DumpAndroidXml,
		dumpAndroidDriver:   options.DumpAndroidDriver,
		androidDriver:       options.AndroidDriver,
		iosPersistentDriver: options.IosPersistentDriver,
		resolveTargetFn:     options.ResolveTarget,
		restartBridgeFn:     options.RestartIosBridge,
		cacheTTL:            cacheTTL,
		nowFn:               options.NowFn,
		sleepFn:             options.SleepFn,
	}
	if hub.androidDriver == nil && hub.dumpAndroidDriver == nil && options.DumpAndroidXml == nil {
		hub.androidDriver = NewAndroidUiAutomationDriver(options.Config, options.Runner)
	}
	if options.CreateIosChannel != nil {
		hub.createIos = options.CreateIosChannel
	} else {
		hub.createIos = func(udid string) *IosAxChannel {
			bin := EnsureIosAxHelper()
			if bin == "" {
				return nil
			}
			return NewIosAxChannel(udid, bin)
		}
	}
	return hub
}

func (h *AxTreeHub) SetIosPersistentDriver(driver *IosPersistentDriver) {
	h.mu.Lock()
	h.iosPersistentDriver = driver
	h.mu.Unlock()
}

const (
	defaultWaitTimeoutMs     = 10000
	defaultPollIntervalMs    = 75
	defaultQuietMs           = 250
	defaultSettleTimeout     = 3000
	defaultAxCacheTTL        = 300 * time.Millisecond
	iosBridgeRestartCooldown = 30 * time.Second
)

var iosBridgeRecoveryDelays = []time.Duration{
	250 * time.Millisecond,
	350 * time.Millisecond,
	500 * time.Millisecond,
}

// isEmptyIosAxRoot reports whether elements is the dummy CoreSimulatorBridge
// root returned when kAXPRequestFrontMostApp fails on a wedged bridge: a single
// unlabeled, zero-sized AXApplication with no children.
func isEmptyIosAxRoot(elements []AxElement) bool {
	if len(elements) != 1 {
		return false
	}
	el := elements[0]
	return el.Role == "AXApplication" &&
		strings.TrimSpace(el.Label) == "" &&
		el.Frame.W <= 0 &&
		el.Frame.H <= 0
}

func restartIosCoreSimulatorBridge(runner CommandRunner, udid string) error {
	if runner == nil {
		runner = NewExecCommandRunner()
	}
	out, err := runner.Run(
		"xcrun",
		[]string{"simctl", "spawn", udid, "launchctl", "kickstart", "-k", "user/foreground/com.apple.CoreSimulator.bridge"},
		CommandOptions{TimeoutMs: 5000, AllowFailure: true},
	)
	if err == nil && out.ExitCode == 0 {
		return nil
	}
	fallbackOut, fallbackErr := runner.Run(
		"xcrun",
		[]string{"simctl", "spawn", udid, "launchctl", "kickstart", "-k", "system/com.apple.CoreSimulator.bridge"},
		CommandOptions{TimeoutMs: 5000, AllowFailure: true},
	)
	if fallbackErr == nil && fallbackOut.ExitCode == 0 {
		return nil
	}
	if fallbackErr != nil {
		return fallbackErr
	}
	if err != nil {
		return err
	}
	msg := strings.TrimSpace(fallbackOut.StderrText)
	if msg == "" {
		msg = strings.TrimSpace(out.StderrText)
	}
	if msg == "" {
		msg = fmt.Sprintf("exit %d", fallbackOut.ExitCode)
	}
	return fmt.Errorf("failed to restart CoreSimulatorBridge: %s", msg)
}

func (h *AxTreeHub) resetIosConnections(sessionID, udid string) {
	h.mu.Lock()
	persistentDriver := h.iosPersistentDriver
	existing := h.iosChannels[sessionID]
	delete(h.iosChannels, sessionID)
	h.mu.Unlock()
	if persistentDriver != nil && udid != "" {
		persistentDriver.CloseUDID(udid)
	}
	if existing != nil {
		existing.Close()
	}
}

func (h *AxTreeHub) maybeRestartIosBridgeAndRetry(target AxSessionTarget, current *AxSnapshotResult) *AxSnapshotResult {
	if current == nil || !isEmptyIosAxRoot(current.Elements) || target.UDID == "" {
		return current
	}
	udidKey := strings.ToUpper(target.UDID)
	now := h.now()
	h.mu.Lock()
	last := h.bridgeRestartAt[udidKey]
	if !last.IsZero() && now.Sub(last) < iosBridgeRestartCooldown {
		h.mu.Unlock()
		return current
	}
	h.bridgeRestartAt[udidKey] = now
	restartFn := h.restartBridgeFn
	runner := h.runner
	h.mu.Unlock()

	var restartErr error
	if restartFn != nil {
		restartErr = restartFn(target.UDID)
	} else {
		restartErr = restartIosCoreSimulatorBridge(runner, target.UDID)
	}
	if restartErr != nil {
		return current
	}

	h.resetIosConnections(target.SessionID, target.UDID)
	for _, delay := range iosBridgeRecoveryDelays {
		h.sleep(delay)
		retryResult, retryErr := h.captureIosSnapshot(target)
		if retryErr == nil && retryResult != nil {
			if !isEmptyIosAxRoot(retryResult.Elements) && len(retryResult.Elements) > 0 {
				return retryResult
			}
			current = retryResult
		}
	}
	return current
}

var adaptiveSettlePollScheduleMs = []int{25, 50, 100}

func adaptivePollIntervalMs(attempt int, overrideMs int) int {
	if overrideMs > 0 {
		return overrideMs
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(adaptiveSettlePollScheduleMs) {
		return adaptiveSettlePollScheduleMs[len(adaptiveSettlePollScheduleMs)-1]
	}
	return adaptiveSettlePollScheduleMs[attempt]
}

func (h *AxTreeHub) now() time.Time {
	if h != nil && h.nowFn != nil {
		return h.nowFn()
	}
	return time.Now()
}

func (h *AxTreeHub) sleep(d time.Duration) {
	if d <= 0 {
		return
	}
	if h != nil && h.sleepFn != nil {
		h.sleepFn(d)
		return
	}
	time.Sleep(d)
}

func (h *AxTreeHub) cacheTTLOrDefault() time.Duration {
	if h != nil && h.cacheTTL > 0 {
		return h.cacheTTL
	}
	return defaultAxCacheTTL
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func LogicalScreenForTarget(target AxSessionTarget) (int, int) {
	if target.Platform != "ios" {
		return target.Width, target.Height
	}
	scale := 3
	if strings.Contains(strings.ToLower(target.DeviceName), "ipad") {
		scale = 2
	}
	return target.Width / scale, target.Height / scale
}

func inferSnapshotSpace(elements []AxElement, target AxSessionTarget) (int, int) {
	if len(elements) > 0 {
		first := elements[0]
		if first.Frame.W >= 200 && first.Frame.H >= 200 &&
			(first.Role == "AXApplication" || (first.Frame.X == 0 && first.Frame.Y == 0)) {
			return int(first.Frame.W), int(first.Frame.H)
		}
	}
	return LogicalScreenForTarget(target)
}

func elementToResolvedPoint(element AxElement, spaceWidth, spaceHeight int, refOverride string) *ResolvedRefPoint {
	frame := element.Frame
	absX := frame.X + frame.W/2
	absY := frame.Y + frame.H/2
	spaceW := spaceWidth
	if spaceW <= 0 {
		spaceW = 1
	}
	spaceH := spaceHeight
	if spaceH <= 0 {
		spaceH = 1
	}
	rect := NormalizedRect{
		X: clamp01(frame.X / float64(spaceW)),
		Y: clamp01(frame.Y / float64(spaceH)),
		W: clamp01(frame.W / float64(spaceW)),
		H: clamp01(frame.H / float64(spaceH)),
	}
	label := strings.TrimSpace(element.Label)
	if label == "" {
		label = strings.TrimSpace(element.Value)
	}
	if label == "" {
		label = strings.TrimSpace(element.Identifier)
	}
	if label == "" {
		label = element.Role
	}
	ref := element.Ref
	if refOverride != "" {
		ref = refOverride
	}
	elCopy := element
	return &ResolvedRefPoint{
		Ref:     ref,
		Frame:   frame,
		X:       clamp01(absX / float64(spaceW)),
		Y:       clamp01(absY / float64(spaceH)),
		Rect:    rect,
		Label:   label,
		AbsX:    int(math.Round(absX)),
		AbsY:    int(math.Round(absY)),
		Element: &elCopy,
	}
}

func (h *AxTreeHub) RegisterTarget(target AxSessionTarget) {
	h.mu.Lock()
	h.targets[target.SessionID] = target
	h.mu.Unlock()
}

func (h *AxTreeHub) lookupTarget(sessionID string) (AxSessionTarget, error) {
	h.mu.Lock()
	target, ok := h.targets[sessionID]
	h.mu.Unlock()
	if ok {
		return target, nil
	}
	if h.resolveTargetFn != nil {
		resolved, err := h.resolveTargetFn(sessionID)
		if err == nil && resolved != nil {
			h.RegisterTarget(*resolved)
			return *resolved, nil
		}
	}
	return AxSessionTarget{}, fmt.Errorf(`No accessibility target registered for session "%s".`, sessionID)
}

func (h *AxTreeHub) getIosChannel(target AxSessionTarget) *IosAxChannel {
	h.mu.Lock()
	existing := h.iosChannels[target.SessionID]
	h.mu.Unlock()
	if existing != nil && existing.IsAlive() {
		return existing
	}
	if existing != nil {
		existing.Close()
		h.mu.Lock()
		delete(h.iosChannels, target.SessionID)
		h.mu.Unlock()
	}
	created := h.createIos(target.UDID)
	if created == nil {
		return nil
	}
	h.mu.Lock()
	h.iosChannels[target.SessionID] = created
	h.mu.Unlock()
	return created
}

func (h *AxTreeHub) CaptureSnapshot(target AxSessionTarget) (*AxSnapshotResult, error) {
	targetCopy := target
	h.RegisterTarget(targetCopy)
	var result *AxSnapshotResult
	var err error
	if target.Platform == "ios" {
		result, err = h.captureIosSnapshot(targetCopy)
		for attempt := 0; attempt < 3 && err != nil && strings.Contains(err.Error(), "process exited"); attempt++ {
			h.mu.Lock()
			if ch := h.iosChannels[targetCopy.SessionID]; ch != nil && !ch.IsAlive() {
				delete(h.iosChannels, targetCopy.SessionID)
				ch.Close()
			}
			h.mu.Unlock()
			h.sleep(time.Duration(250*(1<<attempt)) * time.Millisecond)
			result, err = h.captureIosSnapshot(targetCopy)
		}
		if err == nil && result != nil && len(result.Elements) <= 1 && targetCopy.UDID != "" {
			h.mu.Lock()
			persistentDriver := h.iosPersistentDriver
			h.mu.Unlock()
			if persistentDriver != nil {
				persistentDriver.CloseUDID(targetCopy.UDID)
			}
			h.sleep(200 * time.Millisecond)
			if retryResult, retryErr := h.captureIosSnapshot(targetCopy); retryErr == nil && retryResult != nil {
				result = retryResult
			}
			// If iOS CoreSimulatorBridge wedged at boot (common on iOS 26.4 when an
			// AX client connects before SpringBoard finishes AX init), kAXPRequestFrontMostApp
			// returns nil and we only get an empty unlabeled 0x0 AXApplication root.
			// Restart the bridge once (with a cooldown) and reattach to recover the tree.
			result = h.maybeRestartIosBridgeAndRetry(targetCopy, result)
		}
	} else {
		result, err = h.captureAndroidSnapshot(targetCopy)
	}
	if err != nil {
		return nil, err
	}
	if result.Elements == nil {
		result.Elements = []AxElement{}
	}
	if target.Platform == "ios" && targetCopy.UDID != "" && len(result.Elements) <= 1 {
		// A SpringBoard alert (e.g. the notification prompt) covers the app and
		// leaves only an empty AXApplication; try fast AXP HitTest first, then
		// fall back to screenshot OCR.
		if overlay, ovErr := h.ProbeIosOverlay(targetCopy); ovErr == nil && overlay != nil && overlay.IsSpringBoard && len(overlay.Elements) > 0 {
			nextIdx := len(result.Elements) + 1
			for _, el := range overlay.Elements {
				el.Ref = fmt.Sprintf("@e%d", nextIdx)
				nextIdx++
				result.Elements = append(result.Elements, el)
			}
			result.RootPid = overlay.RootPid
			result.IsSpringBoard = true
		} else if boxes, ocrErr := ocrCaptureFn(targetCopy.UDID); ocrErr == nil && isSystemAlertOcr(boxes) {
			w, h := LogicalScreenForTarget(targetCopy)
			result.Elements = append(result.Elements, ocrBoxesToElements(boxes, w, h, len(result.Elements)+1)...)
		}
	}
	if target.Platform == "ios" && targetCopy.UDID != "" {
		fgApp := targetCopy.ForegroundApp
		if fgApp == "" && len(result.Elements) > 0 && strings.EqualFold(result.Elements[0].Label, "Safari") {
			fgApp = "com.apple.mobilesafari"
		}
		if fgApp == "com.apple.mobilesafari" || len(result.Elements) <= 12 {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			webEls, webErr := CaptureIosWebElements(ctx, targetCopy.UDID, fgApp, targetCopy.Width, targetCopy.Height)
			cancel()
			if webErr == nil && len(webEls) > 0 {
				nextIdx := len(result.Elements) + 1
				for _, el := range webEls {
					el.Ref = fmt.Sprintf("@e%d", nextIdx)
					nextIdx++
					result.Elements = append(result.Elements, el)
				}
			}
		}
	}
	refs := map[string]AxElement{}
	for _, el := range result.Elements {
		refs[el.Ref] = el
	}
	spaceW, spaceH := inferSnapshotSpace(result.Elements, targetCopy)
	capturedAt := h.now()
	h.mu.Lock()
	h.snapshots[target.SessionID] = &cachedSnapshot{
		refs:        refs,
		elements:    append([]AxElement{}, result.Elements...),
		spaceWidth:  spaceW,
		spaceHeight: spaceH,
		capturedAt:  capturedAt,
		elapsedMs:   result.ElapsedMs,
		fresh:       true,
	}
	h.mu.Unlock()
	return result, nil
}

// HasFreshSnapshot reports whether sessionID has a non-invalidated cached
// accessibility snapshot within the short-TTL reuse window (default 300ms).
func (h *AxTreeHub) HasFreshSnapshot(sessionID string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	cached := h.snapshots[sessionID]
	fresh := cached != nil && cached.fresh && !cached.capturedAt.IsZero() && h.now().Sub(cached.capturedAt) <= h.cacheTTLOrDefault()
	h.mu.Unlock()
	return fresh
}

// GetFreshSnapshot returns a copy of the cached snapshot if it is still within
// the short-TTL reuse window and has not been invalidated by a mutating action.
func (h *AxTreeHub) GetFreshSnapshot(sessionID string) (*AxSnapshotResult, bool) {
	if h == nil {
		return nil, false
	}
	h.mu.Lock()
	cached := h.snapshots[sessionID]
	if cached == nil || !cached.fresh || cached.capturedAt.IsZero() || h.now().Sub(cached.capturedAt) > h.cacheTTLOrDefault() {
		h.mu.Unlock()
		return nil, false
	}
	elements := append([]AxElement{}, cached.elements...)
	elapsed := cached.elapsedMs
	h.mu.Unlock()
	return &AxSnapshotResult{OK: true, ElapsedMs: elapsed, Elements: elements}, true
}

// CaptureSnapshotOrCached returns a fresh cached snapshot when available within
// the short-TTL window, falling back to a live AX tree dump otherwise.
func (h *AxTreeHub) CaptureSnapshotOrCached(target AxSessionTarget) (*AxSnapshotResult, error) {
	h.RegisterTarget(target)
	if cached, ok := h.GetFreshSnapshot(target.SessionID); ok {
		return cached, nil
	}
	return h.CaptureSnapshot(target)
}

// InvalidateSnapshotCache marks sessionID's cached AX tree stale so subsequent
// selector lookups or cached snapshot reads perform a fresh dump. Last elements
// and @refs remain retained for diffing and explicit ref resolution.
func (h *AxTreeHub) InvalidateSnapshotCache(sessionID string) {
	if h == nil || sessionID == "" {
		return
	}
	h.mu.Lock()
	if cached := h.snapshots[sessionID]; cached != nil {
		cached.fresh = false
	}
	h.mu.Unlock()
}

// ProbeIosOverlay uses the persistent ios-driver's AXP HitTest probe to detect
// a SpringBoard overlay sitting on top of the frontmost app without taking a
// screenshot or running OCR.
func (h *AxTreeHub) ProbeIosOverlay(target AxSessionTarget) (*AxSnapshotResult, error) {
	if target.Platform != "ios" || target.UDID == "" {
		return nil, fmt.Errorf("iOS overlay probe requires an iOS simulator UDID.")
	}
	h.mu.Lock()
	persistentDriver := h.iosPersistentDriver
	h.mu.Unlock()
	if persistentDriver == nil {
		return nil, fmt.Errorf("iOS persistent driver is unavailable.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	return persistentDriver.ProbeOverlay(ctx, target.UDID)
}

func (h *AxTreeHub) captureIosSnapshot(target AxSessionTarget) (*AxSnapshotResult, error) {
	if target.UDID == "" {
		return nil, fmt.Errorf("iOS simulator UDID is not available for this session.")
	}
	h.mu.Lock()
	persistentDriver := h.iosPersistentDriver
	h.mu.Unlock()
	if persistentDriver != nil {
		if result, err := persistentDriver.Dump(context.Background(), target.UDID); err == nil && result != nil {
			if result.Elements == nil {
				result.Elements = []AxElement{}
			}
			result.OK = true
			return result, nil
		}
	}
	channel := h.getIosChannel(target)
	if channel == nil {
		return nil, fmt.Errorf("iOS accessibility helper (ios-ax-tree) is unavailable on this host.")
	}
	result, err := channel.Snapshot()
	if err != nil {
		if !channel.IsAlive() {
			h.mu.Lock()
			delete(h.iosChannels, target.SessionID)
			h.mu.Unlock()
		}
		return nil, err
	}
	return result, nil
}

func (h *AxTreeHub) dumpAndroid(serial string) (string, error) {
	if h.dumpAndroidXml != nil {
		return h.dumpAndroidXml(serial)
	}
	runner := h.runner
	if runner == nil {
		runner = NewExecCommandRunner()
	}
	adb := resolveAdbBinary(runner, h.config)
	if adb == "" {
		adb = "adb"
	}
	out, err := runner.Run(adb, []string{"-s", serial, "exec-out", "uiautomator", "dump", "/dev/tty"}, CommandOptions{TimeoutMs: 15000})
	if err != nil {
		return "", fmt.Errorf("Android uiautomator dump failed: %v", err)
	}
	return out.StdoutText, nil
}

func (h *AxTreeHub) dumpAndroidWithDriver(serial string) (string, error) {
	if h.dumpAndroidDriver != nil {
		return h.dumpAndroidDriver(serial)
	}
	if h.androidDriver != nil {
		return h.androidDriver.Dump(serial)
	}
	return "", fmt.Errorf("Android accessibility driver is unavailable.")
}

func (h *AxTreeHub) captureAndroidSnapshot(target AxSessionTarget) (*AxSnapshotResult, error) {
	serial := target.Serial
	if serial == "" {
		serial = target.UDID
	}
	if serial == "" {
		return nil, fmt.Errorf("Android emulator serial is not available for this session.")
	}
	started := time.Now()

	if raw, err := h.dumpAndroidWithDriver(serial); err == nil {
		if elements, parseErr := ParseAndroidDriverJSON(raw); parseErr == nil {
			elapsed := math.Round(float64(time.Since(started).Microseconds())/10) / 100
			return &AxSnapshotResult{OK: true, ElapsedMs: elapsed, Elements: elements}, nil
		}
	}

	raw, err := h.dumpAndroid(serial)
	if err != nil {
		return nil, err
	}
	elements := ParseAndroidUiAutomatorXML(raw)
	elapsed := math.Round(float64(time.Since(started).Microseconds())/10) / 100
	return &AxSnapshotResult{OK: true, ElapsedMs: elapsed, Elements: elements}, nil
}

func (h *AxTreeHub) GetLastElements(sessionID string) []AxElement {
	h.mu.Lock()
	defer h.mu.Unlock()
	cached := h.snapshots[sessionID]
	if cached == nil {
		return nil
	}
	return append([]AxElement{}, cached.elements...)
}

func (h *AxTreeHub) GetCachedSpace(sessionID string) (int, int, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	cached := h.snapshots[sessionID]
	if cached == nil {
		return 0, 0, false
	}
	return cached.spaceWidth, cached.spaceHeight, true
}

func (h *AxTreeHub) ResolveRef(sessionID, rawRef string) *ResolvedRefPoint {
	h.mu.Lock()
	defer h.mu.Unlock()
	cached := h.snapshots[sessionID]
	if cached == nil {
		return nil
	}
	trimmed := strings.TrimSpace(rawRef)
	if trimmed == "" {
		return nil
	}
	normalized := trimmed
	if !strings.HasPrefix(normalized, "@") {
		normalized = "@" + normalized
	}
	element, ok := cached.refs[trimmed]
	if !ok {
		element, ok = cached.refs[normalized]
	}
	if !ok {
		return nil
	}
	ref := normalized
	if _, ok := cached.refs[trimmed]; ok {
		ref = trimmed
	}
	return elementToResolvedPoint(element, cached.spaceWidth, cached.spaceHeight, ref)
}

func selectorRoleBoost(candidate AxElement, actionHint string) int {
	role := stripAxRolePrefix(candidate.Role)
	hint := strings.ToLower(strings.TrimSpace(actionHint))
	if hint == "fill" {
		switch role {
		case "textfield", "securetextfield", "searchfield", "textview", "combobox", "edittext":
			return 24
		case "statictext", "heading", "group":
			return -8
		}
		return 0
	}
	if hint == "tap" || hint == "click" || hint == "longpress" {
		switch role {
		case "button", "link", "tab", "menuitem", "switch", "checkbox", "radio":
			return 4
		case "genericelement":
			if candidate.Traits != 0 {
				return 4
			}
			return 0
		case "statictext":
			return -2
		}
		return 0
	}
	return 0
}

func (h *AxTreeHub) ResolveSelector(sessionID, rawSelector string, options ...MatchSelectorOptions) *ResolvedRefPoint {
	h.mu.Lock()
	defer h.mu.Unlock()
	cached := h.snapshots[sessionID]
	if cached == nil {
		return nil
	}
	parsed := ParseSelector(rawSelector)
	if parsed.Kind == "ref" {
		h.mu.Unlock()
		result := h.ResolveRef(sessionID, parsed.Ref)
		h.mu.Lock()
		return result
	}
	exact := false
	actionHint := ""
	if len(options) > 0 {
		exact = options[0].Exact
		actionHint = options[0].ActionHint
	}
	matches := FindParsedElements(cached.elements, parsed, MatchSelectorOptions{Exact: exact})
	if len(matches) == 0 {
		return nil
	}
	best := matches[0]
	bestScore := -1 << 30
	for _, candidate := range matches {
		hasSize := candidate.Frame.W > 0 && candidate.Frame.H > 0
		cx := candidate.Frame.X + candidate.Frame.W/2
		cy := candidate.Frame.Y + candidate.Frame.H/2
		onscreen := 0
		if hasSize && cx >= 0 && cx <= float64(cached.spaceWidth) && cy >= 0 && cy <= float64(cached.spaceHeight) {
			onscreen = 64
		}
		visible := 0
		if hasSize {
			visible = 32
		}
		enabled := 0
		if candidate.Enabled {
			enabled = 16
		}
		exactBoost := 0
		if MatchesParsedSelector(candidate, parsed, MatchSelectorOptions{Exact: true}) {
			exactBoost = 8
		}
		roleBoost := selectorRoleBoost(candidate, actionHint)
		score := onscreen + visible + enabled + exactBoost + roleBoost
		if score >= bestScore {
			best = candidate
			bestScore = score
		}
	}
	return elementToResolvedPoint(best, cached.spaceWidth, cached.spaceHeight, "")
}

func (h *AxTreeHub) WaitForCondition(sessionID string, target *AxSessionTarget, options WaitForConditionOptions) (*AxWaitResult, error) {
	hasText := options.Text != ""
	hasAbsent := options.Absent != ""
	hasSelector := strings.TrimSpace(options.Selector) != ""
	if !hasText && !hasAbsent && !hasSelector {
		return nil, fmt.Errorf(`waitForCondition requires at least one of "text", "absent", or "selector".`)
	}
	var resolvedTarget AxSessionTarget
	if target != nil {
		resolvedTarget = *target
		h.RegisterTarget(resolvedTarget)
	} else {
		var err error
		resolvedTarget, err = h.lookupTarget(sessionID)
		if err != nil {
			return nil, err
		}
	}
	if resolvedTarget.SessionID == "" {
		resolvedTarget.SessionID = sessionID
	}
	timeoutMs := options.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultWaitTimeoutMs
	}
	var textParsed, absentParsed, selectorParsed *ParsedSelector
	if hasText {
		p := ParseSelector("text=" + options.Text)
		textParsed = &p
	}
	if hasAbsent {
		p := ParseSelector("text=" + options.Absent)
		absentParsed = &p
	}
	if hasSelector {
		p := ParseSelector(options.Selector)
		selectorParsed = &p
	}
	startedAt := h.now()
	deadline := startedAt.Add(time.Duration(timeoutMs) * time.Millisecond)
	lastCount := 0
	var lastElements []AxElement
	pollAttempt := 0
	for {
		snapshot, err := h.CaptureSnapshot(resolvedTarget)
		if err != nil {
			return nil, err
		}
		lastCount = len(snapshot.Elements)
		lastElements = snapshot.Elements
		matched := true
		var matchedElement *AxElement
		if textParsed != nil {
			textMatches := FindParsedElements(snapshot.Elements, *textParsed, MatchSelectorOptions{Exact: options.Exact})
			if len(textMatches) == 0 {
				matched = false
			} else {
				el := textMatches[0]
				matchedElement = &el
			}
		}
		if matched && absentParsed != nil {
			absentMatches := FindParsedElements(snapshot.Elements, *absentParsed, MatchSelectorOptions{Exact: options.Exact})
			if len(absentMatches) > 0 {
				matched = false
			}
		}
		if matched && selectorParsed != nil {
			selectorMatches := FindParsedElements(snapshot.Elements, *selectorParsed, MatchSelectorOptions{Exact: options.Exact})
			if len(selectorMatches) == 0 {
				matched = false
			} else {
				el := selectorMatches[0]
				matchedElement = &el
			}
		}
		elapsedMs := float64(h.now().Sub(startedAt).Milliseconds())
		if matched {
			result := &AxWaitResult{
				OK:        true,
				Matched:   true,
				ElapsedMs: elapsedMs,
				Elements:  snapshot.Elements,
				Element:   matchedElement,
			}
			return result, nil
		}
		if options.OnPollMiss != nil {
			if options.OnPollMiss(snapshot.Elements) {
				left := deadline.Sub(h.now())
				if left > 0 {
					sleep := 120 * time.Millisecond
					if left < sleep {
						sleep = left
					}
					h.sleep(sleep)
					pollAttempt = 0
					continue
				}
			}
		}
		remaining := deadline.Sub(h.now())
		if remaining <= 0 {
			parts := []string{}
			if hasText {
				encoded, _ := marshalJSON(options.Text)
				parts = append(parts, "text="+string(encoded))
			}
			if hasAbsent {
				encoded, _ := marshalJSON(options.Absent)
				parts = append(parts, "absent="+string(encoded))
			}
			if hasSelector {
				encoded, _ := marshalJSON(options.Selector)
				parts = append(parts, "selector="+string(encoded))
			}
			return nil, &AxWaitTimeoutError{
				Message:          fmt.Sprintf("Timed out after %dms waiting for %s.", timeoutMs, strings.Join(parts, " and ")),
				ElapsedMs:        float64(h.now().Sub(startedAt).Milliseconds()),
				LastElementCount: lastCount,
				LastElements:     lastElements,
			}
		}
		sleepMs := adaptivePollIntervalMs(pollAttempt, options.PollIntervalMs)
		pollAttempt++
		if remaining < time.Duration(sleepMs)*time.Millisecond {
			sleepMs = int(remaining / time.Millisecond)
			if sleepMs < 1 {
				sleepMs = 1
			}
		}
		h.sleep(time.Duration(sleepMs) * time.Millisecond)
	}
}

func (h *AxTreeHub) WaitForIdle(sessionID string, target *AxSessionTarget, timeoutMs, quietMs, pollMs int) (*AxWaitResult, error) {
	var resolvedTarget AxSessionTarget
	if target != nil {
		resolvedTarget = *target
		h.RegisterTarget(resolvedTarget)
	} else {
		var err error
		resolvedTarget, err = h.lookupTarget(sessionID)
		if err != nil {
			return nil, err
		}
	}
	if resolvedTarget.SessionID == "" {
		resolvedTarget.SessionID = sessionID
	}
	if timeoutMs <= 0 {
		timeoutMs = defaultWaitTimeoutMs
	}
	if quietMs <= 0 {
		quietMs = 300
	}
	startedAt := h.now()
	deadline := startedAt.Add(time.Duration(timeoutMs) * time.Millisecond)
	prev, err := h.CaptureSnapshot(resolvedTarget)
	if err != nil {
		return nil, err
	}
	stableSince := h.now()
	pollAttempt := 0
	for {
		remaining := deadline.Sub(h.now())
		if remaining <= 0 {
			return nil, &AxWaitTimeoutError{
				Message:          fmt.Sprintf("Timed out after %dms waiting for idle.", timeoutMs),
				ElapsedMs:        float64(h.now().Sub(startedAt).Milliseconds()),
				LastElementCount: len(prev.Elements),
				LastElements:     prev.Elements,
			}
		}
		waitStep := adaptivePollIntervalMs(pollAttempt, pollMs)
		pollAttempt++
		if remMs := int(remaining / time.Millisecond); remMs < waitStep {
			waitStep = remMs
		}
		if waitStep > 0 {
			h.sleep(time.Duration(waitStep) * time.Millisecond)
		}
		next, err := h.CaptureSnapshot(resolvedTarget)
		if err != nil {
			return nil, err
		}
		stepDiff := DiffSnapshots(prev.Elements, next.Elements)
		if IsDiffEmpty(stepDiff) {
			prev = next
			if int(h.now().Sub(stableSince).Milliseconds()) >= quietMs {
				return &AxWaitResult{
					OK:        true,
					Matched:   true,
					ElapsedMs: float64(h.now().Sub(startedAt).Milliseconds()),
					Elements:  next.Elements,
				}, nil
			}
		} else {
			prev = next
			stableSince = h.now()
			pollAttempt = 0
		}
	}
}

func (h *AxTreeHub) SettleSnapshot(sessionID string, target *AxSessionTarget, options SettleSnapshotOptions) (*SettleSnapshotResult, error) {
	var resolvedTarget AxSessionTarget
	if target != nil {
		resolvedTarget = *target
		h.RegisterTarget(resolvedTarget)
	} else {
		var err error
		resolvedTarget, err = h.lookupTarget(sessionID)
		if err != nil {
			return nil, err
		}
	}
	if resolvedTarget.SessionID == "" {
		resolvedTarget.SessionID = sessionID
	}
	baseline := options.BeforeElements
	if baseline == nil {
		baseline = h.GetLastElements(resolvedTarget.SessionID)
		if baseline == nil {
			baseline = []AxElement{}
		}
	}
	quietMs := options.QuietMs
	if quietMs < 0 {
		quietMs = 0
	}
	timeoutMs := options.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = defaultSettleTimeout
	}
	deadline := h.now().Add(time.Duration(timeoutMs) * time.Millisecond)
	prev, err := h.CaptureSnapshot(resolvedTarget)
	if err != nil {
		return nil, err
	}
	stableSince := h.now()
	consecutiveStable := 0
	pollAttempt := 0
	for {
		remaining := deadline.Sub(h.now())
		if remaining <= 0 {
			return &SettleSnapshotResult{
				Snapshot: prev,
				Diff:     DiffSnapshots(baseline, prev.Elements),
				Settled:  false,
			}, nil
		}
		waitStep := adaptivePollIntervalMs(pollAttempt, options.PollIntervalMs)
		pollAttempt++
		if quietMs > 0 && quietMs < waitStep {
			waitStep = quietMs
		}
		if remMs := int(remaining / time.Millisecond); remMs < waitStep {
			waitStep = remMs
		}
		if waitStep > 0 {
			h.sleep(time.Duration(waitStep) * time.Millisecond)
		}
		next, err := h.CaptureSnapshot(resolvedTarget)
		if err != nil {
			return nil, err
		}
		stepDiff := DiffSnapshots(prev.Elements, next.Elements)
		if IsDiffEmpty(stepDiff) {
			consecutiveStable++
			prev = next
			if consecutiveStable >= 1 && int(h.now().Sub(stableSince).Milliseconds()) >= quietMs {
				return &SettleSnapshotResult{
					Snapshot: next,
					Diff:     DiffSnapshots(baseline, next.Elements),
					Settled:  true,
				}, nil
			}
		} else {
			prev = next
			stableSince = h.now()
			consecutiveStable = 0
			pollAttempt = 0
		}
	}
}

// ResetIosChannel drops the session's AX helper (keeping its target) so the next
// snapshot respawns it against the current simulator userspace.
func (h *AxTreeHub) ResetIosChannel(sessionID string) {
	h.mu.Lock()
	ch := h.iosChannels[sessionID]
	delete(h.iosChannels, sessionID)
	delete(h.snapshots, sessionID)
	h.mu.Unlock()
	if ch != nil {
		ch.Close()
	}
}

func (h *AxTreeHub) StopSession(sessionID string) {
	h.mu.Lock()
	target, hasTarget := h.targets[sessionID]
	delete(h.snapshots, sessionID)
	delete(h.targets, sessionID)
	channel := h.iosChannels[sessionID]
	delete(h.iosChannels, sessionID)
	androidDriver := h.androidDriver
	iosPersistentDriver := h.iosPersistentDriver
	closeIosUDID := ""
	if hasTarget && target.Platform == "ios" && target.UDID != "" {
		inUse := false
		for _, other := range h.targets {
			if other.Platform == "ios" && other.UDID == target.UDID {
				inUse = true
				break
			}
		}
		if !inUse {
			closeIosUDID = target.UDID
		}
	}
	closeSerial := ""
	if hasTarget && target.Platform == "android" && androidDriver != nil {
		serial := target.Serial
		if serial == "" {
			serial = target.UDID
		}
		if serial != "" {
			inUse := false
			for _, other := range h.targets {
				otherSerial := other.Serial
				if otherSerial == "" {
					otherSerial = other.UDID
				}
				if other.Platform == "android" && otherSerial == serial {
					inUse = true
					break
				}
			}
			if !inUse {
				closeSerial = serial
			}
		}
	}
	h.mu.Unlock()
	if channel != nil {
		channel.Close()
	}
	if closeSerial != "" && androidDriver != nil {
		androidDriver.CloseSerial(closeSerial)
	}
	if closeIosUDID != "" && iosPersistentDriver != nil {
		iosPersistentDriver.CloseUDID(closeIosUDID)
	}
}

func (h *AxTreeHub) CloseAll() {
	h.mu.Lock()
	channels := make([]*IosAxChannel, 0, len(h.iosChannels))
	for _, channel := range h.iosChannels {
		channels = append(channels, channel)
	}
	androidDriver := h.androidDriver
	iosPersistentDriver := h.iosPersistentDriver
	h.snapshots = map[string]*cachedSnapshot{}
	h.targets = map[string]AxSessionTarget{}
	h.iosChannels = map[string]*IosAxChannel{}
	h.mu.Unlock()
	for _, channel := range channels {
		channel.Close()
	}
	if androidDriver != nil {
		androidDriver.Close()
	}
	if iosPersistentDriver != nil {
		iosPersistentDriver.Close()
	}
}

// ensure syscall referenced on non-main packages is available for process signals.
var _ = syscall.SIGTERM
