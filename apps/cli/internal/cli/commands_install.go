package cli

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/butttons/mote/apps/cli/internal/client"
)

const installUploadTimeoutMs = 300_000

func runInstall(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) == 0 || len(args.Positionals) > 2 {
		return fail(stderr, "Usage: mote install [sessionId] <path-or-app-bundle> [--launch] [--json]")
	}
	var sessionArg, localPath string
	if len(args.Positionals) == 2 {
		sessionArg = strings.TrimSpace(args.Positionals[0])
		localPath = strings.TrimSpace(args.Positionals[1])
	} else {
		localPath = strings.TrimSpace(args.Positionals[0])
	}
	if localPath == "" {
		return fail(stderr, "Usage: mote install [sessionId] <path-or-app-bundle> [--launch] [--json]")
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	launch := args.boolFlag("launch")

	cleanPath := filepath.Clean(localPath)
	info, statErr := os.Stat(cleanPath)
	if statErr != nil {
		return fail(stderr, "failed to access %s: %v", localPath, statErr)
	}

	uploadPath := cleanPath
	filename := filepath.Base(cleanPath)
	size := info.Size()

	if info.IsDir() {
		if !strings.HasSuffix(strings.ToLower(cleanPath), ".app") {
			return fail(stderr, "%s is a directory, not a .app bundle (accepted: .app directory, .app.tar.gz, .tgz, .zip, .apk).", localPath)
		}
		var archiveErr error
		uploadPath, filename, size, archiveErr = archiveAppBundle(cleanPath)
		if archiveErr != nil {
			return fail(stderr, "failed to archive %s: %v", localPath, archiveErr)
		}
		defer os.Remove(uploadPath)
	} else {
		if !info.Mode().IsRegular() {
			return fail(stderr, "%s is not a regular file or .app bundle.", localPath)
		}
		if !isSupportedInstallArchive(filename) {
			return fail(stderr, "unsupported app artifact %q (accepted: .app directory, .app.tar.gz, .tar.gz, .tgz, .zip, .apk).", filename)
		}
	}

	sessionID, resolveErr := resolveSessionForCommand(sessionArg, getenv)
	if resolveErr != nil {
		return fail(stderr, "%v", resolveErr)
	}

	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}

	subpath := "/install"
	if launch {
		subpath = "/install?launch=true"
	}

	raw, err := uploadBinaryToHosts(hosts, sessionID, subpath, uploadPath, filename, size, installUploadTimeoutMs)
	if err != nil {
		return client.FailError(stderr, err)
	}
	if outputFormat == formatJSON {
		client.PrintJSON(stdout, raw)
		return client.ExitOK
	}

	var resp struct {
		OK       bool   `json:"ok"`
		BundleID string `json:"bundleId"`
		Cached   bool   `json:"cached"`
	}
	if json.Unmarshal(raw, &resp) == nil {
		if outputFormat == formatToon {
			fmt.Fprintf(stdout, "ok: %t\nsessionId: %s\nfilename: %s\n", resp.OK, sessionID, filename)
			if resp.BundleID != "" {
				fmt.Fprintf(stdout, "bundleId: %s\n", resp.BundleID)
			}
			if launch {
				fmt.Fprintf(stdout, "launched: true\n")
			}
			return client.ExitOK
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "Installed %s", filename)
		if resp.BundleID != "" {
			fmt.Fprintf(&sb, " (%s)", resp.BundleID)
		}
		if launch {
			sb.WriteString(" and launched")
		}
		fmt.Fprintf(&sb, " on session %s.\n", sessionID)
		fmt.Fprint(stdout, sb.String())
		return client.ExitOK
	}
	return outputSimpleActionResponse(raw, outputFormat, fmt.Sprintf("Installed %s on session %s.", filename, sessionID), sessionID, stdout)
}

func isSupportedInstallArchive(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, ".app.tar.gz") ||
		strings.HasSuffix(lower, ".tar.gz") ||
		strings.HasSuffix(lower, ".tgz") ||
		strings.HasSuffix(lower, ".zip") ||
		strings.HasSuffix(lower, ".apk")
}

