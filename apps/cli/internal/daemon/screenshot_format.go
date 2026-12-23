package daemon

import (
	"bytes"
	"image"
	"image/jpeg"
	_ "image/png" // registers the PNG decoder for image.Decode
	"strings"
)

const defaultScreenshotJPEGQuality = 85

// NormalizeScreenshotFormat returns "png" or "jpeg" (accepting "jpg").
func NormalizeScreenshotFormat(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "png":
		return "png", true
	case "jpeg", "jpg":
		return "jpeg", true
	}
	return "", false
}

// reencodeScreenshotJPEG converts a captured PNG to JPEG. Native helpers all
// emit PNG, so converting here gives every platform smaller screenshots.
func reencodeScreenshotJPEG(pngData []byte, quality int) ([]byte, error) {
	if quality <= 0 || quality > 100 {
		quality = defaultScreenshotJPEGQuality
	}
	img, _, err := image.Decode(bytes.NewReader(pngData))
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
