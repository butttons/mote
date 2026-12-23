package cli

import "testing"

func TestMCPNoWSFlagAndEnvOverrides(t *testing.T) {
	parsed := parseArgs([]string{"mcp", "--no-ws"})
	if !parsed.boolFlag("no-ws") {
		t.Fatal("expected --no-ws boolean flag")
	}
	getenv := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	defaultEnv := mcpEnvOverrides(false, getenv(map[string]string{}))
	if defaultEnv["MOTE_WS_RPC"] != "1" || defaultEnv["MOTE_MCP_NO_WS"] != "" {
		t.Fatalf("default overrides = %#v", defaultEnv)
	}
	disabledEnv := mcpEnvOverrides(true, getenv(map[string]string{}))
	if disabledEnv["MOTE_MCP_NO_WS"] != "1" || disabledEnv["MOTE_WS_RPC"] != "0" {
		t.Fatalf("--no-ws overrides = %#v", disabledEnv)
	}
	envDisabled := mcpEnvOverrides(false, getenv(map[string]string{"MOTE_WS_RPC": "0"}))
	if envDisabled["MOTE_MCP_NO_WS"] != "1" || envDisabled["MOTE_WS_RPC"] != "0" {
		t.Fatalf("env disabled overrides = %#v", envDisabled)
	}
}
