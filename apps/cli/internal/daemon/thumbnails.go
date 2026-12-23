package daemon

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	ArtifactThumbDefaultWidth = 320
	ArtifactThumbMinWidth     = 80
	ArtifactThumbMaxWidth     = 640
	ArtifactThumbQuality      = 75
	ArtifactThumbCacheControl = "public, max-age=86400"
	thumbCommandTimeoutMs     = 10000
	thumbCacheVersion         = "v1"
)

var thumbWidthRegex = regexp.MustCompile(`^\s*[+-]?\d+`)

func ClampThumbWidth(raw string) int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ArtifactThumbDefaultWidth
	}
	match := thumbWidthRegex.FindString(trimmed)
	if match == "" {
		return ArtifactThumbDefaultWidth
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(match))
	if err != nil {
		return ArtifactThumbDefaultWidth
	}
	if parsed < ArtifactThumbMinWidth {
		return ArtifactThumbMinWidth
	}
	if parsed > ArtifactThumbMaxWidth {
		return ArtifactThumbMaxWidth
	}
	return parsed
}

func IsSupportedThumbSource(filename string) bool {
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".png", ".jpg", ".jpeg":
		return true
	}
	return false
}

type ArtifactThumbnail struct {
	Data         []byte
	ContentType  string
	CacheControl string
}

type ArtifactThumbnailOptions struct {
	SourcePath string
	Filename   string
	Width      int
	CacheDir   string
}

var pngSignature = []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

func readImageWidth(filePath string) int {
	file, err := os.Open(filePath)
	if err != nil {
		return 0
	}
	defer file.Close()
	buf := make([]byte, 64*1024)
	n, _ := file.Read(buf)
	data := buf[:n]
	if len(data) >= 24 && string(data[:8]) == string(pngSignature) {
		return int(binary.BigEndian.Uint32(data[16:20]))
	}
	if len(data) >= 4 && data[0] == 0xff && data[1] == 0xd8 {
		offset := 2
		for offset+4 <= len(data) {
			if data[offset] != 0xff {
				offset++
				continue
			}
			marker := data[offset+1]
			for marker == 0xff && offset+2 < len(data) {
				offset++
				marker = data[offset+1]
			}
			if marker == 0xd8 || marker == 0xd9 || (marker >= 0xd0 && marker <= 0xd7) {
				offset += 2
				continue
			}
			if offset+4 > len(data) {
				return 0
			}
			length := int(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
			isStartOfFrame := marker >= 0xc0 && marker <= 0xcf && marker != 0xc4 && marker != 0xc8 && marker != 0xcc
			if isStartOfFrame && offset+9 <= len(data) {
				return int(binary.BigEndian.Uint16(data[offset+7 : offset+9]))
			}
			if length < 2 {
				return 0
			}
			offset += 2 + length
		}
	}
	return 0
}

type resizeCommand struct {
	command string
	args    []string
}

func buildResizeCommand(platform, sourcePath, outputPath string, width int) *resizeCommand {
	if platform == "darwin" {
		sips := ResolveSipsCommand()
		if sips == "" {
			return nil
		}
		return &resizeCommand{
			command: sips,
			args: []string{
				"-s", "format", "jpeg",
				"-s", "formatOptions", strconv.Itoa(ArtifactThumbQuality),
				"--resampleWidth", strconv.Itoa(width),
				sourcePath,
				"--out", outputPath,
			},
		}
	}
	ffmpeg := ResolveFfmpegCommand()
	if ffmpeg == "" {
		return nil
	}
	return &resizeCommand{
		command: ffmpeg,
		args: []string{
			"-y", "-loglevel", "error",
			"-i", sourcePath,
			"-vf", "scale='min(" + strconv.Itoa(width) + ",iw)':-2",
			"-frames:v", "1",
			"-q:v", "4",
			outputPath,
		},
	}
}

func resolveThumbCacheDir() string {
	if explicit := strings.TrimSpace(os.Getenv("MOTE_THUMB_CACHE_DIR")); explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err == nil {
			return abs
		}
		return explicit
	}
	return filepath.Join(os.TempDir(), "mote-artifact-thumbs")
}

func runResizeCommand(command string, args []string) bool {
	cmd := exec.Command(command, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return false
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err == nil
	case <-time.After(thumbCommandTimeoutMs * time.Millisecond):
		_ = cmd.Process.Kill()
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Kill)
		}
		return false
	}
}

func GetArtifactThumbnail(options ArtifactThumbnailOptions) *ArtifactThumbnail {
	if !IsSupportedThumbSource(options.Filename) {
		return nil
	}
	info, err := os.Stat(options.SourcePath)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	cacheDir := options.CacheDir
	if cacheDir == "" {
		cacheDir = resolveThumbCacheDir()
	}
	width := ClampThumbWidth(strconv.Itoa(options.Width))
	absSource, err := filepath.Abs(options.SourcePath)
	if err != nil {
		absSource = options.SourcePath
	}
	keyInput := thumbCacheVersion + ":" + absSource + ":" +
		strconv.FormatInt(info.Size(), 10) + ":" +
		strconv.FormatInt(info.ModTime().UnixMilli(), 10) + ":" +
		strconv.Itoa(width)
	sum := sha256.Sum256([]byte(keyInput))
	key := hex.EncodeToString(sum[:])[:32]
	cachePath := filepath.Join(cacheDir, key+".jpg")
	if cached, err := os.ReadFile(cachePath); err == nil && len(cached) > 0 {
		return &ArtifactThumbnail{Data: cached, ContentType: "image/jpeg", CacheControl: ArtifactThumbCacheControl}
	}
	sourceWidth := readImageWidth(options.SourcePath)
	targetWidth := width
	if sourceWidth > 0 && sourceWidth < targetWidth {
		targetWidth = sourceWidth
	}
	if targetWidth < 1 {
		targetWidth = 1
	}
	tempPath := filepath.Join(cacheDir, key+"."+strconv.Itoa(os.Getpid())+"."+randomHex(4)+".tmp.jpg")
	resize := buildResizeCommand(platformForThumb(), options.SourcePath, tempPath, targetWidth)
	if resize == nil {
		return nil
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil
	}
	if !runResizeCommand(resize.command, resize.args) {
		_ = os.Remove(tempPath)
		return nil
	}
	tempInfo, err := os.Stat(tempPath)
	if err != nil || !tempInfo.Mode().IsRegular() || tempInfo.Size() == 0 {
		_ = os.Remove(tempPath)
		return nil
	}
	if err := os.Rename(tempPath, cachePath); err != nil {
		_ = os.Remove(tempPath)
		return nil
	}
	data, err := os.ReadFile(cachePath)
	if err != nil || len(data) == 0 {
		return nil
	}
	return &ArtifactThumbnail{Data: data, ContentType: "image/jpeg", CacheControl: ArtifactThumbCacheControl}
}

func platformForThumb() string {
	return runtime.GOOS
}
