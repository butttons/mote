package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"strings"
)

func runMark(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	var explicit, label string
	switch len(args.Positionals) {
	case 0:
		return fail(stderr, "mark label is required. Usage: mote mark [sessionId] <label> [--json]")
	case 1:
		label = strings.TrimSpace(args.Positionals[0])
	default:
		explicit = strings.TrimSpace(args.Positionals[0])
		label = strings.TrimSpace(strings.Join(args.Positionals[1:], " "))
	}
	if label == "" {
		return fail(stderr, "mark label is required. Usage: mote mark [sessionId] <label> [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "POST", sessionID, "/mark", map[string]any{"label": label}, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return 0
	}
	var resp struct {
		OK     bool    `json:"ok"`
		T      float64 `json:"t"`
		Kind   string  `json:"kind"`
		Label  string  `json:"label"`
		Actor  string  `json:"actor"`
		Marker *struct {
			T     float64 `json:"t"`
			Label string  `json:"label"`
		} `json:"marker"`
	}
	if err := json.Unmarshal(raw, &resp); err == nil {
		t := resp.T
		lbl := resp.Label
		if resp.Marker != nil {
			t = resp.Marker.T
			if resp.Marker.Label != "" {
				lbl = resp.Marker.Label
			}
		}
		if lbl == "" {
			lbl = label
		}
		if outputFormat == formatToon {
			fmt.Fprintf(stdout, "ok: true\nt: %.3f\nlabel: %s\n", t, jsonQuote(lbl))
			return 0
		}
		fmt.Fprintf(stdout, "Marked @%s at %.1fs\n", lbl, t)
		return 0
	}
	fmt.Fprintf(stdout, "Marked @%s\n", label)
	return 0
}
