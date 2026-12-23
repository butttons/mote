package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"strings"
)

type pruneCategoryRow struct {
	Category string   `json:"category"`
	Files    int      `json:"files"`
	Bytes    int64    `json:"bytes"`
	Removed  int      `json:"removed"`
	Skipped  int      `json:"skipped"`
	Errors   []string `json:"errors"`
	Note     string   `json:"note"`
}

type pruneReportView struct {
	DryRun     bool               `json:"dryRun"`
	Categories []pruneCategoryRow `json:"categories"`
	TotalBytes int64              `json:"totalBytes"`
	TotalFiles int                `json:"totalFiles"`
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func buildPruneBody(args ParsedArgs) map[string]any {
	body := map[string]any{}
	for _, flag := range []string{"dry-run", "all", "builds", "native", "states", "recordings", "artifacts", "tmp", "orphans"} {
		if args.truthyFlag(flag) {
			key := flag
			if flag == "dry-run" {
				key = "dryRun"
			}
			body[key] = true
		}
	}
	if v, ok := args.stringFlag("older-than"); ok && strings.TrimSpace(v) != "" {
		body["olderThan"] = strings.TrimSpace(v)
	}
	return body
}

func runPrune(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	hosts, err := selectHosts(args, getenv)
	if err != nil {
		return fail(stderr, "%v", err)
	}
	if len(hosts) != 1 {
		return fail(stderr, "prune is destructive; pass --host <name|url> to choose one of %d configured hosts.", len(hosts))
	}
	host := hosts[0]
	raw, err := client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/prune", buildPruneBody(args), 300_000, host.Token)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var report pruneReportView
	if err := json.Unmarshal(raw, &report); err != nil {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	verb := "Removed"
	if report.DryRun {
		verb = "Would remove"
	}
	for _, c := range report.Categories {
		count := c.Removed
		if report.DryRun {
			count = c.Files
		}
		line := fmt.Sprintf("%-11s %s %d item(s), %s", c.Category, verb, count, humanBytes(c.Bytes))
		if c.Skipped > 0 {
			line += fmt.Sprintf(", %d skipped", c.Skipped)
		}
		if c.Note != "" {
			line += " (" + c.Note + ")"
		}
		fmt.Fprintln(stdout, line)
	}
	fmt.Fprintf(stdout, "Total: %d item(s), %s %s\n", report.TotalFiles, humanBytes(report.TotalBytes), map[bool]string{true: "reclaimable", false: "scanned"}[report.DryRun])
	return client.ExitOK
}
