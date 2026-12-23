package daemon

import (
	"bytes"
	"image"
	"image/png"
	"net/url"
	"testing"
)

func TestApplySnapshotQueryFiltersAndFlagsTruncation(t *testing.T) {
	els := []AxElement{
		{Ref: "@e1", Role: "AXButton", Label: "Continue", Frame: AxElementFrame{X: 10, Y: 10, W: 50, H: 20}},
		{Ref: "@e2", Role: "AXStaticText", Label: "Welcome", Frame: AxElementFrame{X: 10, Y: 40, W: 50, H: 20}},
		{Ref: "@e3", Role: "AXButton", Label: "Off", Frame: AxElementFrame{X: 900, Y: 10, W: 50, H: 20}},
	}
	res := map[string]any{"elements": els}
	ApplySnapshotQuery(res, "ios", ParseSnapshotQuery(url.Values{"role": {"button"}, "inViewport": {"true"}}), 400, 800)
	got := res["elements"].([]AxElement)
	if len(got) != 1 || got[0].Ref != "@e1" {
		t.Fatalf("filtered = %+v", got)
	}
	if res["totalElements"] != 3 || res["matched"] != 1 || res["truncated"] != false {
		t.Fatalf("metadata = %+v", res)
	}
	big := make([]AxElement, iosAxNodeCap)
	res2 := map[string]any{"elements": big}
	ApplySnapshotQuery(res2, "ios", SnapshotQuery{}, 400, 800)
	if res2["truncated"] != true {
		t.Fatal("expected truncated at the node cap")
	}
}

func TestReencodeScreenshotJPEG(t *testing.T) {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	out, err := reencodeScreenshotJPEG(buf.Bytes(), 70)
	if err != nil || len(out) < 4 || out[0] != 0xFF || out[1] != 0xD8 {
		t.Fatalf("expected a JPEG, got err=%v len=%d", err, len(out))
	}
	if f, ok := NormalizeScreenshotFormat("JPG"); !ok || f != "jpeg" {
		t.Fatal("jpg must normalize to jpeg")
	}
	if _, ok := NormalizeScreenshotFormat("gif"); ok {
		t.Fatal("gif must be rejected")
	}
}
