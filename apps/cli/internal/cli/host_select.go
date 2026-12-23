package cli

import (
	"fmt"
	"strings"

	"github.com/butttons/mote/apps/cli/internal/client"
)

// selectHosts loads configured hosts and applies an optional --host <name|url> flag.
func selectHosts(args ParsedArgs, getenv func(string) string) ([]client.Host, error) {
	hosts := client.LoadHosts(getenv)
	raw, exists := args.Flags["host"]
	if !exists {
		return hosts, nil
	}
	hostFlag, ok := raw.(string)
	if !ok || strings.TrimSpace(hostFlag) == "" {
		return nil, fmt.Errorf("--host must be a non-empty host name or URL.")
	}
	return client.SelectHostByFlag(hosts, hostFlag, getenv)
}

func selectHostByFlag(hosts []client.Host, selector string, getenv func(string) string) ([]client.Host, error) {
	return client.SelectHostByFlag(hosts, selector, getenv)
}

// formatAmbiguousCandidates renders DEVICE_AMBIGUOUS details as indented lines.
func formatAmbiguousCandidates(details any) string {
	root, ok := details.(map[string]any)
	if !ok {
		return ""
	}
	rows, _ := root["candidates"].([]any)
	var b strings.Builder
	for _, row := range rows {
		c, _ := row.(map[string]any)
		fmt.Fprintf(&b, "  %v · %v  (id %v)\n", c["name"], c["runtime"], c["id"])
	}
	return b.String()
}
