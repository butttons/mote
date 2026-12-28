package cli

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/butttons/mote/apps/cli/internal/mcp"
)

// nonMCPRoutes classifies every daemon HTTP or WebSocket route in
// apps/cli/internal/daemon/server.go that is intentionally NOT exposed as an
// MCP tool, with a brief reason. Every server route must appear in either
// mcp.RouteCoverage() or nonMCPRoutes — zero overlap, zero unclassified routes,
// and zero stale entries.
var nonMCPRoutes = map[string]string{
	// Daemon config & static artifacts
	"/api/config":               "daemon settings read/written by web UI Settings panel and config.json",
	"/api/artifacts/:filename":  "binary static artifact download served for screenshots and recordings",

	// Host maintenance & lifecycle (CLI-only)
	"/api/host/recover": "destructive host recovery/maintenance command; run mote host recover",
	"/api/host/restart": "host daemon restart lifecycle command; run mote host restart",

	// Viewer streaming, thumbnails & galleries
	"/api/sessions/:id/stream":      "live MJPEG video stream consumed by the web viewer",
	"/api/sessions/:id/thumbnail":   "session preview PNG thumbnail consumed by the web viewer",
	"/api/sessions/:id/screenshots": "auto-screenshot gallery feed consumed by the web viewer",

	// Advanced / local-filesystem / raw-binary session routes
	"/api/sessions/:id/display-info":   "iOS display geometry metadata used by viewer and mote device display-info",
	"/api/sessions/:id/services":       "live iOS background-service toggle for slimmed simulators; advanced HTTP-only",
	"/api/sessions/:id/ensure":         "repo-local app bootstrap requiring caller mote.json & EAS CLI (mote ensure)",
	"/api/sessions/:id/install":        "local binary upload requiring caller filesystem access (mote install)",
	"/api/sessions/:id/install/:jobId": "async install job polling sub-route for POST /api/sessions/:id/install?async=true",
	"/api/sessions/:id/hot-reload":     "interactive local Xcode compiler + file watcher (mote dev --hot)",
	"/api/sessions/:id/files":          "local file upload requiring caller filesystem access (mote file push)",
	"/api/sessions/:id/container/file": "raw binary app-container file I/O (mote device container read|write)",

	// Recordings & cloud replay management (human / CI / web UI)
	"/api/recordings":                         "recording gallery list (web UI / CLI mote recordings)",
	"/api/recordings/storage":                 "recording disk usage stats (web UI / host storage)",
	"/api/recordings/prune-videos":            "recording video pruning (CLI mote recordings prune)",
	"/api/recordings/:id":                     "recording detail and deletion (web UI / CLI mote inspect & recordings delete)",
	"/api/recordings/:id/video":               "MP4 recording video stream and video-only delete (web UI / CLI)",
	"/api/recordings/:id/thumbnail":           "recording PNG thumbnail (web UI)",
	"/api/recordings/:id/thumb":               "legacy alias for /api/recordings/:id/thumbnail (web UI)",
	"/api/recordings/:id/logs":                "recording log lines (web UI / CLI mote inspect --logs)",
	"/api/recordings/:id/markers":             "recording timeline markers (web UI / CLI mote inspect)",
	"/api/recordings/:id/crashes":             "recording crash reports (web UI / CLI mote inspect)",
	"/api/recordings/:id/upload":              "enqueue S3/R2 recording storage offload (host storage backend)",
	"/api/recordings/:id/share":               "cloud replay upload and deletion (CLI mote share / web UI)",
	"/api/recordings/:id/share/jobs/:jobId":   "async cloud share job polling sub-route (web UI)",

	// WebSocket streams & interactive tunnels
	"WS /api/ws":                       "live host event stream consumed by the web viewer",
	"WS /api/ws/rpc":                   "persistent WebSocket RPC transport used internally by CLI and MCP clients",
	"WS /api/sessions/:id/video":       "H.264/WebCodecs live video stream consumed by the web viewer",
	"WS /api/sessions/:id/input":       "interactive viewer touch/key input stream consumed by the web viewer",
	"WS /api/sessions/:id/logs":        "live device log stream consumed by the web viewer",
	"WS /api/sessions/:id/activity":    "live session activity stream consumed by the web viewer",
	"WS /api/sessions/:id/forward":     "interactive reverse TCP port-forward tunnel binding local sockets (CLI mote forward)",
	"WS /api/sessions/:id/hot-reload":  "interactive Swift hot-reload status stream (CLI mote dev --hot)",
}

