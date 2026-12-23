package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type releaseEntry struct {
	Version    string   `json:"version"`
	Date       string   `json:"date"`
	Highlights []string `json:"highlights"`
}

var (
	semverPrefixRE = regexp.MustCompile(`^\d+\.\d+\.\d+`)
	envVersionRE   = regexp.MustCompile(`SERVICE_VERSION\s*=\s*"([^"]+)"`)
	cliVersionRE   = regexp.MustCompile(`var\s+cliVersion\s*=\s*"([^"]+)"`)
	mcpVersionRE   = regexp.MustCompile(`var\s+mcpServerVersion\s*=\s*"([^"]+)"`)
	daemonVerRE    = regexp.MustCompile(`var\s+DefaultVersion\s*=\s*"([^"]+)"`)
)

func runReleaseCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpFlag(args[0]) {
		printReleaseHelp(stdout)
		return exitOK
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "check":
		if hasHelpArg(rest) {
			fmt.Fprintln(stdout, "Usage: motex release check [tag]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Verifies releases.json matches every version constant across the repo.")
			fmt.Fprintln(stdout, "If [tag] is provided, also checks that it matches releases.json[0].version.")
			return exitOK
		}
		if len(rest) > 1 {
			fmt.Fprintf(stderr, "motex release check: expected at most 1 argument (tag), got %d\n", len(rest))
			return exitUsage
		}
		root, err := findRepoRoot("")
		if err != nil {
			fmt.Fprintln(stderr, formatCmdError("release check", err))
			return exitFail
		}
		tag := ""
		if len(rest) == 1 {
			tag = rest[0]
		}
		expected, mismatches, err := checkReleaseSync(root, tag)
		if err != nil {
			fmt.Fprintf(stderr, "check-release-sync: %v\n", err)
			return exitFail
		}
		if len(mismatches) > 0 {
			fmt.Fprintln(stderr, "check-release-sync failed:")
			for _, m := range mismatches {
				fmt.Fprintf(stderr, "  - %s\n", m)
			}
			return exitFail
		}
		fmt.Fprintf(stdout, "check-release-sync: ok (v%s)\n", expected)
		return exitOK

	case "notes":
		if hasHelpArg(rest) {
			fmt.Fprintln(stdout, "Usage: motex release notes [version] [out-path]")
			fmt.Fprintln(stdout)
			fmt.Fprintln(stdout, "Generates GitHub release notes Markdown directly from releases.json.")
			fmt.Fprintln(stdout, "Version defaults to VERSION, GITHUB_REF_NAME, or releases.json[0].version.")
			return exitOK
		}
		if len(rest) > 2 {
			fmt.Fprintf(stderr, "motex release notes: expected at most 2 arguments (version, out-path), got %d\n", len(rest))
			return exitUsage
		}
		root, err := findRepoRoot("")
		if err != nil {
			fmt.Fprintln(stderr, formatCmdError("release notes", err))
			return exitFail
		}
		rawVersion := ""
		if len(rest) >= 1 {
			rawVersion = rest[0]
		} else if v := os.Getenv("VERSION"); v != "" {
			rawVersion = v
		} else if v := os.Getenv("GITHUB_REF_NAME"); semverPrefixRE.MatchString(strings.TrimPrefix(v, "v")) {
			rawVersion = v
		}
		md, err := generateReleaseNotes(root, rawVersion)
		if err != nil {
			fmt.Fprintf(stderr, "Error: %v\n", err)
			return exitFail
		}
		if len(rest) == 2 && rest[1] != "" {
			if err := os.WriteFile(rest[1], []byte(md), 0o644); err != nil {
				fmt.Fprintf(stderr, "Error: write %s: %v\n", rest[1], err)
				return exitFail
			}
			return exitOK
		}
		_, _ = io.WriteString(stdout, md)
		return exitOK

	default:
		fmt.Fprintf(stderr, "motex release: unknown subcommand %q\n\n", sub)
		printReleaseHelp(stderr)
		return exitUsage
	}
}

