package daemon

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type markerCollector struct {
	mu      sync.Mutex
	markers []NetworkErrorMarker
}

func (c *markerCollector) add(m NetworkErrorMarker) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.markers = append(c.markers, m)
}

func (c *markerCollector) snapshot() []NetworkErrorMarker {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]NetworkErrorMarker, len(c.markers))
	copy(out, c.markers)
	return out
}

func (c *markerCollector) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.markers)
}

func newProxyClient(t *testing.T, proxyAddr string) *http.Client {
	t.Helper()
	proxyURL, err := url.Parse("http://" + proxyAddr)
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func newDirectClient(t *testing.T) *http.Client {
	t.Helper()
	transport := &http.Transport{Proxy: nil}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func assertProxyAddr(t *testing.T, addr string) {
	t.Helper()
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("proxy addr = %q, want 127.0.0.1:<ephemeral>", addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split proxy addr %q: %v", addr, err)
	}
	if host != "127.0.0.1" || port == "" || port == "0" {
		t.Fatalf("proxy addr = %q, want ephemeral 127.0.0.1 port", addr)
	}
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(data)
}

func TestNetworkMarkerProxyForwardingAndMarkers(t *testing.T) {
	var seenMu sync.Mutex
	var seen struct {
		method, path, query, auth, cookie, body string
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("X-Upstream", "yes")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok-body"))
		case "/echo":
			body, _ := io.ReadAll(r.Body)
			seenMu.Lock()
			seen.method = r.Method
			seen.path = r.URL.Path
			seen.query = r.URL.RawQuery
			seen.auth = r.Header.Get("Authorization")
			seen.cookie = r.Header.Get("Cookie")
			seen.body = string(body)
			seenMu.Unlock()
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("echo:" + string(body)))
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("nope"))
		case "/fail":
			time.Sleep(20 * time.Millisecond)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("boom"))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer upstream.Close()
	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse upstream URL: %v", err)
	}

	collector := &markerCollector{}
	proxy := NewNetworkMarkerProxy(collector.add)
	if err := proxy.Start(); err != nil {
		t.Fatalf("Start error: %v", err)
	}
	defer proxy.Stop()
	assertProxyAddr(t, proxy.Addr())

	client := newProxyClient(t, proxy.Addr())

	// Success response: forwarded, no marker.
	resp, err := client.Get(upstream.URL + "/ok")
	if err != nil {
		t.Fatalf("GET /ok error: %v", err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Upstream") != "yes" || readBody(t, resp) != "ok-body" {
		t.Fatalf("GET /ok status=%d header=%q", resp.StatusCode, resp.Header.Get("X-Upstream"))
	}
	if collector.count() != 0 {
		t.Fatalf("success emitted markers: %#v", collector.snapshot())
	}

	// 404 with secrets in query, Authorization and Cookie.
	req, err := http.NewRequest(http.MethodGet, upstream.URL+"/missing?token=supersecret", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer topsecret")
	req.Header.Set("Cookie", "session=supersecret")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET /missing error: %v", err)
	}
	if resp.StatusCode != http.StatusNotFound || readBody(t, resp) != "nope" {
		t.Fatalf("GET /missing status = %d", resp.StatusCode)
	}
	markers := collector.snapshot()
	if len(markers) != 1 {
		t.Fatalf("markers after 404 = %#v, want 1", markers)
	}
	marker := markers[0]
	if marker.Method != http.MethodGet || marker.Host != upstreamURL.Host ||
		marker.Path != "/missing" || marker.Status != http.StatusNotFound {
		t.Fatalf("404 marker = %#v", marker)
	}
	if marker.Ts <= 0 || marker.DurationMs < 0 {
		t.Fatalf("404 marker timing = %#v", marker)
	}
	rendered := fmt.Sprintf("%+v", marker)
	for _, secret := range []string{"token", "supersecret", "Authorization", "Bearer", "topsecret", "Cookie", "session"} {
		if strings.Contains(rendered, secret) {
			t.Fatalf("marker leaked %q: %s", secret, rendered)
		}
	}

	// 500 response emits a marker with the measured duration.
	resp, err = client.Get(upstream.URL + "/fail?api_key=supersecret")
	if err != nil {
		t.Fatalf("GET /fail error: %v", err)
	}
	if resp.StatusCode != http.StatusInternalServerError || readBody(t, resp) != "boom" {
		t.Fatalf("GET /fail status = %d", resp.StatusCode)
	}
	markers = collector.snapshot()
	if len(markers) != 2 {
		t.Fatalf("markers after 500 = %#v, want 2", markers)
	}
	marker = markers[1]
	if marker.Method != http.MethodGet || marker.Host != upstreamURL.Host ||
		marker.Path != "/fail" || marker.Status != http.StatusInternalServerError {
		t.Fatalf("500 marker = %#v", marker)
	}
	if marker.DurationMs < 10 {
		t.Fatalf("500 duration = %dms, want >= 10ms", marker.DurationMs)
	}
	if strings.Contains(fmt.Sprintf("%+v", marker), "api_key") || strings.Contains(fmt.Sprintf("%+v", marker), "supersecret") {
		t.Fatalf("500 marker leaked query: %#v", marker)
	}

	// POST body and auth/cookie headers are forwarded intact, but never logged.
	req, err = http.NewRequest(http.MethodPost, upstream.URL+"/echo?x=abc", strings.NewReader("payload-123"))
	if err != nil {
		t.Fatalf("new echo request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer echo-token")
	req.Header.Set("Cookie", "sid=abc")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("POST /echo error: %v", err)
	}
	if resp.StatusCode != http.StatusOK || readBody(t, resp) != "echo:payload-123" {
		t.Fatalf("POST /echo status = %d", resp.StatusCode)
	}
	if collector.count() != 2 {
		t.Fatalf("POST /echo emitted a marker: %#v", collector.snapshot())
	}
	seenMu.Lock()
	captured := seen
	seenMu.Unlock()
	if captured.method != http.MethodPost || captured.path != "/echo" || captured.query != "x=abc" ||
		captured.auth != "Bearer echo-token" || captured.cookie != "sid=abc" || captured.body != "payload-123" {
		t.Fatalf("upstream saw %#v", captured)
	}
	for _, marker := range collector.snapshot() {
		rendered := fmt.Sprintf("%+v", marker)
		for _, secret := range []string{"payload-123", "echo-token", "sid=abc", "x=abc"} {
			if strings.Contains(rendered, secret) {
				t.Fatalf("marker leaked %q: %s", secret, rendered)
			}
		}
	}
}