// cliMetaOrAliasCommands documents top-level CLI commands in cli.go / help.go
// that are host/local/meta utilities or aliases of a parityRegistry command.
var cliMetaOrAliasCommands = map[string]string{
	"doctor":      "local host environment/toolchain diagnostic",
	"host":        "host setup & lifecycle umbrella (init/start/pair/add/list/recover/restart)",
	"daemon":      "foreground embedded HTTP/WS daemon server",
	"up":          "alias for daemon",
	"attach":      "attach to an already-booted local simulator/emulator",
	"detach":      "alias for stop",
	"close":       "alias for stop",
	"ls":          "alias for status",
	"mcp":         "embedded stdio MCP server",
	"guide":       "embedded agent documentation",
	"skill":       "alias for guide",
	"telemetry":   "local telemetry preference",
	"update":      "binary self-updater from GitHub Releases",
	"upgrade":     "alias for update",
	"self-update": "alias for update",
	"click":       "alias for tap",
	"lock":        "device button shorthand (POST /api/sessions/:id/input)",
	"unlock":      "device button shorthand (POST /api/sessions/:id/input)",
	"back":        "device button shorthand (POST /api/sessions/:id/input)",
	"home":        "device button shorthand (POST /api/sessions/:id/input)",
	"location":    "shorthand for mote device location",
	"appearance":  "shorthand for mote device appearance",
}

