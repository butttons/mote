package cli

import (
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const mobileAspectMaskRatio = 1.5

// VisualDiffOptions controls a pixel diff between two PNG files.
type VisualDiffOptions struct {
	BeforePath    string
	AfterPath     string
	OutPath       string
	Threshold     int
	MaskStatusBar bool
}

// VisualDiffResult is the machine-readable output of `mote diff --visual`.
type VisualDiffResult struct {
	OK              bool    `json:"ok"`
	Before          string  `json:"before"`
	After           string  `json:"after"`
	Out             string  `json:"out,omitempty"`
	Width           int     `json:"width"`
	Height          int     `json:"height"`
	TotalPixels     int     `json:"totalPixels"`
	ChangedPixels   int     `json:"changedPixels"`
	ChangedPercent  float64 `json:"changedPercent"`
	Threshold       int     `json:"threshold"`
	MaskedStatusBar bool    `json:"maskedStatusBar"`
	MaskHeight      int     `json:"maskHeight"`
}

func loadPNGAsRGBA(path string) (*image.RGBA, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	decoded, err := png.Decode(file)
	if err != nil {
		return nil, err
	}
	bounds := decoded.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(rgba, rgba.Bounds(), decoded, bounds.Min, draw.Src)
	return rgba, nil
}

func isMobileAspectRatio(width, height int) bool {
	if width <= 0 || height <= 0 {
		return false
	}
	return float64(height)/float64(width) >= mobileAspectMaskRatio
}

// ComparePNGImages compares two decoded PNG images and returns the diff stats
// plus a magenta-overlay image. Masked status-bar pixels are excluded from the
// comparison totals and left as the "after" image's pixels in the overlay.
func ComparePNGImages(before, after *image.RGBA, options VisualDiffOptions) (*VisualDiffResult, *image.RGBA) {
	width, height := 0, 0
	if before != nil {
		width = before.Bounds().Dx()
		height = before.Bounds().Dy()
	}
	if after != nil {
		if after.Bounds().Dx() > width {
			width = after.Bounds().Dx()
		}
		if after.Bounds().Dy() > height {
			height = after.Bounds().Dy()
		}
	}
	threshold := options.Threshold
	if threshold < 0 {
		threshold = 0
	}
	if threshold > 255 {
		threshold = 255
	}

	maskActive := options.MaskStatusBar || isMobileAspectRatio(width, height)
	maskHeight := 0
	if maskActive && height > 0 {
		maskHeight = int(math.Round(float64(height) * 0.06))
		if maskHeight < 1 {
			maskHeight = 1
		}
		if maskHeight > height {
			maskHeight = height
		}
	}

	overlay := image.NewRGBA(image.Rect(0, 0, width, height))
	magenta := color.RGBA{R: 255, G: 0, B: 255, A: 255}
	changedPixels := 0
	totalPixels := width*height - maskHeight*width
	if totalPixels < 0 {
		totalPixels = 0
	}

	pixelAt := func(img *image.RGBA, x, y int) color.RGBA {
		if img == nil {
			return color.RGBA{}
		}
		bounds := img.Bounds()
		if x < 0 || y < 0 || x >= bounds.Dx() || y >= bounds.Dy() {
			return color.RGBA{}
		}
		return img.RGBAAt(bounds.Min.X+x, bounds.Min.Y+y)
	}
	maxDelta := func(a, b uint8) int {
		da := int(a) - int(b)
		if da < 0 {
			da = -da
		}
		return da
	}

	for y := 0; y < height; y++ {
		masked := y < maskHeight
		for x := 0; x < width; x++ {
			beforePixel := pixelAt(before, x, y)
			afterPixel := pixelAt(after, x, y)
			if masked {
				overlay.SetRGBA(x, y, afterPixel)
				continue
			}
			delta := maxDelta(beforePixel.R, afterPixel.R)
			for _, d := range []int{
				maxDelta(beforePixel.G, afterPixel.G),
				maxDelta(beforePixel.B, afterPixel.B),
				maxDelta(beforePixel.A, afterPixel.A),
			} {
				if d > delta {
					delta = d
				}
			}
			if delta > threshold {
				changedPixels++
				overlay.SetRGBA(x, y, magenta)
			} else {
				overlay.SetRGBA(x, y, afterPixel)
			}
		}
	}

	changedPercent := 0.0
	if totalPixels > 0 {
		changedPercent = float64(changedPixels) * 100.0 / float64(totalPixels)
	}
	return &VisualDiffResult{
		OK:              true,
		Before:          options.BeforePath,
		After:           options.AfterPath,
		Width:           width,
		Height:          height,
		TotalPixels:     totalPixels,
		ChangedPixels:   changedPixels,
		ChangedPercent:  changedPercent,
		Threshold:       threshold,
		MaskedStatusBar: maskActive,
		MaskHeight:      maskHeight,
	}, overlay
}

// ComparePNGFiles decodes two PNG files, compares them, and optionally writes
// the magenta diff overlay PNG to options.OutPath.
func ComparePNGFiles(options VisualDiffOptions) (*VisualDiffResult, error) {
	before, err := loadPNGAsRGBA(options.BeforePath)
	if err != nil {
		return nil, fmt.Errorf("failed to decode before image %q: %w", options.BeforePath, err)
	}
	after, err := loadPNGAsRGBA(options.AfterPath)
	if err != nil {
		return nil, fmt.Errorf("failed to decode after image %q: %w", options.AfterPath, err)
	}
	result, overlay := ComparePNGImages(before, after, options)
	if options.OutPath != "" {
		absPath, err := filepath.Abs(options.OutPath)
		if err != nil {
			absPath = options.OutPath
		}
		if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create diff output directory: %w", err)
		}
		file, err := os.Create(absPath)
		if err != nil {
			return nil, fmt.Errorf("failed to create diff image %q: %w", options.OutPath, err)
		}
		if err := png.Encode(file, overlay); err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("failed to write diff image %q: %w", options.OutPath, err)
		}
		if err := file.Close(); err != nil {
			return nil, fmt.Errorf("failed to close diff image %q: %w", options.OutPath, err)
		}
		result.Out = absPath
	}
	return result, nil
}