func TestNetworkMarkerProxyTransportFailureReports502(t *testing.T) {
	deadListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen dead target: %v", err)
	}
	deadAddr := deadListener.Addr().String()
	_ = deadListener.Close()

	collector := &markerCollector{}
	proxy := NewNetworkMarkerProxy(collector.add)
	if err := proxy.Start(); err != nil {
		t.Fatalf("Start error: %v", err)
	}
	defer proxy.Stop()
	assertProxyAddr(t, proxy.Addr())

	client := newProxyClient(t, proxy.Addr())
	resp, err := client.Get("http://" + deadAddr + "/dead?secret=supersecret")
	if err != nil {
		t.Fatalf("GET dead upstream error: %v", err)
	}
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", resp.StatusCode)
	}
	markers := collector.snapshot()
	if len(markers) != 1 {
		t.Fatalf("markers = %#v, want 1", markers)
	}
	marker := markers[0]
	if marker.Method != http.MethodGet || marker.Host != deadAddr || marker.Path != "/dead" ||
		marker.Status != http.StatusBadGateway {
		t.Fatalf("marker = %#v", marker)
	}
	if strings.Contains(fmt.Sprintf("%+v", marker), "secret") || strings.Contains(fmt.Sprintf("%+v", marker), "?") {
		t.Fatalf("marker leaked query: %#v", marker)
	}
}

func TestNetworkMarkerProxyForTarget(t *testing.T) {
	if _, err := NewNetworkMarkerProxyForTarget("", nil); err == nil {
		t.Fatal("empty target should error")
	}
	if _, err := NewNetworkMarkerProxyForTarget("ftp://example.com", nil); err == nil {
		t.Fatal("non-http target should error")
	}
	if _, err := NewNetworkMarkerProxyForTarget("http://", nil); err == nil {
		t.Fatal("target without host should error")
	}

	var seenMu sync.Mutex
	var seenPath, seenQuery, seenHost string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenMu.Lock()
		seenPath = r.URL.Path
		seenQuery = r.URL.RawQuery
		seenHost = r.Host
		seenMu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/down") {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("down"))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatalf("parse upstream URL: %v", err)
	}

	collector := &markerCollector{}
	proxy, err := NewNetworkMarkerProxyForTarget(upstream.URL+"/base/", collector.add)
	if err != nil {
		t.Fatalf("NewNetworkMarkerProxyForTarget error: %v", err)
	}
	if err := proxy.Start(); err != nil {
		t.Fatalf("Start error: %v", err)
	}
	defer proxy.Stop()
	assertProxyAddr(t, proxy.Addr())

	client := newDirectClient(t)
	resp, err := client.Get("http://" + proxy.Addr() + "/down?token=supersecret")
	if err != nil {
		t.Fatalf("GET target error: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || readBody(t, resp) != "down" {
		t.Fatalf("target response status = %d", resp.StatusCode)
	}
	seenMu.Lock()
	capturedPath, capturedQuery, capturedHost := seenPath, seenQuery, seenHost
	seenMu.Unlock()
	if capturedPath != "/base/down" || capturedQuery != "token=supersecret" || capturedHost != upstreamURL.Host {
		t.Fatalf("upstream saw path=%q query=%q host=%q", capturedPath, capturedQuery, capturedHost)
	}
	markers := collector.snapshot()
	if len(markers) != 1 {
		t.Fatalf("markers = %#v, want 1", markers)
	}
	marker := markers[0]
	if marker.Method != http.MethodGet || marker.Host != upstreamURL.Host ||
		marker.Path != "/base/down" || marker.Status != http.StatusServiceUnavailable {
		t.Fatalf("marker = %#v", marker)
	}
	if strings.Contains(fmt.Sprintf("%+v", marker), "token") || strings.Contains(fmt.Sprintf("%+v", marker), "supersecret") {
		t.Fatalf("marker leaked query: %#v", marker)
	}
}

