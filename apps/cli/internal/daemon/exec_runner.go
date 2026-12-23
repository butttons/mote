package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type CommandOutput struct {
	Stdout     []byte
	Stderr     []byte
	StdoutText string
	StderrText string
	ExitCode   int
}

type CommandOptions struct {
	TimeoutMs    int
	Cwd          string
	Env          map[string]string
	AllowFailure bool
}

type CommandError struct {
	Command  string
	Args     []string
	ExitCode int
	Stderr   string
	Message  string
}

func (e *CommandError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type CommandRunner interface {
	Run(command string, args []string, options CommandOptions) (CommandOutput, error)
	SpawnDetached(command string, args []string, options CommandOptions) (int, error)
	Which(command string) string
	Kill(pid int, signal string) bool
}

type ExecCommandRunner struct{}

func NewExecCommandRunner() *ExecCommandRunner { return &ExecCommandRunner{} }

func truncateText(value string, max int) string {
	if len(value) > max {
		return value[:max] + "..."
	}
	return value
}

func describeCommand(command string, args []string) string {
	if len(args) == 0 {
		return command
	}
	return command + " " + strings.Join(args, " ")
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	index := map[string]int{}
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key := entry
		if eq := strings.IndexByte(entry, '='); eq != -1 {
			key = entry[:eq]
		}
		index[key] = len(out)
		out = append(out, entry)
	}
	for key, value := range overrides {
		if existing, ok := index[key]; ok {
			if value == "" {
				// Remove the key entirely.
				out[existing] = ""
				continue
			}
			out[existing] = key + "=" + value
			continue
		}
		if value == "" {
			continue
		}
		index[key] = len(out)
		out = append(out, key+"="+value)
	}
	filtered := out[:0]
	for _, entry := range out {
		if entry != "" {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func (r *ExecCommandRunner) Run(command string, args []string, options CommandOptions) (CommandOutput, error) {
	return r.runWithInput(command, args, nil, options)
}

func (r *ExecCommandRunner) RunWithInput(command string, args []string, input []byte, options CommandOptions) (CommandOutput, error) {
	return r.runWithInput(command, args, input, options)
}

func (r *ExecCommandRunner) runWithInput(command string, args []string, input []byte, options CommandOptions) (CommandOutput, error) {
	ctx := context.Background()
	var cancel context.CancelFunc
	if options.TimeoutMs > 0 {
		ctx, cancel = context.WithTimeout(ctx, time.Duration(options.TimeoutMs)*time.Millisecond)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, command, args...)
	if options.Cwd != "" {
		cmd.Dir = options.Cwd
	}
	if options.Env != nil {
		cmd.Env = mergeEnv(os.Environ(), options.Env)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	err := cmd.Run()
	stdoutBytes := stdout.Bytes()
	stderrBytes := stderr.Bytes()
	stdoutText := string(stdoutBytes)
	stderrText := strings.TrimSpace(string(stderrBytes))
	exitCode := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			if ctx.Err() == context.DeadlineExceeded {
				return CommandOutput{}, &CommandError{
					Command:  command,
					Args:     args,
					ExitCode: -1,
					Stderr:   stderrText,
					Message:  fmt.Sprintf("Command timed out after %dms: %s", options.TimeoutMs, describeCommand(command, args)),
				}
			}
			return CommandOutput{}, &CommandError{
				Command: command,
				Args:    args,
				Message: fmt.Sprintf("Failed to run %s: %v", describeCommand(command, args), err),
			}
		}
		if ctx.Err() == context.DeadlineExceeded {
			return CommandOutput{}, &CommandError{
				Command:  command,
				Args:     args,
				ExitCode: -1,
				Stderr:   stderrText,
				Message:  fmt.Sprintf("Command timed out after %dms: %s", options.TimeoutMs, describeCommand(command, args)),
			}
		}
	}
	if exitCode != 0 && !options.AllowFailure {
		suffix := ""
		if stderrText != "" {
			suffix = " — " + truncateText(stderrText, 300)
		}
		return CommandOutput{}, &CommandError{
			Command:  command,
			Args:     args,
			ExitCode: exitCode,
			Stderr:   stderrText,
			Message:  fmt.Sprintf("Command failed (%d): %s%s", exitCode, describeCommand(command, args), suffix),
		}
	}
	return CommandOutput{
		Stdout:     stdoutBytes,
		Stderr:     stderrBytes,
		StdoutText: stdoutText,
		StderrText: stderrText,
		ExitCode:   exitCode,
	}, nil
}

func (r *ExecCommandRunner) SpawnDetached(command string, args []string, options CommandOptions) (int, error) {
	cmd := exec.Command(command, args...)
	if options.Cwd != "" {
		cmd.Dir = options.Cwd
	}
	if options.Env != nil {
		cmd.Env = mergeEnv(os.Environ(), options.Env)
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err == nil {
		cmd.Stdin = devNull
		cmd.Stdout = devNull
		cmd.Stderr = devNull
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		if devNull != nil {
			_ = devNull.Close()
		}
		return 0, &CommandError{
			Command: command,
			Args:    args,
			Message: fmt.Sprintf("Failed to start %s: %v", describeCommand(command, args), err),
		}
	}
	pid := cmd.Process.Pid
	go func() {
		_ = cmd.Wait()
		if devNull != nil {
			_ = devNull.Close()
		}
	}()
	return pid, nil
}

func isExecutableFile(candidate string) bool {
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return info.Mode().Perm()&0o111 != 0
}

func (r *ExecCommandRunner) Which(command string) string {
	if strings.ContainsRune(command, os.PathSeparator) || strings.ContainsRune(command, '/') {
		abs, err := filepath.Abs(command)
		if err == nil && isExecutableFile(abs) {
			return abs
		}
		return ""
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, command)
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}

func (r *ExecCommandRunner) Kill(pid int, signal string) bool {
	sig := syscall.SIGTERM
	switch strings.ToUpper(strings.TrimPrefix(signal, "SIG")) {
	case "KILL":
		sig = syscall.SIGKILL
	case "INT":
		sig = syscall.SIGINT
	case "USR1":
		sig = syscall.SIGUSR1
	case "USR2":
		sig = syscall.SIGUSR2
	case "TERM", "":
		sig = syscall.SIGTERM
	}
	if err := syscall.Kill(pid, sig); err != nil {
		return false
	}
	return true
}

func findAdbBinarySync(sdkPaths []string) string {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "adb")
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	for _, sdk := range sdkPaths {
		candidate := filepath.Join(sdk, "platform-tools", "adb")
		if isExecutableFile(candidate) {
			return candidate
		}
	}
	return ""
}
