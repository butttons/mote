package cli

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/butttons/mote/apps/cli/internal/mcp"
)

func TestParityRegistryMatchesSurfaces(t *testing.T) {
	mainOnlySrc, err := os.ReadFile("cli.go")
	if err != nil {
		t.Fatal(err)
	}
	helpSrc, err := os.ReadFile("help.go")
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]bool{}
	for _, name := range mcp.ToolNames() {
		tools[name] = true
	}
	registeredMCP := map[string]bool{}
	registeredCLI := map[string]bool{}

	for _, e := range parityRegistry {
		if e.CLI != "" {
			registeredCLI[e.CLI] = true
			if !strings.Contains(string(mainOnlySrc), `"`+e.CLI+`"`) {
				t.Errorf("%s: CLI command %q is not dispatched at the top level in cli.go", e.Name, e.CLI)
			}
		}
		if e.MCP != "" {
			registeredMCP[e.MCP] = true
			if !tools[e.MCP] {
				t.Errorf("%s: MCP tool %q does not exist", e.Name, e.MCP)
			}
		}
		if (e.CLI == "" || e.MCP == "") && strings.TrimSpace(e.Gap) == "" {
			t.Errorf("%s: missing CLI or MCP surface without a Gap reason", e.Name)
		}
		if e.CLI != "" && e.MCP != "" && e.Gap != "" {
			t.Errorf("%s: Gap set but both surfaces exist; remove the stale Gap", e.Name)
		}
		if e.HTTP == "" {
			t.Errorf("%s: HTTP route is required", e.Name)
		}
	}
	for name := range tools {
		if !registeredMCP[name] {
			t.Errorf("MCP tool %q is not registered in parityRegistry (parity.go)", name)
		}
	}
	// Top-level CLI commands that have help text must be registered or be
	// explicitly host/meta commands that are not daemon capabilities.
	meta := map[string]bool{
		"doctor": true, "host": true, "daemon": true, "attach": true, "detach": true, "mcp": true,
		"guide": true, "skill": true, "telemetry": true, "update": true, "upgrade": true, "self-update": true,
		"share": true, "inspect": true, "press": true, "click": true, "unlock": true, "lock": true,
		"location": true, "appearance": true, "back": true, "home": true,
	}
	for _, m := range regexp.MustCompile(`(?m)^\t"([a-z-]+)": \{`).FindAllStringSubmatch(string(helpSrc), -1) {
		cmd := m[1]
		if !registeredCLI[cmd] && !meta[cmd] {
			t.Errorf("CLI command %q has help but is not in parityRegistry or the meta list", cmd)
		}
	}
}