func runVisualDiff(args ParsedArgs, stdout, stderr io.Writer) int {
	positionals := args.Positionals
	if len(positionals) < 2 || strings.TrimSpace(positionals[0]) == "" || strings.TrimSpace(positionals[1]) == "" {
		return fail(stderr, "usage: mote diff --visual <before.png> <after.png> [--out <diff.png>] [--mask-status-bar] [--threshold <0-255>] [--json]")
	}
	threshold := 0
	if raw, exists := args.Flags["threshold"]; exists {
		value, ok := raw.(string)
		if !ok {
			return fail(stderr, "--threshold must be an integer between 0 and 255.")
		}
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || parsed < 0 || parsed > 255 {
			return fail(stderr, "--threshold must be an integer between 0 and 255.")
		}
		threshold = parsed
	}
	outPath := ""
	if raw, exists := args.Flags["out"]; exists {
		value, ok := raw.(string)
		if !ok || strings.TrimSpace(value) == "" {
			return fail(stderr, "--out requires a file path.")
		}
		outPath = strings.TrimSpace(value)
	}
	outputFormat, formatErr := resolveOutputFormat(args, defaultOutputFormat(stdout, false))
	if formatErr != nil {
		return fail(stderr, "%v", formatErr)
	}
	result, err := ComparePNGFiles(VisualDiffOptions{
		BeforePath:    positionals[0],
		AfterPath:     positionals[1],
		OutPath:       outPath,
		Threshold:     threshold,
		MaskStatusBar: args.boolFlag("mask-status-bar") || args.truthyFlag("mask-status-bar"),
	})
	if err != nil {
		return fail(stderr, "%v", err)
	}
	switch outputFormat {
	case formatJSON:
		client.PrintMarshaledJSON(stdout, result)
	case formatToon:
		fmt.Fprintf(stdout, "changedPixels: %d\ntotalPixels: %d\nchangedPercent: %s\n", result.ChangedPixels, result.TotalPixels, strconv.FormatFloat(result.ChangedPercent, 'f', 2, 64))
		if result.MaskedStatusBar {
			fmt.Fprintf(stdout, "maskedStatusBar: true\nmaskHeight: %d\n", result.MaskHeight)
		}
		if result.Out != "" {
			fmt.Fprintf(stdout, "out: %s\n", result.Out)
		}
	default:
		fmt.Fprintf(stdout, "Changed: %d / %d pixels (%.2f%%)\n", result.ChangedPixels, result.TotalPixels, result.ChangedPercent)
		if result.MaskedStatusBar {
			fmt.Fprintf(stdout, "Status bar masked: top %d px\n", result.MaskHeight)
		}
		if result.Out != "" {
			fmt.Fprintf(stdout, "Diff image: %s\n", result.Out)
		}
	}
	return client.ExitOK
}
