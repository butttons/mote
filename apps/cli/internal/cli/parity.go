package cli

// parityRegistry is the single canonical table that records how each daemon
// capability is exposed across the three client surfaces: the HTTP/WS API
// (source of truth in daemon/server.go), the CLI (cli.go), and MCP
// (internal/mcp/route_coverage.go).
//
// parity_test.go enforces zero drift mechanically:
//   - every daemon HTTP/WS route is 100% classified into mcp.RouteCoverage()
//     or nonMCPRoutes (zero overlap, zero duplicates, zero stale or unclassified routes),
//   - every MCP tool in mcp.ToolNames() matches mcp.RouteCoverage() and
//     parityRegistry 1:1,
//   - every CLI command dispatched in cli.go and documented in help.go is
//     registered here or in cliMetaOrAliasCommands with a reason,
//   - every missing CLI or MCP surface requires a written Gap reason.
//
// To add a capability: add the daemon route in daemon/server.go, register it in
// mcp.RouteCoverage() (or nonMCPRoutes if intentionally excluded), add one row
// here, add the CLI command (cli.go + help.go), and add the MCP tool.
type parityEntry struct {
	Name string
	HTTP string // "METHOD /api/..." or "WS /api/..." (daemon route, source of truth)
	CLI  string // top-level `mote <cmd>` ("" = none)
	MCP  string // MCP tool name ("" = none)
	Gap  string // required when CLI or MCP is empty
}

