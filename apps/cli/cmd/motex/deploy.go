package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func runDeployCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || isHelpFlag(args[0]) {
		printDeployHelp(stdout)
		return exitOK
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "web":
		return runDeployWebCmd(rest, stdout, stderr)

	case "telemetry":
		return runDeployCFWorkerCmd("telemetry", filepath.Join("apps", "telemetry"), rest, stdout, stderr)

	case "cloud":
		return runDeployCFWorkerCmd("cloud", filepath.Join("apps", "cloud"), rest, stdout, stderr)

	case "host":
		return runDeployHostCmd(rest, stdout, stderr)

	default:
		fmt.Fprintf(stderr, "motex deploy: unknown subcommand %q\n\n", sub)
		printDeployHelp(stderr)
		return exitUsage
	}
}

func printDeployHelp(w io.Writer) {
	fmt.Fprintln(w, "Usage: motex deploy <subcommand> [flags]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  web        Deploy apps/web via vite build + cf deploy ./dist (optional --skip-build, --profile)")
	fmt.Fprintln(w, "  telemetry  Deploy apps/telemetry via cf deploy (optional --profile / MOTE_CF_PROFILE)")
	fmt.Fprintln(w, "  cloud      Deploy apps/cloud via cf deploy (optional --profile / MOTE_CF_PROFILE)")
	fmt.Fprintln(w, "  host       Build mote, copy to a remote host, restart com.mote.daemon, verify health")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Examples:")
	fmt.Fprintln(w, "  motex deploy web")
	fmt.Fprintln(w, "  motex deploy telemetry")
	fmt.Fprintln(w, "  motex deploy cloud --profile <name>")
	fmt.Fprintln(w, "  motex deploy host --host sim-host")
	fmt.Fprintln(w, "  motex deploy host --host sim-host --skip-build")
}

func runDeployWebCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploy web", flag.ContinueOnError)
	fs.SetOutput(stderr)
	profile := fs.String("profile", "", "Cloudflare cf CLI profile name (default: MOTE_CF_PROFILE or active cf profile)")
	skipBuild := fs.Bool("skip-build", false, "Skip 'vite build' and deploy existing apps/web/dist directly")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex deploy web [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Builds apps/web (unless --skip-build) and deploys ./dist using 'cf deploy' (never wrangler).")
		fmt.Fprintln(stderr, "Uses --profile if set, otherwise MOTE_CF_PROFILE, otherwise the active cf profile.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex deploy web")
		fmt.Fprintln(stderr, "  motex deploy web --skip-build")
		fmt.Fprintln(stderr, "  motex deploy web --profile <name>")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex deploy web: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("deploy web", err))
		return exitFail
	}

	webDir := filepath.Join(root, "apps", "web")
	if !*skipBuild {
		fmt.Fprintln(stdout, "→ pnpm exec vite build (in apps/web)")
		buildCmd := exec.Command("pnpm", "exec", "vite", "build")
		buildCmd.Dir = webDir
		buildCmd.Stdout = stdout
		buildCmd.Stderr = stderr
		if err := buildCmd.Run(); err != nil {
			fmt.Fprintf(stderr, "motex deploy web: %v\n", err)
			return exitFail
		}
	}

	cfArgs := cfDeployArgs(resolveCFProfile(*profile), "./dist")
	pnpmArgs := append([]string{"exec", "cf"}, cfArgs...)
	fmt.Fprintf(stdout, "→ pnpm %s (in apps/web)\n", strings.Join(pnpmArgs, " "))
	cmd := exec.Command("pnpm", pnpmArgs...)
	cmd.Dir = webDir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "motex deploy web: %v\n", err)
		return exitFail
	}
	return exitOK
}

func runDeployCFWorkerCmd(name, relDir string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploy "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	profile := fs.String("profile", "", "Cloudflare cf CLI profile name (default: MOTE_CF_PROFILE or active cf profile)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: motex deploy %s [flags]\n", name)
		fmt.Fprintln(stderr)
		fmt.Fprintf(stderr, "Deploys %s using 'cf deploy' (never wrangler).\n", filepath.ToSlash(relDir))
		fmt.Fprintln(stderr, "Uses --profile if set, otherwise MOTE_CF_PROFILE, otherwise the active cf profile.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintf(stderr, "  motex deploy %s\n", name)
		fmt.Fprintf(stderr, "  motex deploy %s --profile <name>\n", name)
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex deploy %s: unexpected arguments: %s\n", name, strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("deploy "+name, err))
		return exitFail
	}

	cfArgs := cfDeployArgs(resolveCFProfile(*profile))
	pnpmArgs := append([]string{"exec", "cf"}, cfArgs...)
	fmt.Fprintf(stdout, "→ pnpm %s (in %s)\n", strings.Join(pnpmArgs, " "), filepath.ToSlash(relDir))
	cmd := exec.Command("pnpm", pnpmArgs...)
	cmd.Dir = filepath.Join(root, relDir)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "motex deploy %s: %v\n", name, err)
		return exitFail
	}
	return exitOK
}

