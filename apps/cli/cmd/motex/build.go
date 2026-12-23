package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func runBuildCmd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(stderr)
	skipWeb := fs.Bool("skip-web", false, "Skip pnpm web build and embedded asset sync")
	webOnly := fs.Bool("web-only", false, "Build apps/web and sync embedded assets without compiling the Go binary")
	outPath := fs.String("out", "", "Output binary path (default: apps/cli/bin/mote)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: motex build [flags]")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Builds apps/web, syncs apps/web/dist into apps/cli/internal/webui/assets")
		fmt.Fprintln(stderr, "(preserving .gitkeep and removing *.map files), syncs skills/mote into")
		fmt.Fprintln(stderr, "apps/cli/internal/cli/skilldocs, and compiles the mote binary.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Flags:")
		fs.PrintDefaults()
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Examples:")
		fmt.Fprintln(stderr, "  motex build")
		fmt.Fprintln(stderr, "  motex build --web-only")
		fmt.Fprintln(stderr, "  motex build --skip-web")
		fmt.Fprintln(stderr, "  motex build --out /tmp/mote")
	}

	if hasHelpArg(args) {
		fs.Usage()
		return exitOK
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "motex build: unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		fs.Usage()
		return exitUsage
	}

	if *skipWeb && *webOnly {
		fmt.Fprintln(stderr, "motex build: --web-only and --skip-web cannot be used together")
		fs.Usage()
		return exitUsage
	}

	root, err := findRepoRoot("")
	if err != nil {
		fmt.Fprintln(stderr, formatCmdError("build", err))
		return exitFail
	}

	if err := buildMote(root, *skipWeb, *webOnly, *outPath, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, formatCmdError("build", err))
		return exitFail
	}
	return exitOK
}

func buildMote(root string, skipWeb, webOnly bool, outPath string, stdout, stderr io.Writer) error {
	if !skipWeb {
		cmd := exec.Command("pnpm", "--filter", "@mote/web", "build")
		cmd.Dir = root
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("web build failed: %w", err)
		}

		distDir := filepath.Join(root, "apps", "web", "dist")
		assetsDir := filepath.Join(root, "apps", "cli", "internal", "webui", "assets")
		totalBytes, err := syncViewerAssets(distDir, assetsDir)
		if err != nil {
			return fmt.Errorf("bundle-viewer: %w", err)
		}
		fmt.Fprintf(stdout, "viewer bundled into %s (%s)\n", assetsDir, formatBytes(totalBytes))
	}

	if webOnly {
		return nil
	}

	skillsSrcDir := filepath.Join(root, "skills", "mote")
	skillsDstDir := filepath.Join(root, "apps", "cli", "internal", "cli", "skilldocs")
	skillCount, skillBytes, err := syncSkillDocs(skillsSrcDir, skillsDstDir)
	if err != nil {
		return fmt.Errorf("sync-skills: %w", err)
	}
	fmt.Fprintf(stdout, "synced %d skill doc(s) into %s (%s)\n", skillCount, skillsDstDir, formatBytes(skillBytes))

	target := outPath
	if target == "" {
		target = filepath.Join(root, "apps", "cli", "bin", "mote")
	} else {
		abs, err := filepath.Abs(target)
		if err != nil {
			return fmt.Errorf("resolve output path %q: %w", target, err)
		}
		target = abs
	}

	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return fmt.Errorf("mkdir %q: %w", filepath.Dir(target), err)
	}

	cmd := exec.Command("go", "build", "-ldflags=-s -w", "-o", target, ".")
	cmd.Dir = filepath.Join(root, "apps", "cli")
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go build failed: %w", err)
	}

	if skipWeb {
		fmt.Fprintf(stdout, "built %s (skipped web build)\n", target)
	} else {
		fmt.Fprintf(stdout, "built %s with the viewer bundled\n", target)
	}
	return nil
}

// syncSkillDocs mirrors skills/mote/SKILL.md and skills/mote/references/*.md
// into dstDir so the CLI embeds the single source of truth from the repo root.
func syncSkillDocs(srcDir, dstDir string) (int, int64, error) {
	skillPath := filepath.Join(srcDir, "SKILL.md")
	if !fileExists(skillPath) {
		return 0, 0, fmt.Errorf("%s not found", skillPath)
	}

	refsDir := filepath.Join(srcDir, "references")
	refEntries, err := os.ReadDir(refsDir)
	if err != nil {
		return 0, 0, fmt.Errorf("read %s: %w", refsDir, err)
	}

	if err := os.RemoveAll(dstDir); err != nil {
		return 0, 0, err
	}
	dstRefsDir := filepath.Join(dstDir, "references")
	if err := os.MkdirAll(dstRefsDir, 0o755); err != nil {
		return 0, 0, err
	}

	var count int
	var totalBytes int64

	dstSkill := filepath.Join(dstDir, "SKILL.md")
	if err := copyFile(skillPath, dstSkill); err != nil {
		return 0, 0, err
	}
	info, err := os.Stat(dstSkill)
	if err != nil {
		return 0, 0, err
	}
	count++
	totalBytes += info.Size()

	for _, entry := range refEntries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		src := filepath.Join(refsDir, entry.Name())
		dst := filepath.Join(dstRefsDir, entry.Name())
		if err := copyFile(src, dst); err != nil {
			return 0, 0, err
		}
		info, err := os.Stat(dst)
		if err != nil {
			return 0, 0, err
		}
		count++
		totalBytes += info.Size()
	}

	return count, totalBytes, nil
}

// syncViewerAssets mirrors distDir into assetsDir, preserving .gitkeep,
// removing *.map files, verifying index.html exists, and returning total bytes.
func syncViewerAssets(distDir, assetsDir string) (int64, error) {
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		return 0, err
	}

	entries, err := os.ReadDir(assetsDir)
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		if entry.Name() == ".gitkeep" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(assetsDir, entry.Name())); err != nil {
			return 0, err
		}
	}

	if err := copyDirFiltered(distDir, assetsDir, func(path string) bool {
		return strings.HasSuffix(path, ".map")
	}); err != nil {
		return 0, err
	}

	indexPath := filepath.Join(assetsDir, "index.html")
	if !fileExists(indexPath) {
		return 0, fmt.Errorf("%s missing after copy", indexPath)
	}

	var total int64
	err = filepath.WalkDir(assetsDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func copyDirFiltered(src, dst string, skip func(relPath string) bool) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if skip != nil && skip(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Close()
}
