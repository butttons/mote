package daemon

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

func makeSolidImage(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func makeRichUIImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			switch {
			case y < h/5:
				// Top header bar
				img.SetRGBA(x, y, color.RGBA{R: 28, G: 100, B: 242, A: 255})
			case (x/16+y/16)%2 == 0:
				// Card surface
				img.SetRGBA(x, y, color.RGBA{R: 245, G: 247, B: 250, A: 255})
			case (x/24)%3 == 0:
				// Accent pill / button
				img.SetRGBA(x, y, color.RGBA{R: 235, G: 87, B: 87, A: 255})
			default:
				// Body content / text-like dark blocks
				img.SetRGBA(x, y, color.RGBA{R: 35, G: 42, B: 52, A: 255})
			}
		}
	}
	return img
}

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("failed to encode test PNG: %v", err)
	}
	return buf.Bytes()
}

func TestSelectThumbnailCandidateTimestamps_WithMarkers(t *testing.T) {
	markers := []RecordingMarker{
		{T: 0.1, Kind: "tap", Label: "too early"},
		{T: 0.2, Kind: "open", Label: "ignored kind"},
		{T: 1.0, Kind: "tap", Label: "first tap"},
		{T: 1.05, Kind: "fill", Label: "too close to first tap"},
		{T: 3.5, Kind: "scroll", Label: "scroll feed"},
		{T: 6.0, Kind: "swipe", Label: "swipe card"},
		{T: 8.0, Kind: "snapshot", Label: "snapshot screen"},
		{T: 9.5, Kind: "screenshot", Label: "screenshot screen"},
		{T: 10.5, Kind: "tap", Label: "beyond max"},
	}

	got := selectThumbnailCandidateTimestamps(10.0, markers)
	if len(got) != 5 {
		t.Fatalf("expected 5 candidates, got %d: %v", len(got), got)
	}
	maxT := 9.8
	for i, ts := range got {
		if ts < 0 || ts > maxT {
			t.Fatalf("candidate %d (%v) out of range [0, %v]", i, ts, maxT)
		}
		for j := i + 1; j < len(got); j++ {
			if math.Abs(ts-got[j]) < thumbnailMinGapSec {
				t.Fatalf("candidates %v and %v are not deduplicated", ts, got[j])
			}
		}
	}
	if got[0] != 1.2 {
		t.Fatalf("expected first candidate near first post-boot tap (1.2), got %v", got[0])
	}
}

func TestSelectThumbnailCandidateTimestamps_WithoutMarkers(t *testing.T) {
	got := selectThumbnailCandidateTimestamps(20.0, nil)
	want := []float64{5.0, 10.0, 15.0}
	if len(got) != len(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	for i := range want {
		if math.Abs(got[i]-want[i]) > 0.001 {
			t.Fatalf("index %d: want %v, got %v", i, want[i], got[i])
		}
	}
}

func TestSelectThumbnailCandidateTimestamps_ShortVideo(t *testing.T) {
	got := selectThumbnailCandidateTimestamps(1.2, []RecordingMarker{
		{T: 0.1, Kind: "tap", Label: "early tap in short video"},
	})
	if len(got) == 0 {
		t.Fatalf("expected at least 1 candidate for short video")
	}
	for _, ts := range got {
		if ts < 0 || ts > 1.0 {
			t.Fatalf("candidate %v out of range [0, 1.0] for 1.2s video", ts)
		}
	}

	zero := selectThumbnailCandidateTimestamps(0, nil)
	if len(zero) != 1 || zero[0] != 0 {
		t.Fatalf("expected [0] for 0s video, got %v", zero)
	}
}

func TestScoreThumbnailImage(t *testing.T) {
	black := scoreThumbnailImage(makeSolidImage(128, 256, color.RGBA{R: 0, G: 0, B: 0, A: 255}))
	white := scoreThumbnailImage(makeSolidImage(128, 256, color.RGBA{R: 255, G: 255, B: 255, A: 255}))
	gray := scoreThumbnailImage(makeSolidImage(128, 256, color.RGBA{R: 128, G: 128, B: 128, A: 255}))
	rich := scoreThumbnailImage(makeRichUIImage(128, 256))

	if rich <= thumbnailEarlyStopScore {
		t.Fatalf("expected rich UI image score (%v) to exceed early-stop threshold (%v)", rich, thumbnailEarlyStopScore)
	}
	if black >= rich*0.1 || white >= rich*0.1 || gray >= rich*0.1 {
		t.Fatalf("expected blank frames to score much lower than rich UI: black=%v white=%v gray=%v rich=%v", black, white, gray, rich)
	}
}

func TestSelectBestThumbnailCandidate_PicksRichFrame(t *testing.T) {
	blackPNG := encodeTestPNG(t, makeSolidImage(64, 64, color.RGBA{R: 2, G: 2, B: 2, A: 255}))
	whitePNG := encodeTestPNG(t, makeSolidImage(64, 64, color.RGBA{R: 253, G: 253, B: 253, A: 255}))
	richPNG := encodeTestPNG(t, makeRichUIImage(64, 64))

	frames := map[float64][]byte{
		1.0: blackPNG,
		2.0: whitePNG,
		3.0: richPNG,
	}
	candidates := []float64{1.0, 2.0, 3.0}
	var calls int
	got, score, err := selectBestThumbnailCandidate(candidates, func(ts float64) ([]byte, error) {
		calls++
		return frames[ts], nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 3 {
		t.Fatalf("expected all 3 candidates to be evaluated, got %d", calls)
	}
	if !bytes.Equal(got, richPNG) {
		t.Fatalf("expected rich PNG to be selected")
	}
	if score <= thumbnailEarlyStopScore {
		t.Fatalf("expected selected score (%v) > %v", score, thumbnailEarlyStopScore)
	}
}

func TestSelectBestThumbnailCandidate_EarlyStop(t *testing.T) {
	richPNG := encodeTestPNG(t, makeRichUIImage(64, 64))
	blackPNG := encodeTestPNG(t, makeSolidImage(64, 64, color.RGBA{R: 0, G: 0, B: 0, A: 255}))

	var calls int
	got, _, err := selectBestThumbnailCandidate([]float64{1.0, 2.0, 3.0}, func(ts float64) ([]byte, error) {
		calls++
		if ts == 1.0 {
			return richPNG, nil
		}
		return blackPNG, nil
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected early stop after 1 call, got %d", calls)
	}
	if !bytes.Equal(got, richPNG) {
		t.Fatalf("expected rich PNG to be returned")
	}
}