// archiveAppBundle creates a temporary gzipped tarball of a .app directory,
// preserving symlinks and file permission bits (including executable bits).
// The caller is responsible for removing archivePath.
func archiveAppBundle(appPath string) (archivePath string, filename string, size int64, err error) {
	absPath, err := filepath.Abs(appPath)
	if err != nil {
		return "", "", 0, err
	}
	baseName := filepath.Base(absPath)
	parentDir := filepath.Dir(absPath)
	filename = baseName + ".tar.gz"

	tmpFile, err := os.CreateTemp("", "mote-app-*.tar.gz")
	if err != nil {
		return "", "", 0, err
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	gzw, err := gzip.NewWriterLevel(tmpFile, gzip.BestSpeed)
	if err != nil {
		cleanup()
		return "", "", 0, err
	}
	tw := tar.NewWriter(gzw)

	walkErr := filepath.WalkDir(absPath, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(parentDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)

		var linkTarget string
		if info.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}

		hdr, err := tar.FileInfoHeader(info, linkTarget)
		if err != nil {
			return err
		}
		hdr.Name = rel
		if info.IsDir() && !strings.HasSuffix(hdr.Name, "/") {
			hdr.Name += "/"
		}
		// Explicitly preserve permission bits.
		hdr.Mode = int64(info.Mode().Perm()) | (hdr.Mode &^ 0o7777)

		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(tw, f)
			_ = f.Close()
			if copyErr != nil {
				return copyErr
			}
		}
		return nil
	})
	if walkErr != nil {
		_ = tw.Close()
		_ = gzw.Close()
		cleanup()
		return "", "", 0, walkErr
	}
	if err := tw.Close(); err != nil {
		_ = gzw.Close()
		cleanup()
		return "", "", 0, err
	}
	if err := gzw.Close(); err != nil {
		cleanup()
		return "", "", 0, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", "", 0, err
	}
	stat, err := os.Stat(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return "", "", 0, err
	}
	return tmpPath, filename, stat.Size(), nil
}

func uploadBinaryToHosts(hosts []client.Host, sessionID, subpath, localPath, filename string, size int64, timeoutMs int) ([]byte, error) {
	return uploadBinaryToHostsWithClient(client.HTTPClient, hosts, sessionID, subpath, localPath, filename, size, timeoutMs)
}

func uploadBinaryToHostsWithClient(httpClient *http.Client, hosts []client.Host, sessionID, subpath, localPath, filename string, size int64, timeoutMs int) ([]byte, error) {
	if httpClient == nil {
		httpClient = client.HTTPClient
	}
	var lastErr error
	for _, host := range hosts {
		file, err := os.Open(localPath)
		if err != nil {
			return nil, fmt.Errorf("failed to open %s: %v", localPath, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
		endpoint := client.SessionURL(host, sessionID, subpath)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, file)
		if reqErr != nil {
			cancel()
			_ = file.Close()
			lastErr = &client.UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", client.URLOrigin(endpoint), reqErr)}
			continue
		}
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-Filename", filename)
		if trimmed := strings.TrimSpace(host.Token); trimmed != "" {
			req.Header.Set("Authorization", "Bearer "+trimmed)
		}
		resp, doErr := httpClient.Do(req)
		_ = file.Close()
		if doErr != nil {
			cancel()
			lastErr = &client.UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", client.URLOrigin(endpoint), doErr)}
			continue
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		cancel()
		if readErr != nil {
			lastErr = &client.UnreachableError{Message: fmt.Sprintf("Cannot reach mote daemon at %s: %v", client.URLOrigin(endpoint), readErr)}
			continue
		}
		apiRes := &client.APIResponse{Status: resp.StatusCode, Body: body, Header: resp.Header}
		if apiRes.Status >= 200 && apiRes.Status < 300 {
			return body, nil
		}
		reqErr = client.ErrorFromResponse(apiRes)
		var apiErr *client.APIRequestError
		if errors.As(reqErr, &apiErr) && !client.IsSessionNotFoundAPIError(apiErr) {
			return nil, reqErr
		}
		lastErr = reqErr
	}
	if lastErr == nil {
		lastErr = &client.UnreachableError{Message: "no hosts configured"}
	}
	return nil, lastErr
}
