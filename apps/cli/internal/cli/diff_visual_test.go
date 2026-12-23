package cli

import (
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeDiffTestPNG(t *testing.T, path string, width, height int, pixel func(x, y int) color.RGBA) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, pixel(x, y))
		}
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(file, img); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestVisualDiffCountsChangedPixels(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "before.png")
	after := filepath.Join(dir, "after.png")
	black := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	writeDiffTestPNG(t, before, 20, 20, func(x, y int) color.RGBA { return black })
	writeDiffTestPNG(t, after, 20, 20, func(x, y int) color.RGBA {
		if y == 5 && x < 10 {
			return white
		}
		return black
	})

	code, stdout, stderr := runCLI(t, []string{"diff", "--visual", before, after, "--json"}, testGetenv(t.TempDir(), nil))
	if code != 0 || stderr != "" {
		t.Fatalf("visual diff code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var result VisualDiffResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout)
	}
	if !result.OK || result.Width != 20 || result.Height != 20 ||
		result.TotalPixels != 400 || result.ChangedPixels != 10 ||
		result.ChangedPercent != 2.5 || result.MaskedStatusBar || result.Threshold != 0 {
		t.Fatalf("result = %#v", result)
	}
}

func TestVisualDiffThreshold(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "before.png")
	after := filepath.Join(dir, "after.png")
	writeDiffTestPNG(t, before, 10, 10, func(x, y int) color.RGBA { return color.RGBA{A: 255} })
	writeDiffTestPNG(t, after, 10, 10, func(x, y int) color.RGBA {
		if y == 2 && x < 5 {
			return color.RGBA{R: 10, A: 255}
		}
		return color.RGBA{A: 255}
	})

	// Delta 10 is strictly greater than threshold 9 but not threshold 10.
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"diff", "--visual", before, after, "--json"}, 5},
		{[]string{"diff", "--visual", before, after, "--threshold", "9", "--json"}, 5},
		{[]string{"diff", "--visual", before, after, "--threshold", "10", "--json"}, 0},
		{[]string{"diff", "--visual", before, after, "--threshold=255", "--json"}, 0},
	} {
		code, stdout, stderr := runCLI(t, tc.args, testGetenv(t.TempDir(), nil))
		if code != 0 || stderr != "" {
			t.Fatalf("args %v code=%d stderr=%q", tc.args, code, stderr)
		}
		var result VisualDiffResult
		if err := json.Unmarshal([]byte(stdout), &result); err != nil {
			t.Fatalf("args %v json: %v", tc.args, err)
		}
		if result.ChangedPixels != tc.want {
			t.Fatalf("args %v changed=%d want=%d", tc.args, result.ChangedPixels, tc.want)
		}
	}
}

func TestVisualDiffMaskStatusBarExplicitAndAutoMobile(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "before.png")
	after := filepath.Join(dir, "after.png")

	// Desktop landscape image: only masked when --mask-status-bar is set.
	writeDiffTestPNG(t, before, 200, 100, func(x, y int) color.RGBA { return color.RGBA{A: 255} })
	writeDiffTestPNG(t, after, 200, 100, func(x, y int) color.RGBA {
		if y < 6 || (y == 10 && x < 2) {
			return color.RGBA{R: 255, A: 255}
		}
		return color.RGBA{A: 255}
	})
	code, stdout, stderr := runCLI(t, []string{"diff", "--visual", before, after, "--json"}, testGetenv(t.TempDir(), nil))
	if code != 0 || stderr != "" {
		t.Fatalf("unmasked desktop code=%d stderr=%q", code, stderr)
	}
	var result VisualDiffResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.MaskedStatusBar || result.ChangedPixels != 1202 {
		t.Fatalf("unmasked desktop result = %#v", result)
	}

	code, stdout, stderr = runCLI(t, []string{"diff", "--visual", before, after, "--mask-status-bar", "--json"}, testGetenv(t.TempDir(), nil))
	if code != 0 || stderr != "" {
		t.Fatalf("masked desktop code=%d stderr=%q", code, stderr)
	}
	result = VisualDiffResult{}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.MaskedStatusBar || result.MaskHeight != 6 || result.TotalPixels != 18800 || result.ChangedPixels != 2 {
		t.Fatalf("masked desktop result = %#v", result)
	}

	// Mobile portrait aspect ratio auto-enables the status-bar mask.
	mobBefore := filepath.Join(dir, "mob-before.png")
	mobAfter := filepath.Join(dir, "mob-after.png")
	writeDiffTestPNG(t, mobBefore, 100, 200, func(x, y int) color.RGBA { return color.RGBA{A: 255} })
	writeDiffTestPNG(t, mobAfter, 100, 200, func(x, y int) color.RGBA {
		if y < 12 || (y == 50 && x == 3) {
			return color.RGBA{G: 255, A: 255}
		}
		return color.RGBA{A: 255}
	})
	code, stdout, stderr = runCLI(t, []string{"diff", "--visual", mobBefore, mobAfter, "--json"}, testGetenv(t.TempDir(), nil))
	if code != 0 || stderr != "" {
		t.Fatalf("auto-masked mobile code=%d stderr=%q", code, stderr)
	}
	result = VisualDiffResult{}
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if !result.MaskedStatusBar || result.MaskHeight != 12 || result.TotalPixels != 18800 || result.ChangedPixels != 1 {
		t.Fatalf("auto-masked mobile result = %#v", result)
	}
}

