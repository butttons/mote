package main

import (
	"flag"
	"fmt"
	"io"
	"strings"
)

func runBenchCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	platform := fs.String("platform", "all", "Target platform (ios, android, or all)")
	flow := fs.String("flow", "all", "Benchmark flow name (e.g. cold-boot, snapshot, tap, scroll)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex bench [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Runs performance benchmarks across mote device flows.")
		fmt.Fprintln(stderr, "Pure-Go runner will be wired here once the Go bench port lands.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex bench --platform ios --flow snapshot")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex bench: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	fmt.Fprintf(stdout, "motex bench: pure-Go benchmark runner is pending wire-up (platform=%s flow=%s).\n", *platform, *flow)
	return exitOK
}
