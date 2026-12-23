package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

func runTestCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	fs.SetOutput(stderr)
	withWeb := fs.Bool("web", false, "Also run pnpm --filter @mote/web typecheck and test")
	withAll := fs.Bool("all", false, "Also run web typecheck/tests, apps/telemetry tests, and apps/cloud tests")
	race := fs.Bool("race", false, "Pass -race to go test")
	verbose := fs.Bool("verbose", false, "Pass -v to go test")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex test [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Runs 'go test ./...' in apps/cli, and optionally web, telemetry, and cloud tests.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex test")
		fmt.Fprintln(stderr, "  motex test --race --verbose")
		fmt.Fprintln(stderr, "  motex test --web")
		fmt.Fprintln(stderr, "  motex test --all")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex test: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("test", err))
		return exitFail
	}

	goArgs := []string{"test"}
	if *race {
		goArgs = append(goArgs, "-race")
	}
	if *verbose {
		goArgs = append(goArgs, "-v")
	}
	goArgs = append(goArgs, "./...")

	fmt.Fprintf(stdout, "→ go %s (in apps/cli)\n", strings.Join(goArgs, " "))
	cmd := exec.Command("go", goArgs...)
	cmd.Dir = filepath.Join(root, "apps", "cli")
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		fmt.Fprintf(stderr, "motex test: go test failed: %v\n", err)
		return exitFail
	}

	if *withWeb || *withAll {
		for _, script := range []string{"typecheck", "test"} {
			fmt.Fprintf(stdout, "→ pnpm --filter @mote/web %s\n", script)
			wcmd := exec.Command("pnpm", "--filter", "@mote/web", script)
			wcmd.Dir = root
			wcmd.Stdout = stdout
			wcmd.Stderr = stderr
			if err := wcmd.Run(); err != nil {
				fmt.Fprintf(stderr, "motex test: web %s failed: %v\n", script, err)
				return exitFail
			}
		}
	}

	if *withAll {
		fmt.Fprintln(stdout, "→ node --test src/index.test.mjs (in apps/telemetry)")
		tcmd := exec.Command("node", "--test", "src/index.test.mjs")
		tcmd.Dir = filepath.Join(root, "apps", "telemetry")
		tcmd.Stdout = stdout
		tcmd.Stderr = stderr
		if err := tcmd.Run(); err != nil {
			fmt.Fprintf(stderr, "motex test: telemetry test failed: %v\n", err)
			return exitFail
		}

		fmt.Fprintln(stdout, "→ pnpm --filter @mote/cloud test")
		ccmd := exec.Command("pnpm", "--filter", "@mote/cloud", "test")
		ccmd.Dir = root
		ccmd.Stdout = stdout
		ccmd.Stderr = stderr
		if err := ccmd.Run(); err != nil {
			fmt.Fprintf(stderr, "motex test: cloud test failed: %v\n", err)
			return exitFail
		}
	}

	fmt.Fprintln(stdout, "motex test: ok")
	return exitOK
}

var fuzzFuncRE = regexp.MustCompile(`(?m)^func\s+(Fuzz[A-Za-z0-9_]*)\s*\(\s*[A-Za-z0-9_]+\s+\*testing\.F\s*\)`)

type fuzzTarget struct {
	pkg  string
	name string
}

func runFuzzCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("fuzz", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fuzzTime := fs.String("time", "10s", "Duration passed to -fuzztime for each target")
	pattern := fs.String("pattern", "Fuzz", "Filter pattern (regexp or substring) for fuzz target names")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex fuzz [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Discovers Fuzz* functions in apps/cli/... and runs them sequentially.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex fuzz")
		fmt.Fprintln(stderr, "  motex fuzz --time 30s --pattern FuzzParse")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex fuzz: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("fuzz", err))
		return exitFail
	}

	cliDir := filepath.Join(root, "apps", "cli")
	targets, err := discoverFuzzTargets(cliDir, *pattern)
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("fuzz", err))
		return exitFail
	}

	if len(targets) == 0 {
		fmt.Fprintf(stdout, "motex fuzz: no Fuzz* targets matching %q found in apps/cli/...\n", *pattern)
		return exitOK
	}

	type fuzzResult struct {
		target   fuzzTarget
		ok       bool
		duration time.Duration
	}
	results := make([]fuzzResult, 0, len(targets))
	failed := 0

	for _, t := range targets {
		start := time.Now()
		fmt.Fprintf(stdout, "→ fuzzing %s %s (%s)\n", t.pkg, t.name, *fuzzTime)
		cmd := exec.Command("go", "test", "-run=^$", "-fuzz=^"+regexp.QuoteMeta(t.name)+"$", "-fuzztime="+*fuzzTime, t.pkg)
		cmd.Dir = cliDir
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		err := cmd.Run()
		res := fuzzResult{target: t, ok: err == nil, duration: time.Since(start)}
		results = append(results, res)
		if !res.ok {
			failed++
		}
	}

	fmt.Fprintln(stdout)
	fmt.Fprintln(stdout, "Fuzz summary:")
	for _, r := range results {
		status := "PASS"
		if !r.ok {
			status = "FAIL"
		}
		fmt.Fprintf(stdout, "  [%s] %s %s (%s)\n", status, r.target.pkg, r.target.name, r.duration.Round(time.Millisecond))
	}

	if failed > 0 {
		fmt.Fprintf(stderr, "motex fuzz: %d/%d target(s) failed\n", failed, len(results))
		return exitFail
	}
	fmt.Fprintf(stdout, "motex fuzz: %d/%d target(s) passed\n", len(results), len(results))
	return exitOK
}

func discoverFuzzTargets(cliDir, pattern string) ([]fuzzTarget, error) {
	matcher, err := regexp.Compile(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid --pattern %q: %w", pattern, err)
	}

	seen := make(map[fuzzTarget]bool)
	var targets []fuzzTarget

	walkErr := filepath.WalkDir(cliDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" || name == "assets" || name == "bin" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relDir, err := filepath.Rel(cliDir, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg := "."
		if relDir != "." {
			pkg = "./" + filepath.ToSlash(relDir)
		}

		for _, m := range fuzzFuncRE.FindAllSubmatch(data, -1) {
			name := string(m[1])
			if !matcher.MatchString(name) {
				continue
			}
			t := fuzzTarget{pkg: pkg, name: name}
			if !seen[t] {
				seen[t] = true
				targets = append(targets, t)
			}
		}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}

	sort.Slice(targets, func(i, j int) bool {
		if targets[i].pkg != targets[j].pkg {
			return targets[i].pkg < targets[j].pkg
		}
		return targets[i].name < targets[j].name
	})
	return targets, nil
}