func TestVisualDiffWritesMagentaOverlayPNG(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "before.png")
	after := filepath.Join(dir, "after.png")
	out := filepath.Join(dir, "nested", "diff.png")
	writeDiffTestPNG(t, before, 8, 8, func(x, y int) color.RGBA { return color.RGBA{A: 255} })
	writeDiffTestPNG(t, after, 8, 8, func(x, y int) color.RGBA {
		if x == 0 && y == 0 {
			return color.RGBA{R: 255, A: 255}
		}
		if x == 1 && y == 0 {
			return color.RGBA{R: 200, G: 100, B: 50, A: 255}
		}
		return color.RGBA{A: 255}
	})
	code, stdout, stderr := runCLI(t, []string{"diff", "--visual", before, after, "--out", out, "--json"}, testGetenv(t.TempDir(), nil))
	if code != 0 || stderr != "" {
		t.Fatalf("visual diff out code=%d stderr=%q", code, stderr)
	}
	var result VisualDiffResult
	if err := json.Unmarshal([]byte(stdout), &result); err != nil {
		t.Fatal(err)
	}
	if result.Out != out || result.ChangedPixels != 2 {
		t.Fatalf("result = %#v", result)
	}
	file, err := os.Open(out)
	if err != nil {
		t.Fatalf("open diff png: %v", err)
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		t.Fatalf("decode diff png: %v", err)
	}
	if img.Bounds().Dx() != 8 || img.Bounds().Dy() != 8 {
		t.Fatalf("diff png size = %v", img.Bounds())
	}
	changed := color.RGBAModel.Convert(img.At(0, 0)).(color.RGBA)
	if changed != (color.RGBA{R: 255, G: 0, B: 255, A: 255}) {
		t.Fatalf("changed pixel = %#v, want magenta", changed)
	}
	unchanged := color.RGBAModel.Convert(img.At(7, 7)).(color.RGBA)
	if unchanged != (color.RGBA{R: 0, G: 0, B: 0, A: 255}) {
		t.Fatalf("unchanged pixel = %#v", unchanged)
	}
}

func TestVisualDiffValidationErrors(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "before.png")
	after := filepath.Join(dir, "after.png")
	writeDiffTestPNG(t, before, 4, 4, func(x, y int) color.RGBA { return color.RGBA{A: 255} })
	writeDiffTestPNG(t, after, 4, 4, func(x, y int) color.RGBA { return color.RGBA{A: 255} })

	bad := filepath.Join(dir, "bad.png")
	if err := os.WriteFile(bad, []byte("not a png"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"diff", "--visual"}, "usage:"},
		{[]string{"diff", "--visual", before, after, "--threshold", "256"}, "--threshold"},
		{[]string{"diff", "--visual", before, after, "--threshold", "nope"}, "--threshold"},
		{[]string{"diff", "--visual", before, bad}, "failed to decode"},
	} {
		code, _, stderr := runCLI(t, tc.args, testGetenv(t.TempDir(), nil))
		if code == 0 || !strings.Contains(stderr, tc.want) {
			t.Fatalf("args %v code=%d stderr=%q, want %q", tc.args, code, stderr, tc.want)
		}
	}
}
