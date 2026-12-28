package mcp

// RouteCoverageEntry maps a single MCP tool to the canonical daemon HTTP
// route(s) it covers. Every tool in mcpToolDefinitions() must appear here
// exactly once, and every route listed here must exist in daemon/server.go.
// Enforced mechanically by apps/cli/internal/cli/parity_test.go.
type RouteCoverageEntry struct {
	Tool   string
	Routes []string
}

// RouteCoverage returns the canonical 1:1 mapping from every MCP tool name
// to the daemon HTTP route(s) it exposes.
func RouteCoverage() []RouteCoverageEntry {
	return []RouteCoverageEntry{
		{Tool: "session_status", Routes: []string{"/api/health", "/api/devices", "/api/sessions"}},
		{Tool: "session_lease", Routes: []string{"/api/sessions"}},
		{Tool: "session_stop", Routes: []string{"/api/sessions/:id/stop", "/api/sessions/:id"}},
		{Tool: "session_screenshot", Routes: []string{"/api/sessions/:id/screenshot"}},
		{Tool: "session_input", Routes: []string{"/api/sessions/:id/input"}},
		{Tool: "session_snapshot", Routes: []string{"/api/sessions/:id/snapshot"}},
		{Tool: "session_open", Routes: []string{"/api/sessions/:id/open"}},
		{Tool: "session_tap", Routes: []string{"/api/sessions/:id/tap", "/api/sessions/:id/press"}},
		{Tool: "session_fill", Routes: []string{"/api/sessions/:id/fill"}},
		{Tool: "session_scroll", Routes: []string{"/api/sessions/:id/scroll"}},
		{Tool: "session_longpress", Routes: []string{"/api/sessions/:id/longpress"}},
		{Tool: "session_wait", Routes: []string{"/api/sessions/:id/wait"}},
		{Tool: "session_find", Routes: []string{"/api/sessions/:id/find"}},
		{Tool: "session_diff", Routes: []string{"/api/sessions/:id/diff"}},
		{Tool: "session_swipe", Routes: []string{"/api/sessions/:id/swipe"}},
		{Tool: "session_type", Routes: []string{"/api/sessions/:id/type"}},
		{Tool: "session_button", Routes: []string{"/api/sessions/:id/input"}},
		{Tool: "session_logs", Routes: []string{"/api/sessions/:id/logs"}},
		{Tool: "session_activity", Routes: []string{"/api/sessions/:id/activity"}},
		{Tool: "session_mark", Routes: []string{"/api/sessions/:id/mark"}},
		{Tool: "session_batch", Routes: []string{"/api/sessions/:id/batch"}},
		{Tool: "session_device", Routes: []string{"/api/sessions/:id/device", "/api/sessions/:id/appearance", "/api/sessions/:id/location"}},
		{Tool: "session_rotate", Routes: []string{"/api/sessions/:id/rotate"}},
		{Tool: "session_shake", Routes: []string{"/api/sessions/:id/shake"}},
		{Tool: "session_status_bar", Routes: []string{"/api/sessions/:id/status-bar"}},
		{Tool: "session_clipboard", Routes: []string{"/api/sessions/:id/clipboard"}},
		{Tool: "session_biometric", Routes: []string{"/api/sessions/:id/biometric"}},
		{Tool: "session_push", Routes: []string{"/api/sessions/:id/push"}},
		{Tool: "session_clear_data", Routes: []string{"/api/sessions/:id/clear-data"}},
		{Tool: "session_state", Routes: []string{"/api/sessions/:id/state/save", "/api/sessions/:id/state/restore", "/api/state", "/api/state/:name"}},
		{Tool: "session_pinch", Routes: []string{"/api/sessions/:id/pinch"}},
		{Tool: "session_edge_swipe", Routes: []string{"/api/sessions/:id/edge-swipe"}},
		{Tool: "session_dismiss_alert", Routes: []string{"/api/sessions/:id/dismiss-alert"}},
		{Tool: "session_apps", Routes: []string{"/api/sessions/:id/apps"}},
		{Tool: "session_vitals", Routes: []string{"/api/sessions/:id/vitals"}},
		{Tool: "session_container", Routes: []string{"/api/sessions/:id/container"}},
		{Tool: "session_prefs", Routes: []string{"/api/sessions/:id/prefs"}},
		{Tool: "session_web", Routes: []string{"/api/sessions/:id/web/eval", "/api/sessions/:id/web/console", "/api/sessions/:id/web/network"}},
		{Tool: "host_prune", Routes: []string{"/api/prune"}},
		{Tool: "host_templates", Routes: []string{"/api/templates"}},
		{Tool: "host_template_promote", Routes: []string{"/api/templates/promote"}},
		{Tool: "host_template_reset", Routes: []string{"/api/templates/reset"}},
		{Tool: "host_pool_recycle", Routes: []string{"/api/warm-pool/recycle"}},
	}
}
