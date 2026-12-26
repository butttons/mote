package cli

// parityRegistry is the single place that records how each daemon capability
// is exposed on the three client surfaces: the HTTP API (source of truth), the
// CLI and MCP. parity_test.go fails when:
//   - a CLI command or MCP tool named here does not exist,
//   - a surface is left empty without a written reason in Gap,
//   - a CLI command / MCP tool exists but is not registered here.
//
// To add a capability: add the daemon route, then one row here, then the CLI
// command and MCP tool (use mcpForwardTools for pass-through endpoints). To
// intentionally skip a surface, leave it empty and explain why in Gap.
type parityEntry struct {
	Name string
	HTTP string // "METHOD /api/..." (daemon route, source of truth)
	CLI  string // top-level `mote <cmd>` ("" = none)
	MCP  string // MCP tool name ("" = none)
	Gap  string // required when CLI or MCP is empty
}

var parityRegistry = []parityEntry{
	{Name: "host status", HTTP: "GET /api/health", CLI: "status", MCP: "session_status"},
	{Name: "lease session", HTTP: "POST /api/sessions", CLI: "lease", MCP: "session_lease"},
	{Name: "stop session", HTTP: "POST /api/sessions/:id/stop", CLI: "stop", MCP: "session_stop"},
	{Name: "screenshot", HTTP: "GET /api/sessions/:id/screenshot", CLI: "screenshot", MCP: "session_screenshot"},
	{Name: "raw input", HTTP: "POST /api/sessions/:id/input", CLI: "", MCP: "session_input", Gap: "CLI exposes each input kind as its own command (tap, swipe, type, ...)"},
	{Name: "snapshot", HTTP: "GET /api/sessions/:id/snapshot", CLI: "snapshot", MCP: "session_snapshot"},
	{Name: "diff", HTTP: "GET /api/sessions/:id/diff", CLI: "diff", MCP: "session_diff"},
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
	{Name: "button", HTTP: "POST /api/sessions/:id/input (button)", CLI: "button", MCP: "session_button"},
	{Name: "batch", HTTP: "POST /api/sessions/:id/batch", CLI: "batch", MCP: "session_batch"},
	{Name: "logs", HTTP: "GET /api/sessions/:id/logs", CLI: "logs", MCP: "session_logs"},
	{Name: "activity", HTTP: "GET /api/sessions/:id/activity", CLI: "activity", MCP: "session_activity"},
	{Name: "mark", HTTP: "POST /api/sessions/:id/mark", CLI: "mark", Gap: "CLI-first bookmark helper for clip trimming"},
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
	{Name: "container file", HTTP: "GET|PUT /api/sessions/:id/container/file", CLI: "device", MCP: "session_container"},
	{Name: "prefs", HTTP: "GET|PUT|DELETE /api/sessions/:id/prefs", CLI: "device", MCP: "session_prefs"},
	{Name: "appearance", HTTP: "POST /api/sessions/:id/appearance", CLI: "device", MCP: "session_device"},
	{Name: "location", HTTP: "POST /api/sessions/:id/location", CLI: "device", MCP: "session_device"},
	{Name: "press", HTTP: "POST /api/sessions/:id/press", CLI: "press", MCP: "session_tap"},
	{Name: "web inspect", HTTP: "/api/sessions/:id/web/{eval,console,network}", CLI: "web", MCP: "session_web"},
	{Name: "host recover", HTTP: "POST /api/host/recover", CLI: "host", MCP: "", Gap: "host maintenance command; run mote host recover or POST /api/host/recover"},
	{Name: "host restart", HTTP: "POST /api/host/restart", CLI: "host", MCP: "", Gap: "host lifecycle command; run mote host restart or POST /api/host/restart"},
	{Name: "list devices", HTTP: "GET /api/devices", CLI: "status", MCP: "", Gap: "host device inventory endpoint; exposed in web UI and mote status/lease device selection"},
	{Name: "list/delete app states", HTTP: "GET /api/state, DELETE /api/state/:name", CLI: "state", MCP: "session_state"},
	{Name: "display info", HTTP: "GET /api/sessions/:id/display-info", CLI: "", MCP: "", Gap: "internal display geometry metadata used by viewer and gesture coordinate scaling"},
	{Name: "prune host", HTTP: "POST /api/prune", CLI: "prune", MCP: "host_prune"},
	{Name: "list templates", HTTP: "GET /api/templates", CLI: "template", MCP: "host_templates"},
	{Name: "promote template", HTTP: "POST /api/templates/promote", CLI: "template", MCP: "host_template_promote"},
	{Name: "reset template", HTTP: "POST /api/templates/reset", CLI: "template", MCP: "host_template_reset"},
	{Name: "recycle warm pool", HTTP: "POST /api/warm-pool/recycle", CLI: "pool", MCP: "host_pool_recycle"},
	{Name: "ensure app", HTTP: "POST /api/sessions/:id/ensure", CLI: "ensure", MCP: "", Gap: "needs the caller's repo (mote.json, EAS); MCP clients use session_open + install"},
	{Name: "hot reload", HTTP: "POST /api/sessions/:id/hot-reload", CLI: "dev", MCP: "", Gap: "interactive local compiler + file watcher; CLI-only"},
	{Name: "install app", HTTP: "POST /api/sessions/:id/install", CLI: "install", MCP: "", Gap: "local binary upload needs caller filesystem access; use mote install or POST /api/sessions/:id/install"},
	{Name: "push file", HTTP: "POST /api/sessions/:id/files", CLI: "file", MCP: "", Gap: "local file upload needs caller filesystem access; call POST /api/sessions/:id/files directly"},
	{Name: "forward", HTTP: "GET /api/sessions/:id/forward", CLI: "forward", MCP: "", Gap: "interactive reverse TCP tunnel binds developer-local sockets; CLI-only"},
	{Name: "recordings", HTTP: "/api/recordings", CLI: "recordings", MCP: "", Gap: "recording management is a human/CI task; add MCP list/inspect when an agent needs it"},
}