func printReleaseHelp(w io.Writer) {
	fmt.Fprintln(w, "Usage: motex release <subcommand> [args]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  check [tag]            Verify releases.json matches all repo version constants")
	fmt.Fprintln(w, "  notes [version] [out]  Generate release notes Markdown from releases.json")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Examples:")
	fmt.Fprintln(w, "  motex release check")
	fmt.Fprintln(w, "  motex release check v0.1.0")
	fmt.Fprintln(w, "  motex release notes")
	fmt.Fprintln(w, "  motex release notes 0.1.0")
}

func loadReleases(root string) ([]releaseEntry, error) {
	data, err := os.ReadFile(filepath.Join(root, "releases.json"))
	if err != nil {
		return nil, err
	}
	var releases []releaseEntry
	if err := json.Unmarshal(data, &releases); err != nil {
		return nil, fmt.Errorf("parse releases.json: %w", err)
	}
	if len(releases) == 0 {
		return nil, fmt.Errorf("releases.json must be a non-empty array")
	}
	return releases, nil
}

func checkReleaseSync(root, tagArg string) (string, []string, error) {
	releases, err := loadReleases(root)
	if err != nil {
		return "", nil, err
	}

	expected := releases[0].Version
	if expected == "" || !semverPrefixRE.MatchString(expected) {
		return "", nil, fmt.Errorf("invalid latest version in releases.json: %q", expected)
	}

	var mismatches []string
	for i, entry := range releases {
		if entry.Version == "" || entry.Date == "" || len(entry.Highlights) == 0 {
			mismatches = append(mismatches, fmt.Sprintf("releases.json[%d] contains malformed entry (version=%q, date=%q, highlights=%d)", i, entry.Version, entry.Date, len(entry.Highlights)))
		}
	}

	type versionCheck struct {
		file    string
		extract func(text string) string
	}
	extractJSONVersion := func(text string) string {
		var pkg struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal([]byte(text), &pkg); err != nil {
			return ""
		}
		return pkg.Version
	}
	extractRegex := func(re *regexp.Regexp) func(string) string {
		return func(text string) string {
			m := re.FindStringSubmatch(text)
			if len(m) < 2 {
				return ""
			}
			return m[1]
		}
	}

	checks := []versionCheck{
		{file: "apps/web/package.json", extract: extractJSONVersion},
		{file: "apps/cloud/package.json", extract: extractJSONVersion},
		{file: "apps/cloud/src/env.ts", extract: extractRegex(envVersionRE)},
		{file: "apps/cli/internal/cli/cli.go", extract: extractRegex(cliVersionRE)},
		{file: "apps/cli/internal/mcp/mcp_server.go", extract: extractRegex(mcpVersionRE)},
		{file: "apps/cli/internal/daemon/types.go", extract: extractRegex(daemonVerRE)},
	}

	for _, c := range checks {
		data, err := os.ReadFile(filepath.Join(root, c.file))
		if err != nil {
			mismatches = append(mismatches, fmt.Sprintf("%s: unreadable (%v)", c.file, err))
			continue
		}
		actual := c.extract(string(data))
		if actual != expected {
			if actual == "" {
				actual = "(missing)"
			}
			mismatches = append(mismatches, fmt.Sprintf("%s: expected %s, found %s", c.file, expected, actual))
		}
	}

	cleanTag := strings.TrimSpace(strings.TrimPrefix(tagArg, "v"))
	if cleanTag != "" && cleanTag != expected {
		mismatches = append(mismatches, fmt.Sprintf("git tag v%s does not match releases.json latest v%s", cleanTag, expected))
	}

	return expected, mismatches, nil
}

func generateReleaseNotes(root, rawVersion string) (string, error) {
	releases, err := loadReleases(root)
	if err != nil {
		return "", err
	}

	version := strings.TrimSpace(strings.TrimPrefix(rawVersion, "v"))
	var target *releaseEntry
	if version == "" {
		target = &releases[0]
	} else {
		for i := range releases {
			if releases[i].Version == version {
				target = &releases[i]
				break
			}
		}
	}
	if target == nil {
		return "", fmt.Errorf("releases.json has no entry for v%s", version)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "## mote v%s — %s\n\n", target.Version, target.Date)
	for _, h := range target.Highlights {
		fmt.Fprintf(&b, "- %s\n", h)
	}
	return b.String(), nil
}
