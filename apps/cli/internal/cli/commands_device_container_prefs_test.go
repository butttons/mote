package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestDeviceContainerAndPrefsUsageValidation(t *testing.T) {
	getenv := func(string) string { return "" }

	tests := []struct {
		name string
		fn   func(ParsedArgs, func(string) string, *bytes.Buffer, *bytes.Buffer) int
		args ParsedArgs
		want string
	}{
		{
			name: "container missing subcommand",
			fn: func(a ParsedArgs, g func(string) string, o, e *bytes.Buffer) int {
				return runContainer(a, g, o, e)
			},
			args: ParsedArgs{},
			want: "Usage: mote device container",
		},
		{
			name: "container ls missing app",
			fn: func(a ParsedArgs, g func(string) string, o, e *bytes.Buffer) int {
				return runContainer(a, g, o, e)
			},
			args: ParsedArgs{Positionals: []string{"ls"}},
			want: "Usage: mote device container ls",
		},
		{
			name: "container write missing --in",
			fn: func(a ParsedArgs, g func(string) string, o, e *bytes.Buffer) int {
				return runContainer(a, g, o, e)
			},
			args: ParsedArgs{Positionals: []string{"write", "com.example.app", "a.txt"}},
			want: "--in <file> is required",
		},
		{
			name: "prefs missing subcommand",
			fn: func(a ParsedArgs, g func(string) string, o, e *bytes.Buffer) int {
				return runPrefs(a, g, o, e)
			},
			args: ParsedArgs{},
			want: "Usage: mote device prefs",
		},
		{
			name: "prefs set invalid type",
			fn: func(a ParsedArgs, g func(string) string, o, e *bytes.Buffer) int {
				return runPrefs(a, g, o, e)
			},
			args: ParsedArgs{
				Positionals: []string{"set", "com.example.app", "k", "v"},
				Flags:       map[string]any{"type": "object"},
			},
			want: "--type must be string, int, bool, or float",
		},
		{
			name: "prefs delete missing key",
			fn: func(a ParsedArgs, g func(string) string, o, e *bytes.Buffer) int {
				return runPrefs(a, g, o, e)
			},
			args: ParsedArgs{Positionals: []string{"delete", "com.example.app"}},
			want: "Usage: mote device prefs delete",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := tc.fn(tc.args, getenv, &out, &errBuf)
			if code == 0 {
				t.Fatalf("expected non-zero exit code")
			}
			if !strings.Contains(errBuf.String(), tc.want) {
				t.Fatalf("stderr %q does not contain %q", errBuf.String(), tc.want)
			}
		})
	}
}
