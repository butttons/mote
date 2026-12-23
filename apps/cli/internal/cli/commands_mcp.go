package cli

import (
	"io"
	"os"

	"github.com/butttons/mote/apps/cli/internal/mcp"
)

func mcpEnvOverrides(noWS bool, getenv func(string) string) map[string]string {
	return mcp.EnvOverrides(noWS, getenv)
}

func runMCP(getenv func(string) string, stdout, stderr io.Writer) int {
	return runMCPWithInput(ParsedArgs{Flags: map[string]any{}}, getenv, os.Stdin, stdout, stderr)
}

func runMCPWithArgs(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	return runMCPWithInput(args, getenv, os.Stdin, stdout, stderr)
}

func runMCPWithInput(args ParsedArgs, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	noWS := args.boolFlag("no-ws") || args.truthyFlag("no-ws")
	return mcp.Run(noWS, getenv, stdin, stdout, stderr)
}
