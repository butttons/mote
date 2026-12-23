package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/butttons/mote/apps/cli/internal/client"
)

type templateInfoView struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Label             string   `json:"label,omitempty"`
	Platform          string   `json:"platform"`
	Runtime           string   `json:"runtime"`
	HasGolden         bool     `json:"hasGolden"`
	GoldenName        string   `json:"goldenName,omitempty"`
	GoldenUDID        string   `json:"goldenUdid,omitempty"`
	WarmCount         int      `json:"warmCount"`
	BootingCount      int      `json:"bootingCount"`
	InstalledUserApps []string `json:"installedUserApps,omitempty"`
}

type promoteTemplateView struct {
	OK           bool   `json:"ok"`
	TemplateID   string `json:"templateId"`
	Device       string `json:"device"`
	Runtime      string `json:"runtime"`
	GoldenName   string `json:"goldenName"`
	GoldenUDID   string `json:"goldenUdid"`
	RecycledPool int    `json:"recycledPool"`
}

type resetTemplateView struct {
	OK           bool   `json:"ok"`
	TemplateID   string `json:"templateId"`
	Device       string `json:"device"`
	Runtime      string `json:"runtime"`
	GoldenName   string `json:"goldenName"`
	Deleted      bool   `json:"deleted"`
	RecycledPool int    `json:"recycledPool"`
}

type recyclePoolView struct {
	OK           bool   `json:"ok"`
	TemplateID   string `json:"templateId,omitempty"`
	Device       string `json:"device,omitempty"`
	Runtime      string `json:"runtime,omitempty"`
	RecycledPool int    `json:"recycledPool"`
}

func selectSingleHost(args ParsedArgs, getenv func(string) string, action string) (client.Host, error) {
	hosts, err := selectHosts(args, getenv)
	if err != nil {
		return client.Host{}, err
	}
	if len(hosts) != 1 {
		return client.Host{}, fmt.Errorf("%s requires a single host; pass --host <name|url> to choose one of %d configured hosts.", action, len(hosts))
	}
	return hosts[0], nil
}

func runTemplate(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 {
		return fail(stderr, "template subcommand is required. Try: mote template list|promote|reset")
	}
	sub := args.Positionals[0]
	subArgs := withPositionals(args, args.Positionals[1:])
	switch sub {
	case "list", "ls":
		return runTemplateList(subArgs, getenv, stdout, stderr)
	case "promote":
		return runTemplatePromote(subArgs, getenv, stdout, stderr)
	case "reset":
		return runTemplateReset(subArgs, getenv, stdout, stderr)
	default:
		return fail(stderr, "unknown template subcommand %q. Try: mote template list|promote|reset", sub)
	}
}

func runTemplateList(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	host, err := selectSingleHost(args, getenv, "template list")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	raw, err := client.RequestJSON("GET", strings.TrimRight(host.URL, "/")+"/api/templates", nil, 30_000, host.Token)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var items []templateInfoView
	if err := json.Unmarshal(raw, &items); err != nil {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	if len(items) == 0 {
		fmt.Fprintln(stdout, "No templates found.")
		return client.ExitOK
	}
	for _, item := range items {
		golden := "no-golden"
		if item.HasGolden {
			golden = "golden:" + item.GoldenName
			if item.GoldenUDID != "" {
				golden += " (" + item.GoldenUDID + ")"
			}
		}
		line := fmt.Sprintf("%-8s %-20s %-10s warm=%d booting=%d %s", item.Platform, item.Name, item.Runtime, item.WarmCount, item.BootingCount, golden)
		if len(item.InstalledUserApps) > 0 {
			line += " apps=" + strings.Join(item.InstalledUserApps, ",")
		}
		fmt.Fprintln(stdout, line)
	}
	return client.ExitOK
}

func runTemplatePromote(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	if len(args.Positionals) < 1 || strings.TrimSpace(args.Positionals[0]) == "" {
		return fail(stderr, "Usage: mote template promote <sessionId> [--no-recycle] [--host <name|url>] [--json]")
	}
	sessionID := strings.TrimSpace(args.Positionals[0])
	recyclePool := !args.truthyFlag("no-recycle")
	host, err := selectSingleHost(args, getenv, "template promote")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	body := map[string]any{
		"sessionId":   sessionID,
		"recyclePool": recyclePool,
	}
	raw, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/templates/promote", body, 120_000, host.Token)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var res promoteTemplateView
	if err := json.Unmarshal(raw, &res); err != nil {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	fmt.Fprintf(stdout, "Promoted %s (%s) to golden template %s (%s). Recycled %d warm clone(s).\n",
		res.Device, res.Runtime, res.GoldenName, res.GoldenUDID, res.RecycledPool)
	return client.ExitOK
}

func runTemplateReset(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	device, _ := args.stringFlag("device")
	device = strings.TrimSpace(device)
	if device == "" {
		return fail(stderr, "Usage: mote template reset --device <name|id> [--runtime <ver>] [--no-recycle] [--host <name|url>] [--json]")
	}
	runtimeStr, _ := args.stringFlag("runtime")
	recyclePool := !args.truthyFlag("no-recycle")
	host, err := selectSingleHost(args, getenv, "template reset")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	body := map[string]any{
		"device":      device,
		"recyclePool": recyclePool,
	}
	if strings.TrimSpace(runtimeStr) != "" {
		body["runtime"] = strings.TrimSpace(runtimeStr)
	}
	raw, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/templates/reset", body, 120_000, host.Token)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var res resetTemplateView
	if err := json.Unmarshal(raw, &res); err != nil {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	if res.Deleted {
		fmt.Fprintf(stdout, "Deleted golden template %s for %s (%s). Recycled %d warm clone(s).\n",
			res.GoldenName, res.Device, res.Runtime, res.RecycledPool)
	} else {
		fmt.Fprintf(stdout, "No golden template %s found for %s (%s). Recycled %d warm clone(s).\n",
			res.GoldenName, res.Device, res.Runtime, res.RecycledPool)
	}
	return client.ExitOK
}

func runPool(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 {
		return fail(stderr, "pool subcommand is required. Try: mote pool recycle [--device <name|id>] [--runtime <ver>]")
	}
	sub := args.Positionals[0]
	subArgs := withPositionals(args, args.Positionals[1:])
	switch sub {
	case "recycle":
		return runPoolRecycle(subArgs, getenv, stdout, stderr)
	default:
		return fail(stderr, "unknown pool subcommand %q. Try: mote pool recycle", sub)
	}
}

func runPoolRecycle(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	host, err := selectSingleHost(args, getenv, "pool recycle")
	if err != nil {
		return fail(stderr, "%v", err)
	}
	body := map[string]any{}
	if device, ok := args.stringFlag("device"); ok && strings.TrimSpace(device) != "" {
		body["device"] = strings.TrimSpace(device)
	}
	if runtimeStr, ok := args.stringFlag("runtime"); ok && strings.TrimSpace(runtimeStr) != "" {
		body["runtime"] = strings.TrimSpace(runtimeStr)
	}
	raw, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/warm-pool/recycle", body, 120_000, host.Token)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var res recyclePoolView
	if err := json.Unmarshal(raw, &res); err != nil {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	if res.Device != "" {
		fmt.Fprintf(stdout, "Recycled %d warm clone(s) for %s (%s).\n", res.RecycledPool, res.Device, res.Runtime)
	} else {
		fmt.Fprintf(stdout, "Recycled %d warm clone(s).\n", res.RecycledPool)
	}
	return client.ExitOK
}
