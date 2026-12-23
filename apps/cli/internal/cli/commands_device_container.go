package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func runContainer(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 {
		return fail(stderr, "Usage: mote device container <ls|read|write> ...")
	}
	action := strings.ToLower(strings.TrimSpace(args.Positionals[0]))
	subArgs := withPositionals(args, args.Positionals[1:])
	switch action {
	case "ls":
		return runContainerLs(subArgs, getenv, stdout, stderr)
	case "read":
		return runContainerRead(subArgs, getenv, stdout, stderr)
	case "write":
		return runContainerWrite(subArgs, getenv, stdout, stderr)
	default:
		return fail(stderr, "Unknown container subcommand %q. Use ls, read, or write.", action)
	}
}

func runContainerLs(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) < 1 || len(rest) > 2 {
		return fail(stderr, "Usage: mote device container ls [sessionId] <app> [path] [--json]")
	}
	app := strings.TrimSpace(rest[0])
	relPath := ""
	if len(rest) == 2 {
		relPath = rest[1]
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	q := url.Values{}
	q.Set("app", app)
	if relPath != "" {
		q.Set("path", relPath)
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	_, raw, err := client.RequestOnHosts(hosts, "GET", sessionID, "/container?"+q.Encode(), nil, 30_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == "json" {
		_, _ = fmt.Fprintln(stdout, strings.TrimSpace(string(raw)))
		return 0
	}
	var resp struct {
		Entries []struct {
			Name    string `json:"name"`
			IsDir   bool   `json:"isDir"`
			Size    int64  `json:"size"`
			ModTime string `json:"modTime"`
		} `json:"entries"`
	}
	if jsonErr := json.Unmarshal(raw, &resp); jsonErr != nil {
		_, _ = fmt.Fprintln(stdout, strings.TrimSpace(string(raw)))
		return 0
	}
	for _, e := range resp.Entries {
		kind := "file"
		if e.IsDir {
			kind = "dir "
		}
		_, _ = fmt.Fprintf(stdout, "%s  %10d  %s  %s\n", kind, e.Size, e.ModTime, e.Name)
	}
	return 0
}

func runContainerRead(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) != 2 {
		return fail(stderr, "Usage: mote device container read [sessionId] <app> <path> [--out <file>] [--json]")
	}
	app := strings.TrimSpace(rest[0])
	relPath := rest[1]
	outPath, _ := args.stringFlag("out")
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	q := url.Values{}
	q.Set("app", app)
	q.Set("path", relPath)
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	data, truncated, err := requestRawOnHosts(hosts, "GET", sessionID, "/container/file?"+q.Encode(), nil, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outPath != "" {
		if writeErr := os.WriteFile(outPath, data, 0o644); writeErr != nil {
			return fail(stderr, "Failed to write %s: %v", outPath, writeErr)
		}
		if outputFormat == "json" {
			b, _ := json.Marshal(map[string]any{
				"ok":        true,
				"sessionId": sessionID,
				"app":       app,
				"path":      relPath,
				"out":       outPath,
				"sizeBytes": len(data),
				"truncated": truncated,
			})
			_, _ = fmt.Fprintln(stdout, string(b))
			return 0
		}
		_, _ = fmt.Fprintf(stdout, "Wrote %d bytes to %s\n", len(data), outPath)
		return 0
	}
	if outputFormat == "json" {
		b, _ := json.Marshal(map[string]any{
			"ok":            true,
			"sessionId":     sessionID,
			"app":           app,
			"path":          relPath,
			"sizeBytes":     len(data),
			"truncated":     truncated,
			"contentBase64": base64.StdEncoding.EncodeToString(data),
		})
		_, _ = fmt.Fprintln(stdout, string(b))
		return 0
	}
	_, _ = stdout.Write(data)
	return 0
}

func runContainerWrite(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	explicit, rest := splitOptionalActionSession(args.Positionals, getenv)
	if len(rest) != 2 {
		return fail(stderr, "Usage: mote device container write [sessionId] <app> <path> --in <file> [--json]")
	}
	app := strings.TrimSpace(rest[0])
	relPath := rest[1]
	inPath, ok := args.stringFlag("in")
	if !ok || strings.TrimSpace(inPath) == "" {
		return fail(stderr, "--in <file> is required for container write.")
	}
	data, readErr := os.ReadFile(inPath)
	if readErr != nil {
		return fail(stderr, "Failed to read %s: %v", inPath, readErr)
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	sessionID, resolveErr := resolveSessionForCommand(explicit, getenv)
	if resolveErr != nil {
		return client.FailError(stderr, resolveErr)
	}
	q := url.Values{}
	q.Set("app", app)
	q.Set("path", relPath)
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	raw, _, err := requestRawOnHosts(hosts, "PUT", sessionID, "/container/file?"+q.Encode(), data, 60_000)
	if err != nil {
		return client.FailError(stderr, err)
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Wrote %d bytes to %s (%s).", len(data), relPath, app), sessionID, stdout)
}

func requestRawOnHosts(hosts []client.Host, method, sessionID, suffix string, body []byte, timeoutMs int) ([]byte, bool, error) {
	if len(hosts) == 0 {
		return nil, false, fmt.Errorf("no mote host configured")
	}
	var lastErr error
	for _, host := range hosts {
		endpoint := strings.TrimRight(host.URL, "/") + "/api/sessions/" + url.PathEscape(sessionID) + suffix
		var bodyReader io.Reader
		if body != nil {
			bodyReader = bytes.NewReader(body)
		}
		req, err := http.NewRequest(method, endpoint, bodyReader)
		if err != nil {
			lastErr = err
			continue
		}
		if host.Token != "" {
			req.Header.Set("Authorization", "Bearer "+host.Token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		client := &http.Client{Timeout: time.Duration(timeoutMs) * time.Millisecond}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode >= 400 {
			return nil, false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		truncated := strings.EqualFold(resp.Header.Get("X-Mote-Truncated"), "true")
		return raw, truncated, nil
	}
	return nil, false, lastErr
}
