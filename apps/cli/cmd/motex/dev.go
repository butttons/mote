package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func runDevCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dev", flag.ContinueOnError)
	fs.SetOutput(stderr)
	host := fs.String("host", "127.0.0.1", "Host interface for the Vite dev server")
	port := fs.Int("port", 5173, "Port for the Vite dev server")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex dev [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Starts the local @mote/web Vite dev server with inherited stdio.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex dev")
		fmt.Fprintln(stderr, "  motex dev --host 0.0.0.0 --port 5173")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex dev: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}
	if strings.TrimSpace(*host) == "" {
		fmt.Fprintln(stderr, "motex dev: --host must not be empty")
		fs.Usage()
		return exitUsage
	}
	if *port <= 0 || *port > 65535 {
		fmt.Fprintf(stderr, "motex dev: invalid --port %d (must be 1-65535)\n", *port)
		fs.Usage()
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("dev", err))
		return exitFail
	}

	pnpmArgs := devWebArgs(*host, *port)
	fmt.Fprintf(stdout, "→ pnpm %s\n", strings.Join(pnpmArgs, " "))
	cmd := exec.Command("pnpm", pnpmArgs...)
	cmd.Dir = root
	cmd.Stdin = os.Stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "motex dev: %v\n", err)
		return exitFail
	}
	return exitOK
}

func devWebArgs(host string, port int) []string {
	return []string{"--filter", "@mote/web", "dev", "--", "--host", host, "--port", strconv.Itoa(port)}
}