var parityRegistry = []parityEntry{
	{Name: "host status", HTTP: "GET /api/health, GET /api/devices, GET /api/sessions", CLI: "status", MCP: "session_status"},
	{Name: "lease session", HTTP: "POST /api/sessions", CLI: "lease", MCP: "session_lease"},
	{Name: "stop session", HTTP: "POST /api/sessions/:id/stop, DELETE /api/sessions/:id", CLI: "stop", MCP: "session_stop"},
	{Name: "screenshot", HTTP: "GET|POST /api/sessions/:id/screenshot", CLI: "screenshot", MCP: "session_screenshot"},
	{Name: "raw input", HTTP: "POST /api/sessions/:id/input", CLI: "", MCP: "session_input", Gap: "CLI exposes each input kind as its own command (tap, swipe, type, ...)"},
	{Name: "snapshot", HTTP: "GET|POST /api/sessions/:id/snapshot", CLI: "snapshot", MCP: "session_snapshot"},
	{Name: "diff", HTTP: "GET|POST /api/sessions/:id/diff", CLI: "diff", MCP: "session_diff"},
	{Name: "open app", HTTP: "POST /api/sessions/:id/open", CLI: "open", MCP: "session_open"},
	{Name: "tap", HTTP: "POST /api/sessions/:id/tap", CLI: "tap", MCP: "session_tap"},
	{Name: "fill", HTTP: "POST /api/sessions/:id/fill", CLI: "fill", MCP: "session_fill"},
	{Name: "type", HTTP: "POST /api/sessions/:id/type", CLI: "type", MCP: "session_type"},
	{Name: "scroll", HTTP: "POST /api/sessions/:id/scroll", CLI: "scroll", MCP: "session_scroll"},
	{Name: "swipe", HTTP: "POST /api/sessions/:id/swipe", CLI: "swipe", MCP: "session_swipe"},
	{Name: "long press", HTTP: "POST /api/sessions/:id/longpress", CLI: "longpress", MCP: "session_longpress"},
	{Name: "wait", HTTP: "POST /api/sessions/:id/wait", CLI: "wait", MCP: "session_wait"},
	{Name: "find", HTTP: "POST /api/sessions/:id/find", CLI: "find", MCP: "session_find"},
	{Name: "pinch", HTTP: "POST /api/sessions/:id/pinch", CLI: "pinch", MCP: "session_pinch"},
	{Name: "edge swipe", HTTP: "POST /api/sessions/:id/edge-swipe", CLI: "edge-swipe", MCP: "session_edge_swipe"},
	{Name: "button", HTTP: "POST /api/sessions/:id/input", CLI: "button", MCP: "session_button"},
	{Name: "batch", HTTP: "POST /api/sessions/:id/batch", CLI: "batch", MCP: "session_batch"},
	{Name: "logs", HTTP: "GET /api/sessions/:id/logs", CLI: "logs", MCP: "session_logs"},
	{Name: "activity", HTTP: "GET /api/sessions/:id/activity", CLI: "activity", MCP: "session_activity"},
	{Name: "mark", HTTP: "POST /api/sessions/:id/mark", CLI: "mark", MCP: "session_mark"},
	{Name: "apps", HTTP: "GET /api/sessions/:id/apps", CLI: "apps", MCP: "session_apps"},
	{Name: "vitals", HTTP: "GET /api/sessions/:id/vitals", CLI: "vitals", MCP: "session_vitals"},
	{Name: "dismiss alert", HTTP: "POST /api/sessions/:id/dismiss-alert", CLI: "dismiss-alert", MCP: "session_dismiss_alert"},
	{Name: "device settings", HTTP: "GET|POST /api/sessions/:id/device", CLI: "device", MCP: "session_device"},
	{Name: "rotate", HTTP: "POST /api/sessions/:id/rotate", CLI: "device", MCP: "session_rotate"},
	{Name: "shake", HTTP: "POST /api/sessions/:id/shake", CLI: "device", MCP: "session_shake"},
	{Name: "status bar", HTTP: "GET|POST|DELETE /api/sessions/:id/status-bar", CLI: "device", MCP: "session_status_bar"},
	{Name: "clipboard", HTTP: "GET|POST /api/sessions/:id/clipboard", CLI: "clipboard", MCP: "session_clipboard"},
	{Name: "biometric", HTTP: "POST /api/sessions/:id/biometric", CLI: "biometric", MCP: "session_biometric"},
	{Name: "push", HTTP: "POST /api/sessions/:id/push", CLI: "push", MCP: "session_push"},
	{Name: "toggle iOS services", HTTP: "POST /api/sessions/:id/services", CLI: "", MCP: "", Gap: "live iOS background-service toggle for slimmed simulators; call POST /api/sessions/:id/services"},
	{Name: "clear data", HTTP: "POST /api/sessions/:id/clear-data", CLI: "clear-data", MCP: "session_clear_data"},
	{Name: "app state", HTTP: "POST /api/sessions/:id/state/{save,restore}", CLI: "state", MCP: "session_state"},
	{Name: "container", HTTP: "GET /api/sessions/:id/container", CLI: "device", MCP: "session_container"},
	{Name: "container file", HTTP: "GET|PUT /api/sessions/:id/container/file", CLI: "device", MCP: "", Gap: "raw binary app-container file I/O; use mote device container read|write or HTTP directly"},
	{Name: "prefs", HTTP: "GET|PUT|DELETE /api/sessions/:id/prefs", CLI: "device", MCP: "session_prefs"},
	{Name: "appearance", HTTP: "POST /api/sessions/:id/appearance", CLI: "device", MCP: "session_device"},
	{Name: "location", HTTP: "POST /api/sessions/:id/location", CLI: "device", MCP: "session_device"},
	{Name: "press", HTTP: "POST /api/sessions/:id/press", CLI: "press", MCP: "session_tap"},
	{Name: "web inspect", HTTP: "/api/sessions/:id/web/{eval,console,network}", CLI: "web", MCP: "session_web"},
	{Name: "host recover", HTTP: "POST /api/host/recover", CLI: "host", MCP: "", Gap: "host maintenance command; run mote host recover or POST /api/host/recover"},
	{Name: "host restart", HTTP: "POST /api/host/restart", CLI: "host", MCP: "", Gap: "host lifecycle command; run mote host restart or POST /api/host/restart"},
	{Name: "list/delete app states", HTTP: "GET /api/state, DELETE /api/state/:name", CLI: "state", MCP: "session_state"},
	{Name: "display info", HTTP: "GET /api/sessions/:id/display-info", CLI: "device", MCP: "", Gap: "iOS display geometry metadata used by viewer and mote device display-info"},
	{Name: "prune host", HTTP: "POST /api/prune", CLI: "prune", MCP: "host_prune"},
	{Name: "list templates", HTTP: "GET /api/templates", CLI: "template", MCP: "host_templates"},
	{Name: "promote template", HTTP: "POST /api/templates/promote", CLI: "template", MCP: "host_template_promote"},
	{Name: "reset template", HTTP: "POST /api/templates/reset", CLI: "template", MCP: "host_template_reset"},
	{Name: "recycle warm pool", HTTP: "POST /api/warm-pool/recycle", CLI: "pool", MCP: "host_pool_recycle"},
	{Name: "ensure app", HTTP: "POST /api/sessions/:id/ensure", CLI: "ensure", MCP: "", Gap: "needs the caller's repo (mote.json, EAS); MCP clients use session_open + install"},
	{Name: "hot reload", HTTP: "POST /api/sessions/:id/hot-reload", CLI: "dev", MCP: "", Gap: "interactive local compiler + file watcher; CLI-only"},
	{Name: "install app", HTTP: "POST /api/sessions/:id/install", CLI: "install", MCP: "", Gap: "local binary upload needs caller filesystem access; use mote install or POST /api/sessions/:id/install"},
	{Name: "push file", HTTP: "POST /api/sessions/:id/files", CLI: "file", MCP: "", Gap: "local file upload needs caller filesystem access; call POST /api/sessions/:id/files directly"},
	{Name: "forward", HTTP: "WS /api/sessions/:id/forward", CLI: "forward", MCP: "", Gap: "interactive reverse TCP tunnel binds developer-local sockets; CLI-only"},
	{Name: "recordings", HTTP: "GET /api/recordings, GET|DELETE /api/recordings/:id, POST /api/recordings/prune-videos", CLI: "recordings", MCP: "", Gap: "recording management is a human/CI task; add MCP list/inspect when an agent needs it"},
	{Name: "share recording", HTTP: "POST|DELETE /api/recordings/:id/share", CLI: "share", MCP: "", Gap: "cloud replay upload and trimming is a human/CI task; use mote share"},
	{Name: "inspect recording", HTTP: "GET /api/recordings/:id/logs, GET /api/recordings/:id/markers, GET /api/recordings/:id/crashes", CLI: "inspect", MCP: "", Gap: "recording timeline inspection is a human/CI task; use mote inspect"},
}