// extractDaemonRoutes parses every HTTP and WebSocket route registered in
// apps/cli/internal/daemon/server.go directly from source.
func extractDaemonRoutes(t *testing.T) (httpRoutes map[string]bool, wsRoutes map[string]bool) {
	t.Helper()
	serverSrcBytes, err := os.ReadFile("../../internal/daemon/server.go")
	if err != nil {
		t.Fatalf("failed to read daemon/server.go: %v", err)
	}
	serverSrc := string(serverSrcBytes)

	httpRoutes = map[string]bool{}
	wsRoutes = map[string]bool{}

	// --- 1. handleAPI ---
	handleAPIStart := strings.Index(serverSrc, "func (s *daemonServer) handleAPI(")
	if handleAPIStart < 0 {
		t.Fatal("could not locate handleAPI in daemon/server.go")
	}
	handleAPIEnd := strings.Index(serverSrc[handleAPIStart:], "\nfunc (s *daemonServer) handleState(")
	if handleAPIEnd < 0 {
		t.Fatal("could not locate end of handleAPI in daemon/server.go")
	}
	handleAPISrc := serverSrc[handleAPIStart : handleAPIStart+handleAPIEnd]

	// Top-level 2-segment routes: len(segments) == 2 && segments[1] == "<name>"
	reTop2 := regexp.MustCompile(`len\(segments\)\s*(?:==|>=)\s*2\s*&&\s*segments\[1\]\s*==\s*"([a-z-]+)"`)
	for _, m := range reTop2.FindAllStringSubmatch(handleAPISrc, -1) {
		httpRoutes["/api/"+m[1]] = true
	}
	// Top-level 3-segment static routes: len(segments) == 3 && segments[1] == "<a>" && segments[2] == "<b>"
	reTop3 := regexp.MustCompile(`len\(segments\)\s*==\s*3\s*&&\s*segments\[1\]\s*==\s*"([a-z-]+)"\s*&&\s*segments\[2\]\s*==\s*"([a-z-]+)"`)
	for _, m := range reTop3.FindAllStringSubmatch(handleAPISrc, -1) {
		httpRoutes["/api/"+m[1]+"/"+m[2]] = true
	}
	// /api/artifacts/:filename
	if strings.Contains(handleAPISrc, `len(segments) == 3 && segments[1] == "artifacts"`) {
		httpRoutes["/api/artifacts/:filename"] = true
	}
	// /api/sessions/:id (GET, PATCH, DELETE)
	if strings.Contains(handleAPISrc, `len(segments) >= 3 && segments[1] == "sessions"`) &&
		strings.Contains(handleAPISrc, `if len(segments) == 3 {`) {
		httpRoutes["/api/sessions/:id"] = true
	}

	// Session 4-segment sub-routes inside `switch segments[3]`.
	swStart := strings.Index(handleAPISrc, "switch segments[3] {")
	if swStart < 0 {
		t.Fatal("could not locate switch segments[3] in handleAPI")
	}
	swEnd := strings.Index(handleAPISrc[swStart:], `if len(segments) == 5 && segments[1] == "sessions"`)
	if swEnd < 0 {
		t.Fatal("could not locate end of switch segments[3] block in handleAPI")
	}
	swSrc := handleAPISrc[swStart : swStart+swEnd]
	reCaseLine := regexp.MustCompile(`(?m)^\t\t\tcase\s+(.+):$`)
	reQuoted := regexp.MustCompile(`"([a-z-]+)"`)
	for _, lineMatch := range reCaseLine.FindAllStringSubmatch(swSrc, -1) {
		for _, q := range reQuoted.FindAllStringSubmatch(lineMatch[1], -1) {
			httpRoutes["/api/sessions/:id/"+q[1]] = true
		}
	}

	// Session 5-segment sub-routes after switch segments[3].
	fiveSrc := handleAPISrc[swStart+swEnd:]
	reFive := regexp.MustCompile(`len\(segments\)\s*==\s*5\s*&&\s*segments\[1\]\s*==\s*"sessions"\s*&&\s*segments\[3\]\s*==\s*"([a-z-]+)"(?:\s*&&\s*([^\{]+))?`)
	for _, m := range reFive.FindAllStringSubmatch(fiveSrc, -1) {
		seg3 := m[1]
		if seg3 == "install" {
			httpRoutes["/api/sessions/:id/install/:jobId"] = true
			continue
		}
		subs := reQuoted.FindAllStringSubmatch(m[2], -1)
		if len(subs) == 0 {
			httpRoutes["/api/sessions/:id/"+seg3] = true
			continue
		}
		for _, sub := range subs {
			httpRoutes["/api/sessions/:id/"+seg3+"/"+sub[1]] = true
		}
	}

	// --- 2. handleState ---
	stateStart := strings.Index(serverSrc, "func (s *daemonServer) handleState(")
	if stateStart < 0 {
		t.Fatal("could not locate handleState in daemon/server.go")
	}
	stateEnd := strings.Index(serverSrc[stateStart:], "\nfunc (s *daemonServer) handleSessionState(")
	if stateEnd < 0 {
		t.Fatal("could not locate end of handleState in daemon/server.go")
	}
	stateSrc := serverSrc[stateStart : stateStart+stateEnd]
	if strings.Contains(stateSrc, "if len(segments) == 2") {
		httpRoutes["/api/state"] = true
	}
	if strings.Contains(stateSrc, "if len(segments) == 3") {
		httpRoutes["/api/state/:name"] = true
	}

	// --- 3. handleRecordings ---
	recStart := strings.Index(serverSrc, "func (s *daemonServer) handleRecordings(")
	if recStart < 0 {
		t.Fatal("could not locate handleRecordings in daemon/server.go")
	}
	recEnd := strings.Index(serverSrc[recStart:], "\nvar rangeHeaderRegex")
	if recEnd < 0 {
		t.Fatal("could not locate end of handleRecordings in daemon/server.go")
	}
	recSrc := serverSrc[recStart : recStart+recEnd]
	if strings.Contains(recSrc, "if len(segments) == 2") {
		httpRoutes["/api/recordings"] = true
	}
	reRec3 := regexp.MustCompile(`len\(segments\)\s*==\s*3\s*&&\s*segments\[2\]\s*==\s*"([a-z-]+)"`)
	for _, m := range reRec3.FindAllStringSubmatch(recSrc, -1) {
		httpRoutes["/api/recordings/"+m[1]] = true
	}
	if strings.Contains(recSrc, "if len(segments) == 3 {") {
		httpRoutes["/api/recordings/:id"] = true
	}
	reRecCase := regexp.MustCompile(`(?m)^\t\tcase\s+(.+):$`)
	for _, lineMatch := range reRecCase.FindAllStringSubmatch(recSrc, -1) {
		for _, q := range reQuoted.FindAllStringSubmatch(lineMatch[1], -1) {
			httpRoutes["/api/recordings/:id/"+q[1]] = true
		}
	}
	if strings.Contains(recSrc, `len(segments) == 6 && segments[3] == "share" && segments[4] == "jobs"`) {
		httpRoutes["/api/recordings/:id/share/jobs/:jobId"] = true
	}

	// --- 4. handleWS ---
	wsStart := strings.Index(serverSrc, "func (s *daemonServer) handleWS(")
	if wsStart < 0 {
		t.Fatal("could not locate handleWS in daemon/server.go")
	}
	wsEnd := strings.Index(serverSrc[wsStart:], "\nfunc (s *daemonServer) upgradeAndClient(")
	if wsEnd < 0 {
		t.Fatal("could not locate end of handleWS in daemon/server.go")
	}
	wsSrc := serverSrc[wsStart : wsStart+wsEnd]
	if strings.Contains(wsSrc, `len(segments) == 2 && segments[1] == "ws"`) {
		wsRoutes["WS /api/ws"] = true
	}
	if strings.Contains(wsSrc, `len(segments) == 3 && segments[1] == "ws" && segments[2] == "rpc"`) {
		wsRoutes["WS /api/ws/rpc"] = true
	}
	reWSKind := regexp.MustCompile(`kind\s*==\s*"([a-z-]+)"`)
	for _, m := range reWSKind.FindAllStringSubmatch(wsSrc, -1) {
		wsRoutes["WS /api/sessions/:id/"+m[1]] = true
	}

	// Sanity floor (guards against router refactors silently breaking extraction).
	if len(httpRoutes) < 65 {
		t.Fatalf("expected at least 65 HTTP routes extracted from daemon/server.go, got %d", len(httpRoutes))
	}
	if len(wsRoutes) < 8 {
		t.Fatalf("expected at least 8 WS routes extracted from daemon/server.go, got %d", len(wsRoutes))
	}
	return httpRoutes, wsRoutes
}