func TestDaemonHTTPRoutesInParityRegistry(t *testing.T) {
	serverSrcBytes, err := os.ReadFile("../../internal/daemon/server.go")
	if err != nil {
		t.Fatal(err)
	}
	serverSrc := string(serverSrcBytes)

	// Extract daemon HTTP routes from server.go:
	// 1. Top-level /api/<seg1>[/<seg2>] checks in handleAPI.
	// 2. Session 4-segment sub-routes inside `switch segments[3]`.
	// 3. Session 5-segment sub-routes with `segments[1] == "sessions" && segments[3] == ...`.
	routes := map[string]bool{}

	handleAPIStart := strings.Index(serverSrc, "func (s *daemonServer) handleAPI(")
	if handleAPIStart < 0 {
		t.Fatal("could not locate handleAPI in daemon/server.go")
	}
	handleAPIEnd := strings.Index(serverSrc[handleAPIStart:], "\nfunc (s *daemonServer) handleState(")
	if handleAPIEnd < 0 {
		t.Fatal("could not locate end of handleAPI in daemon/server.go")
	}
	handleAPISrc := serverSrc[handleAPIStart : handleAPIStart+handleAPIEnd]

	// Top-level 2-segment routes: segments[1] == "health"
	reTop2 := regexp.MustCompile(`len\(segments\)\s*(?:==|>=)\s*2\s*&&\s*segments\[1\]\s*==\s*"([a-z-]+)"`)
	for _, m := range reTop2.FindAllStringSubmatch(handleAPISrc, -1) {
		routes["/api/"+m[1]] = true
	}
	// Top-level 3-segment routes: segments[1] == "host" && segments[2] == "recover"
	reTop3 := regexp.MustCompile(`len\(segments\)\s*==\s*3\s*&&\s*segments\[1\]\s*==\s*"([a-z-]+)"\s*&&\s*segments\[2\]\s*==\s*"([a-z-]+)"`)
	for _, m := range reTop3.FindAllStringSubmatch(handleAPISrc, -1) {
		routes["/api/"+m[1]+"/"+m[2]] = true
	}

	// Session 4-segment sub-routes inside `switch segments[3]`.
	swStart := strings.Index(handleAPISrc, "switch segments[3] {")
	if swStart < 0 {
		t.Fatal("could not locate switch segments[3] in handleAPI")
	}
	// Slice from `switch segments[3]` to the first 5-segment handler.
	swEnd := strings.Index(handleAPISrc[swStart:], `if len(segments) == 5 && segments[1] == "sessions"`)
	if swEnd < 0 {
		t.Fatal("could not locate end of switch segments[3] block in handleAPI")
	}
	swSrc := handleAPISrc[swStart : swStart+swEnd]
	reCaseLine := regexp.MustCompile(`(?m)^\t\t\tcase\s+(.+):$`)
	reQuoted := regexp.MustCompile(`"([a-z-]+)"`)
	for _, lineMatch := range reCaseLine.FindAllStringSubmatch(swSrc, -1) {
		for _, q := range reQuoted.FindAllStringSubmatch(lineMatch[1], -1) {
			routes["/api/sessions/:id/"+q[1]] = true
		}
	}

	// Session 5-segment sub-routes after switch segments[3].
	fiveSrc := handleAPISrc[swStart+swEnd:]
	reFive := regexp.MustCompile(`len\(segments\)\s*==\s*5\s*&&\s*segments\[1\]\s*==\s*"sessions"\s*&&\s*segments\[3\]\s*==\s*"([a-z-]+)"(?:\s*&&\s*([^\{]+))?`)
	for _, m := range reFive.FindAllStringSubmatch(fiveSrc, -1) {
		seg3 := m[1]
		if seg3 == "install" {
			routes["/api/sessions/:id/install/:jobId"] = true
			continue
		}
		subs := reQuoted.FindAllStringSubmatch(m[2], -1)
		if len(subs) == 0 {
			routes["/api/sessions/:id/"+seg3] = true
			continue
		}
		for _, sub := range subs {
			routes["/api/sessions/:id/"+seg3+"/"+sub[1]] = true
		}
	}

	// Routes intentionally excluded from parityRegistry because they are
	// internal, streaming, web-UI-only, or polling helpers.
	internalOrWebOnly := map[string]string{
		"/api/config":                    "daemon settings read/written by web UI Settings panel and config.json",
		"/api/artifacts":                 "internal static artifact file download served for recordings/screenshots",
		"/api/sessions/:id/stream":       "live MJPEG video stream consumed by the web viewer",
		"/api/sessions/:id/thumbnail":    "session preview thumbnail consumed by the web viewer",
		"/api/sessions/:id/screenshots":  "auto-screenshot gallery feed consumed by the web viewer",
		"/api/sessions/:id/install/:jobId": "async install job polling sub-route for POST /api/sessions/:id/install?async=true",
	}

	// Flatten all HTTP paths referenced in parityRegistry (expanding {a,b} braces).
	covered := map[string]bool{}
	reRoute := regexp.MustCompile(`/api/[a-zA-Z0-9_:{}/,-]+`)
	reBrace := regexp.MustCompile(`^([^{]*)\{([^}]+)\}(.*)$`)
	for _, e := range parityRegistry {
		for _, match := range reRoute.FindAllString(e.HTTP, -1) {
			path := strings.TrimRight(match, ",.")
			if bm := reBrace.FindStringSubmatch(path); bm != nil {
				for _, opt := range strings.Split(bm[2], ",") {
					covered[bm[1]+strings.TrimSpace(opt)+bm[3]] = true
				}
			} else {
				covered[path] = true
			}
		}
	}

	for route := range routes {
		if covered[route] {
			continue
		}
		if _, allowed := internalOrWebOnly[route]; allowed {
			continue
		}
		t.Errorf("daemon HTTP route %q is not registered in parityRegistry (parity.go) or internalOrWebOnly allowlist", route)
	}
}