func TestNetworkMarkerProxyLifecycleAndNilCallback(t *testing.T) {
	calls := 0
	proxy := NewNetworkMarkerProxy(func(NetworkErrorMarker) { calls++ })
	if proxy.Addr() != "" {
		t.Fatalf("Addr before Start = %q, want empty", proxy.Addr())
	}
	if err := proxy.Stop(); err != nil {
		t.Fatalf("Stop before Start error: %v", err)
	}
	if err := proxy.Start(); err != nil {
		t.Fatalf("Start error: %v", err)
	}
	firstAddr := proxy.Addr()
	assertProxyAddr(t, firstAddr)
	if err := proxy.Start(); err == nil {
		t.Fatal("second Start should error")
	}
	if err := proxy.Stop(); err != nil {
		t.Fatalf("Stop error: %v", err)
	}
	if proxy.Addr() != "" {
		t.Fatalf("Addr after Stop = %q, want empty", proxy.Addr())
	}
	if err := proxy.Stop(); err != nil {
		t.Fatalf("second Stop error: %v", err)
	}
	if err := proxy.Start(); err != nil {
		t.Fatalf("restart Start error: %v", err)
	}
	assertProxyAddr(t, proxy.Addr())
	if err := proxy.Stop(); err != nil {
		t.Fatalf("restart Stop error: %v", err)
	}
	if calls != 0 {
		t.Fatalf("callback calls = %d, want 0", calls)
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer upstream.Close()
	nilProxy := NewNetworkMarkerProxy(nil)
	if err := nilProxy.Start(); err != nil {
		t.Fatalf("nil callback Start error: %v", err)
	}
	defer nilProxy.Stop()
	client := newProxyClient(t, nilProxy.Addr())
	resp, err := client.Get(upstream.URL + "/teapot?secret=x")
	if err != nil {
		t.Fatalf("GET teapot error: %v", err)
	}
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusTeapot {
		t.Fatalf("status = %d, want 418", resp.StatusCode)
	}
}

func TestNetworkMarkerProxyConcurrentRequests(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fail" {
			time.Sleep(5 * time.Millisecond)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("fail"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer upstream.Close()

	collector := &markerCollector{}
	proxy := NewNetworkMarkerProxy(collector.add)
	if err := proxy.Start(); err != nil {
		t.Fatalf("Start error: %v", err)
	}
	defer proxy.Stop()
	client := newProxyClient(t, proxy.Addr())

	const total = 20
	var wg sync.WaitGroup
	errCh := make(chan error, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := "/ok"
			wantStatus := http.StatusOK
			if i%2 == 1 {
				path = "/fail"
				wantStatus = http.StatusInternalServerError
			}
			resp, err := client.Get(upstream.URL + path + "?token=supersecret")
			if err != nil {
				errCh <- err
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != wantStatus {
				errCh <- fmt.Errorf("GET %s status = %d, want %d", path, resp.StatusCode, wantStatus)
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent request error: %v", err)
	}
	markers := collector.snapshot()
	if len(markers) != total/2 {
		t.Fatalf("markers = %d, want %d", len(markers), total/2)
	}
	for _, marker := range markers {
		if marker.Status != http.StatusInternalServerError || marker.Path != "/fail" {
			t.Fatalf("unexpected marker = %#v", marker)
		}
		if strings.Contains(fmt.Sprintf("%+v", marker), "supersecret") {
			t.Fatalf("marker leaked query: %#v", marker)
		}
	}
}