// expandParityHTTPRoutes parses all /api/... and WS /api/... routes from a
// parityRegistry HTTP field, expanding {a,b} brace expressions.
func expandParityHTTPRoutes(spec string) []string {
	reRoute := regexp.MustCompile(`(?:WS\s+)?/api/[a-zA-Z0-9_:{}/,-]+`)
	reBrace := regexp.MustCompile(`^([^{]*)\{([^}]+)\}(.*)$`)
	var out []string
	for _, match := range reRoute.FindAllString(spec, -1) {
		path := strings.TrimRight(strings.TrimSpace(match), ",.")
		if bm := reBrace.FindStringSubmatch(path); bm != nil {
			for _, opt := range strings.Split(bm[2], ",") {
				out = append(out, bm[1]+strings.TrimSpace(opt)+bm[3])
			}
		} else {
			out = append(out, path)
		}
	}
	return out
}

// extractDispatchedCLICommands parses the top-level `switch command {` block in cli.go.
func extractDispatchedCLICommands(t *testing.T) map[string]bool {
	t.Helper()
	srcBytes, err := os.ReadFile("cli.go")
	if err != nil {
		t.Fatalf("failed to read cli.go: %v", err)
	}
	src := string(srcBytes)
	swStart := strings.Index(src, "switch command {")
	if swStart < 0 {
		t.Fatal("could not locate switch command in cli.go")
	}
	swEnd := strings.Index(src[swStart:], "\nfunc runTelemetry(")
	if swEnd < 0 {
		t.Fatal("could not locate end of switch command in cli.go")
	}
	swSrc := src[swStart : swStart+swEnd]

	cmds := map[string]bool{}
	reCase := regexp.MustCompile(`(?m)^\tcase\s+(.+):$`)
	reQuoted := regexp.MustCompile(`"([a-z-]+)"`)
	for _, line := range reCase.FindAllStringSubmatch(swSrc, -1) {
		for _, q := range reQuoted.FindAllStringSubmatch(line[1], -1) {
			cmds[q[1]] = true
		}
	}
	if len(cmds) < 40 {
		t.Fatalf("expected at least 40 dispatched CLI commands in cli.go, got %d", len(cmds))
	}
	return cmds
}

func sortedBoolKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestHTTPAndMCPAPISurfaceZeroDrift enforces Cadence-style 100% zero-drift
// classification between daemon/server.go routes, mcp.RouteCoverage(), and
// nonMCPRoutes.
func TestHTTPAndMCPAPISurfaceZeroDrift(t *testing.T) {
	httpRoutes, wsRoutes := extractDaemonRoutes(t)
	allServerRoutes := map[string]bool{}
	for r := range httpRoutes {
		allServerRoutes[r] = true
	}
	for r := range wsRoutes {
		allServerRoutes[r] = true
	}

	// 1. Check mcp.ToolNames() has unique names.
	toolNames := map[string]bool{}
	for _, name := range mcp.ToolNames() {
		if toolNames[name] {
			t.Errorf("duplicate tool name in mcp.ToolNames(): %q", name)
		}
		toolNames[name] = true
	}

	// 2. Check mcp.RouteCoverage() has no duplicates, no empty route lists,
	// and matches mcp.ToolNames() 1:1.
	coverageTools := map[string]bool{}
	mcpRoutes := map[string]bool{}
	for _, entry := range mcp.RouteCoverage() {
		if entry.Tool == "" {
			t.Errorf("empty tool name in mcp.RouteCoverage()")
			continue
		}
		if coverageTools[entry.Tool] {
			t.Errorf("duplicate tool entry in mcp.RouteCoverage(): %q", entry.Tool)
		}
		coverageTools[entry.Tool] = true
		if len(entry.Routes) == 0 {
			t.Errorf("mcp.RouteCoverage() entry %q has zero routes", entry.Tool)
		}
		seenInTool := map[string]bool{}
		for _, r := range entry.Routes {
			if seenInTool[r] {
				t.Errorf("duplicate route %q within mcp.RouteCoverage() entry %q", r, entry.Tool)
			}
			seenInTool[r] = true
			mcpRoutes[r] = true
		}
	}

	for name := range toolNames {
		if !coverageTools[name] {
			t.Errorf("MCP tool %q exists in mcpToolDefinitions() but is missing from mcp.RouteCoverage()", name)
		}
	}
	for name := range coverageTools {
		if !toolNames[name] {
			t.Errorf("MCP tool %q is in mcp.RouteCoverage() but does not exist in mcpToolDefinitions()", name)
		}
	}

	// 3. Check nonMCPRoutes has non-empty reasons.
	for route, reason := range nonMCPRoutes {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("nonMCPRoutes entry %q must have a non-empty reason", route)
		}
	}

	// 4. Zero overlap between MCP-covered routes and nonMCPRoutes.
	for route := range mcpRoutes {
		if _, inNonMCP := nonMCPRoutes[route]; inNonMCP {
			t.Errorf("route %q is listed in BOTH mcp.RouteCoverage() and nonMCPRoutes", route)
		}
	}

	// 5. Zero stale entries: every route in mcp.RouteCoverage() and nonMCPRoutes
	// actually exists on daemon/server.go.
	for route := range mcpRoutes {
		if !allServerRoutes[route] {
			t.Errorf("stale route %q in mcp.RouteCoverage() not found in daemon/server.go", route)
		}
	}
	for route := range nonMCPRoutes {
		if !allServerRoutes[route] {
			t.Errorf("stale route %q in nonMCPRoutes not found in daemon/server.go", route)
		}
	}

	// 6. 100% classification: every server route is either MCP-covered or in nonMCPRoutes.
	var unclassified []string
	for _, route := range sortedBoolKeys(allServerRoutes) {
		if mcpRoutes[route] {
			continue
		}
		if _, excluded := nonMCPRoutes[route]; excluded {
			continue
		}
		unclassified = append(unclassified, route)
	}
	if len(unclassified) > 0 {
		t.Errorf("unclassified daemon routes in daemon/server.go (add to mcp.RouteCoverage() or nonMCPRoutes): %v", unclassified)
	}
}

