package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

type commandSpec struct {
	name    string
	summary string
	run     func(args []string, stdout, stderr io.Writer) int
}

var commands = []commandSpec{
	{name: "dev", summary: "Start the local web Vite dev server", run: runDevCmd},
	{name: "build", summary: "Build the web viewer, sync embedded assets, and compile bin/mote", run: runBuildCmd},
	{name: "verify-bundle", summary: "Smoke-test a built mote binary's bundled viewer and auth rules", run: runVerifyBundleCmd},
	{name: "test", summary: "Run Go unit tests (and optionally web, telemetry, and cloud tests)", run: runTestCmd},
	{name: "fuzz", summary: "Discover and run Go Fuzz* targets sequentially", run: runFuzzCmd},
	{name: "release", summary: "Validate release version sync and generate release notes", run: runReleaseCmd},
	{name: "deploy", summary: "Deploy web, telemetry, or cloud workers (cf) or update a remote mote host", run: runDeployCmd},
	{name: "conformance", summary: "Run parity checks and live simulator conformance tests", run: runConformanceCmd},
	{name: "bench", summary: "Run performance benchmarks across device flows (stub)", run: runBenchCmd},
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printRootHelp(stdout)
		return exitOK
	}

	first := args[0]
	if isHelpFlag(first) || first == "help" {
		if first == "help" && len(args) > 1 {
			return run([]string{args[1], "--help"}, stdout, stderr)
		}
		printRootHelp(stdout)
		return exitOK
	}

	for _, cmd := range commands {
		if cmd.name == first {
			return cmd.run(args[1:], stdout, stderr)
		}
	}

	fmt.Fprintf(stderr, "motex: unknown command %q\n\n", first)
	printRootHelp(stderr)
	return exitUsage
}

func isHelpFlag(s string) bool {
	return s == "-h" || s == "--help" || s == "-help"
}

func printRootHelp(w io.Writer) {
	fmt.Fprintln(w, "motex — pure-Go developer CLI for building, testing, verifying, and releasing mote")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  motex <command> [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, cmd := range commands {
		fmt.Fprintf(w, "  %-15s %s\n", cmd.name, cmd.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Run 'motex <command> --help' for flags and examples.")
}

// findRepoRoot walks up from start (or cwd if empty) looking for both
// apps/cli/go.mod and apps/web/package.json.
func findRepoRoot(start string) (string, error) {
	if start == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("getwd: %w", err)
		}
		start = cwd
	}
	dir, err := filepath.Abs(start)
	if err != nil {
		return "", fmt.Errorf("abs %q: %w", start, err)
	}

	for {
		if fileExists(filepath.Join(dir, "apps", "cli", "go.mod")) &&
			fileExists(filepath.Join(dir, "apps", "web", "package.json")) {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate mote repo root (expected apps/cli/go.mod and apps/web/package.json)")
		}
		dir = parent
	}
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func hasHelpArg(args []string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		if isHelpFlag(a) {
			return true
		}
	}
	return false
}

func formatBytes(n int64) string {
	const (
		kb = 1024
		mb = 1024 * kb
	)
	switch {
	case n >= mb:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(mb))
	case n >= kb:
		return fmt.Sprintf("%.1f KiB", float64(n)/float64(kb))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func formatCmdError(name string, err error) string {
	return strings.TrimSpace(fmt.Sprintf("motex %s: %v", name, err))
}