func resolveCFProfile(flagVal string) string {
	if p := strings.TrimSpace(flagVal); p != "" {
		return p
	}
	return strings.TrimSpace(os.Getenv("MOTE_CF_PROFILE"))
}

func cfDeployArgs(profile string, extra ...string) []string {
	args := []string{"deploy"}
	args = append(args, extra...)
	if p := strings.TrimSpace(profile); p != "" {
		args = append(args, "--profile", p)
	}
	return args
}

func runDeployHostCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("deploy host", flag.ContinueOnError)
	fs.SetOutput(stderr)
	host := fs.String("host", "", "SSH host alias to deploy mote to (required)")
	skipBuild := fs.Bool("skip-build", false, "Skip building apps/cli/bin/mote before uploading")
	remoteBin := fs.String("remote-path", "", "Remote path for mote binary (default: resolved via 'command -v mote' on host)")
	healthPort := fs.Int("port", 6080, "Daemon port on remote host for /api/health verification")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex deploy host [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Builds mote, uploads the binary to a remote host over SSH, restarts")
		fmt.Fprintln(stderr, "com.mote.daemon via launchctl, and verifies /api/health reports online.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex deploy host --host sim-host")
		fmt.Fprintln(stderr, "  motex deploy host --host sim-host --skip-build")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex deploy host: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}
	if strings.TrimSpace(*host) == "" {
		fmt.Fprintln(stderr, "motex deploy host: --host is required")
		fs.Usage()
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("deploy host", err))
		return exitFail
	}

	binPath := filepath.Join(root, "apps", "cli", "bin", "mote")
	if !*skipBuild {
		if err := buildMote(root, false, false, binPath, stdout, stderr); err != nil {
			fmt.Fprintln(stderr, formatCmdError("deploy host", err))
			return exitFail
		}
	}
	if !fileExists(binPath) {
		fmt.Fprintf(stderr, "motex deploy host: binary not found: %s\n", binPath)
		return exitFail
	}

	targetPath := *remoteBin
	if targetPath == "" {
		cmd := exec.Command("ssh", *host, "command -v mote || echo /usr/local/bin/mote")
		out, err := cmd.Output()
		if err != nil {
			fmt.Fprintf(stderr, "motex deploy host: resolve remote mote path on %s: %v\n", *host, err)
			return exitFail
		}
		targetPath = strings.TrimSpace(string(out))
	}

	stagePath := targetPath + ".motex.tmp"
	fmt.Fprintf(stdout, "→ scp %s %s:%s\n", binPath, *host, stagePath)
	scp := exec.Command("scp", binPath, fmt.Sprintf("%s:%s", *host, stagePath))
	scp.Stdout = stdout
	scp.Stderr = stderr
	if err := scp.Run(); err != nil {
		fmt.Fprintf(stderr, "motex deploy host: scp failed: %v\n", err)
		return exitFail
	}

	remoteScript := fmt.Sprintf(
		"set -euo pipefail; chmod +x %q; mv %q %q; "+
			"plist=\"$HOME/Library/LaunchAgents/com.mote.daemon.plist\"; "+
			"if [ -f \"$plist\" ]; then launchctl bootout \"gui/$(id -u)/com.mote.daemon\" 2>/dev/null || true; launchctl bootstrap \"gui/$(id -u)\" \"$plist\"; "+
			"else launchctl kickstart -k \"gui/$(id -u)/com.mote.daemon\"; fi; "+
			"for _ in $(seq 1 20); do body=$(curl -fsS http://127.0.0.1:%d/api/health 2>/dev/null || true); "+
			"if echo \"$body\" | grep -q '\"status\":\"online\"'; then echo \"$body\"; exit 0; fi; sleep 0.5; done; "+
			"echo 'health check did not report online' >&2; exit 1",
		stagePath, stagePath, targetPath, *healthPort,
	)
	fmt.Fprintf(stdout, "→ ssh %s (install, restart com.mote.daemon, verify /api/health)\n", *host)
	sshCmd := exec.Command("ssh", *host, remoteScript)
	sshCmd.Stdout = stdout
	sshCmd.Stderr = stderr
	if err := sshCmd.Run(); err != nil {
		fmt.Fprintf(stderr, "motex deploy host: remote restart/health check failed: %v\n", err)
		return exitFail
	}

	fmt.Fprintf(stdout, "motex deploy host: %s is online\n", *host)
	return exitOK
}