// TestCLIAndParityRegistryZeroDrift verifies that parityRegistry, cli.go,
// help.go, mcp.RouteCoverage(), and daemon/server.go are 100% in sync.
func TestCLIAndParityRegistryZeroDrift(t *testing.T) {
	httpRoutes, wsRoutes := extractDaemonRoutes(t)
	allServerRoutes := map[string]bool{}
	for r := range httpRoutes {
		allServerRoutes[r] = true
	}
	for r := range wsRoutes {
		allServerRoutes[r] = true
	}

	dispatchedCLI := extractDispatchedCLICommands(t)
	helpSrc, err := os.ReadFile("help.go")
	if err != nil {
		t.Fatalf("failed to read help.go: %v", err)
	}

	// Build canonical MCP tool -> route set from mcp.RouteCoverage().
	mcpCoverageByTool := map[string]map[string]bool{}
	for _, entry := range mcp.RouteCoverage() {
		set := map[string]bool{}
		for _, r := range entry.Routes {
			set[r] = true
		}
		mcpCoverageByTool[entry.Tool] = set
	}

	seenNames := map[string]bool{}
	registeredCLI := map[string]bool{}
	registeredMCP := map[string]bool{}
	registryRoutesByMCP := map[string]map[string]bool{}

	for _, e := range parityRegistry {
		if strings.TrimSpace(e.Name) == "" {
			t.Errorf("parityRegistry contains an entry with empty Name")
		}
		if seenNames[e.Name] {
			t.Errorf("duplicate parityRegistry entry Name %q", e.Name)
		}
		seenNames[e.Name] = true

		if strings.TrimSpace(e.HTTP) == "" {
			t.Errorf("%s: HTTP route is required", e.Name)
		}
		expanded := expandParityHTTPRoutes(e.HTTP)
		if len(expanded) == 0 {
			t.Errorf("%s: HTTP field %q did not match any /api/... route", e.Name, e.HTTP)
		}
		for _, r := range expanded {
			if !allServerRoutes[r] {
				t.Errorf("%s: stale route %q in parityRegistry not found in daemon/server.go", e.Name, r)
			}
		}

		if e.CLI != "" {
			registeredCLI[e.CLI] = true
			if !dispatchedCLI[e.CLI] {
				t.Errorf("%s: CLI command %q is not dispatched in cli.go switch command", e.Name, e.CLI)
			}
		}
		if e.MCP != "" {
			registeredMCP[e.MCP] = true
			covRoutes, ok := mcpCoverageByTool[e.MCP]
			if !ok {
				t.Errorf("%s: MCP tool %q does not exist in mcp.RouteCoverage()", e.Name, e.MCP)
			} else {
				if registryRoutesByMCP[e.MCP] == nil {
					registryRoutesByMCP[e.MCP] = map[string]bool{}
				}
				for _, r := range expanded {
					registryRoutesByMCP[e.MCP][r] = true
					if !covRoutes[r] {
						t.Errorf("%s: parityRegistry maps MCP tool %q to %q, which is missing from mcp.RouteCoverage()", e.Name, e.MCP, r)
					}
				}
			}
		}
		if (e.CLI == "" || e.MCP == "") && strings.TrimSpace(e.Gap) == "" {
			t.Errorf("%s: missing CLI or MCP surface without a Gap reason", e.Name)
		}
		if e.CLI != "" && e.MCP != "" && e.Gap != "" {
			t.Errorf("%s: Gap set but both CLI and MCP surfaces exist; remove the stale Gap", e.Name)
		}
	}

	// Every MCP tool and every route in mcp.RouteCoverage() must be reflected in parityRegistry.
	for tool, covRoutes := range mcpCoverageByTool {
		if !registeredMCP[tool] {
			t.Errorf("MCP tool %q is not registered in parityRegistry (parity.go)", tool)
			continue
		}
		for r := range covRoutes {
			if !registryRoutesByMCP[tool][r] {
				t.Errorf("mcp.RouteCoverage() maps %q to %q, but parityRegistry does not record that route for %q", tool, r, tool)
			}
		}
	}

	// Check cliMetaOrAliasCommands has non-empty reasons and zero stale entries.
	for cmd, reason := range cliMetaOrAliasCommands {
		if strings.TrimSpace(reason) == "" {
			t.Errorf("cliMetaOrAliasCommands entry %q must have a non-empty reason", cmd)
		}
		if !dispatchedCLI[cmd] {
			t.Errorf("stale CLI command %q in cliMetaOrAliasCommands not dispatched in cli.go", cmd)
		}
	}

	// Every dispatched CLI command in cli.go must be in parityRegistry or cliMetaOrAliasCommands.
	for _, cmd := range sortedBoolKeys(dispatchedCLI) {
		if !registeredCLI[cmd] && cliMetaOrAliasCommands[cmd] == "" {
			t.Errorf("CLI command %q is dispatched in cli.go but not registered in parityRegistry or cliMetaOrAliasCommands", cmd)
		}
	}

	// Every command in help.go must be in parityRegistry or cliMetaOrAliasCommands.
	for _, m := range regexp.MustCompile(`(?m)^\t"([a-z-]+)": \{`).FindAllStringSubmatch(string(helpSrc), -1) {
		cmd := m[1]
		if !registeredCLI[cmd] && cliMetaOrAliasCommands[cmd] == "" {
			t.Errorf("CLI command %q has help in help.go but is not in parityRegistry or cliMetaOrAliasCommands", cmd)
		}
	}
}
