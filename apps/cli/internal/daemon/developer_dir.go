package daemon

import (
	"fmt"
	"io"
	"os"
	"strings"
)

// SanitizeDeveloperDir validates DEVELOPER_DIR inherited from the daemon's
// environment. LaunchAgents keep stale EnvironmentVariables across
// `launchctl kickstart -k`, so a deleted Xcode bundle can otherwise make every
// xcrun simctl invocation fail silently. If DEVELOPER_DIR points at a missing
// or inaccessible directory, warn and unset it so xcrun and the native helpers
// fall back to xcode-select / the default Xcode.
func SanitizeDeveloperDir(lookup func(string) string, unset func(string) error, warn io.Writer) {
	if lookup == nil {
		lookup = os.Getenv
	}
	if unset == nil {
		unset = os.Unsetenv
	}
	if warn == nil {
		warn = os.Stderr
	}
	dir := strings.TrimSpace(lookup("DEVELOPER_DIR"))
	if dir == "" {
		return
	}
	reason := ""
	info, err := os.Stat(dir)
	if err != nil {
		reason = err.Error()
	} else if !info.IsDir() {
		reason = "not a directory"
	} else if _, readErr := os.ReadDir(dir); readErr != nil {
		reason = readErr.Error()
	}
	if reason == "" {
		return
	}
	if err := unset("DEVELOPER_DIR"); err != nil {
		fmt.Fprintf(warn, "[mote] warning: DEVELOPER_DIR=%q is not usable (%s) and could not be unset: %v; xcrun may fail until the daemon is restarted\n", dir, reason, err)
		return
	}
	fmt.Fprintf(warn, "[mote] warning: DEVELOPER_DIR=%q is not usable (%s); clearing it and falling back to xcode-select\n", dir, reason)
}
