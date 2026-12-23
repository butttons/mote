package cli

import (
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func runFile(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 {
		return fail(stderr, "Usage: mote file push <sessionId> <localPath> [--json]")
	}
	sub := strings.ToLower(strings.TrimSpace(args.Positionals[0]))
	subArgs := withPositionals(args, args.Positionals[1:])
	switch sub {
	case "push":
		return runFilePush(subArgs, getenv, stdout, stderr)
	default:
		return fail(stderr, "unknown file subcommand %q. Try: mote file push <sessionId> <localPath> [--json]", sub)
	}
}

func runFilePush(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) < 2 {
		return fail(stderr, "Usage: mote file push <sessionId> <localPath> [--json]")
	}
	sessionID := strings.TrimSpace(args.Positionals[0])
	localPath := strings.TrimSpace(args.Positionals[1])
	if sessionID == "" || localPath == "" {
		return fail(stderr, "Usage: mote file push <sessionId> <localPath> [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	info, statErr := os.Stat(localPath)
	if statErr != nil {
		return fail(stderr, "failed to access %s: %v", localPath, statErr)
	}
	if !info.Mode().IsRegular() {
		return fail(stderr, "%s is not a regular file.", localPath)
	}
	filename := filepath.Base(localPath)
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	raw, err := uploadFileToHosts(hosts, sessionID, localPath, filename, info.Size(), 120_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}
	var resp struct {
		OK         bool   `json:"ok"`
		SessionID  string `json:"sessionId"`
		Platform   string `json:"platform"`
		Filename   string `json:"filename"`
		RemotePath string `json:"remotePath"`
		SizeBytes  int64  `json:"sizeBytes"`
	}
	if json.Unmarshal(raw, &resp) == nil && resp.RemotePath != "" {
		if outputFormat == formatToon {
			fmt.Fprintf(stdout, "ok: %t\nsessionId: %s\nplatform: %s\nfilename: %s\nremotePath: %s\nsizeBytes: %d\n",
				resp.OK, resp.SessionID, resp.Platform, resp.Filename, resp.RemotePath, resp.SizeBytes)
			return client.ExitOK
		}
		fmt.Fprintf(stdout, "Pushed %s (%d bytes) to %s on session %s.\n", resp.Filename, resp.SizeBytes, resp.RemotePath, resp.SessionID)
		return client.ExitOK
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Pushed %s to session %s.", filename, sessionID), sessionID, stdout)
}

func uploadFileToHosts(hosts []client.Host, sessionID, localPath, filename string, size int64, timeoutMs int) ([]byte, error) {
	return uploadBinaryToHosts(hosts, sessionID, "/files", localPath, filename, size, timeoutMs)
}
