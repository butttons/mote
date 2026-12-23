package mcp

import (
	"fmt"
	"io"
	"strings"

	"github.com/butttons/mote/apps/cli/internal/client"
)

func EnvOverrides(noWS bool, getenv func(string) string) map[string]string {
	disabled := noWS
	if !disabled {
		if value := strings.ToLower(strings.TrimSpace(getenv("MOTE_MCP_NO_WS"))); value == "1" || value == "true" || value == "yes" {
			disabled = true
		}
		if mode := strings.ToLower(strings.TrimSpace(getenv("MOTE_WS_RPC"))); mode == "0" || mode == "false" || mode == "off" || mode == "no" {
			disabled = true
		}
	}
	if disabled {
		return map[string]string{"MOTE_MCP_NO_WS": "1", "MOTE_WS_RPC": "0"}
	}
	return map[string]string{"MOTE_MCP_NO_WS": "", "MOTE_WS_RPC": "1"}
}

func WSEnabled(noWS bool, getenv func(string) string) bool {
	return EnvOverrides(noWS, getenv)["MOTE_WS_RPC"] == "1"
}

func Run(noWS bool, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	c := newMoteClient(getenv, WSEnabled(noWS, getenv))
	server := newMoteMCPServer(c)
	defer client.CloseWSRPCClients()
	if err := serveMCPStdio(server, stdin, stdout); err != nil {
		fmt.Fprintf(stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}

func ToolNames() []string {
	defs := mcpToolDefinitions()
	names := make([]string, 0, len(defs))
	for _, d := range defs {
		names = append(names, d.Name)
	}
	return names
}
