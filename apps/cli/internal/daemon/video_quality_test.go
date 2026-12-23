package daemon

import (
	"testing"
)

type qualityTestWSSender struct {
	open bool
}

func (s *qualityTestWSSender) SendText(string) bool     { return s.open }
func (s *qualityTestWSSender) SendBinary([]byte) bool   { return s.open }
func (s *qualityTestWSSender) BufferedAmount() int64    { return 0 }
func (s *qualityTestWSSender) IsOpen() bool             { return s.open }
func (s *qualityTestWSSender) Close(int, string)        { s.open = false }
func (s *qualityTestWSSender) OnClose(func())           {}

func TestParseVideoQualityAndKeyframeRequests(t *testing.T) {
	if !ParseVideoKeyframeRequest([]byte(`{"type":"keyframe"}`)) {
		t.Fatalf("expected keyframe request to parse")
	}
	if ParseVideoKeyframeRequest([]byte(`{"type":"ping","t":1}`)) {
		t.Fatalf("expected ping not to match keyframe request")
	}

	cases := []struct {
		raw  string
		want VideoQuality
		ok   bool
	}{
		{`{"type":"quality","quality":"original"}`, VideoQualityOriginal, true},
		{`{"type":"quality","quality":"1080p"}`, VideoQuality1080p, true},
		{`{"type":"quality","quality":"720P"}`, VideoQuality720p, true},
		{`{"type":"quality","quality":"540p"}`, VideoQuality540p, true},
		{`{"type":"quality","quality":"4k"}`, "", false},
		{`{"type":"other","quality":"720p"}`, "", false},
		{`not-json`, "", false},
	}
	for _, tc := range cases {
		got, ok := ParseVideoQualityRequest([]byte(tc.raw))
		if ok != tc.ok || got != tc.want {
			t.Fatalf("ParseVideoQualityRequest(%s) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestVideoStreamHubSetQualityDispatchesToController(t *testing.T) {
	var seen []VideoQuality
	hub := NewVideoStreamHub(func(target VideoSessionTarget, callbacks VideoSourceCallbacks) VideoSourceHandle {
		return &functionVideoSource{
			setQuality: func(q VideoQuality) {
				seen = append(seen, q)
			},
		}
	}, nil)

	sender := &qualityTestWSSender{open: true}
	hub.AddClient(VideoSessionTarget{SessionID: "s1", Platform: "ios", UDID: "u1"}, sender)
	hub.SetQuality("s1", VideoQuality720p)
	hub.SetQuality("s1", VideoQualityOriginal)
	hub.SetQuality("missing", VideoQuality540p)

	if len(seen) != 2 || seen[0] != VideoQuality720p || seen[1] != VideoQualityOriginal {
		t.Fatalf("unexpected quality sequence: %v", seen)
	}
	hub.CloseAll()
}

func TestVideoStreamHubSetQualityLocksResolutionWhenRecording(t *testing.T) {
	type call struct {
		q   VideoQuality
		rec bool
	}
	var calls []call
	hub := NewVideoStreamHub(func(target VideoSessionTarget, callbacks VideoSourceCallbacks) VideoSourceHandle {
		return &functionVideoSource{
			setQualityForRecording: func(q VideoQuality, rec bool) {
				calls = append(calls, call{q: q, rec: rec})
			},
		}
	}, nil)
	sender := &qualityTestWSSender{open: true}
	hub.AddClient(VideoSessionTarget{SessionID: "s1", Platform: "ios", UDID: "u1"}, sender)
	hub.SetQuality("s1", VideoQuality720p)
	unrec := hub.AddRecorder(VideoSessionTarget{SessionID: "s1", Platform: "ios", UDID: "u1"}, func([]byte) {})
	hub.SetQuality("s1", VideoQuality540p)
	unrec()
	hub.SetQuality("s1", VideoQuality1080p)

	want := []call{{VideoQuality720p, false}, {VideoQuality540p, true}, {VideoQuality1080p, false}}
	if len(calls) != len(want) {
		t.Fatalf("got %v want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call[%d] = %v want %v", i, calls[i], want[i])
		}
	}
	hub.CloseAll()
}

func TestComputeAndroidScreenrecordSize(t *testing.T) {
	cases := []struct {
		w, h, maxDim int
		wantW, wantH int
		wantArg      string
	}{
		{1080, 2400, 0, 1080, 2400, ""},
		{1080, 2400, 1440, 640, 1440, "640x1440"},
		{1080, 2400, 1024, 448, 1024, "448x1024"},
		{1080, 2400, 720, 320, 720, "320x720"},
		{2400, 1080, 1440, 1440, 640, "1440x640"},
		{720, 1280, 1440, 720, 1280, ""},
	}
	for _, tc := range cases {
		w, h, arg := computeAndroidScreenrecordSize(tc.w, tc.h, tc.maxDim)
		if w != tc.wantW || h != tc.wantH || arg != tc.wantArg {
			t.Fatalf("size(%d,%d,%d) = (%d,%d,%q), want (%d,%d,%q)", tc.w, tc.h, tc.maxDim, w, h, arg, tc.wantW, tc.wantH, tc.wantArg)
		}
	}
}
