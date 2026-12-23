package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// NetworkErrorMarker is emitted when a proxied HTTP response has status >= 400.
// It intentionally carries only request metadata: never bodies, query strings,
// Authorization headers, or cookies.
type NetworkErrorMarker struct {
	Ts         int64  `json:"ts"`
	Method     string `json:"method"`
	Host       string `json:"host"`
	Path       string `json:"path"`
	Status     int    `json:"status"`
	DurationMs int64  `json:"durationMs"`
}

// NetworkMarkerProxy is a small embedded HTTP proxy that listens on
// 127.0.0.1:0 and reports failing responses (status >= 400) through an
// onError callback. It never logs requests, responses, bodies, query strings,
// or auth/cookie headers.
type NetworkMarkerProxy struct {
	mu        sync.Mutex
	onError   func(NetworkErrorMarker)
	target    *url.URL
	transport *http.Transport
	server    *http.Server
	listener  net.Listener
	addr      string
}

// NewNetworkMarkerProxy creates a forward HTTP proxy. Requests may use absolute
// URLs (standard HTTP proxy form) or origin-form URLs whose Host header names
// the upstream.
func NewNetworkMarkerProxy(onError func(NetworkErrorMarker)) *NetworkMarkerProxy {
	return &NetworkMarkerProxy{
		onError:   onError,
		transport: newProxyTransport(),
	}
}

// NewNetworkMarkerProxyForTarget creates a proxy that forwards origin-form
// requests to target (an http:// or https:// base URL).
func NewNetworkMarkerProxyForTarget(target string, onError func(NetworkErrorMarker)) (*NetworkMarkerProxy, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return nil, errors.New("network marker proxy target is required")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid network marker proxy target: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, fmt.Errorf("invalid network marker proxy target scheme %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return nil, errors.New("network marker proxy target host is required")
	}
	return &NetworkMarkerProxy{
		onError:   onError,
		target:    parsed,
		transport: newProxyTransport(),
	}, nil
}

func newProxyTransport() *http.Transport {
	return &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          32,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		DisableCompression:    true,
	}
}

// Start binds 127.0.0.1:0 and begins serving in the background.
func (p *NetworkMarkerProxy) Start() error {
	if p == nil {
		return errors.New("nil network marker proxy")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.server != nil {
		return errors.New("network marker proxy already started")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           http.HandlerFunc(p.serveHTTP),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	p.listener = ln
	p.server = srv
	p.addr = ln.Addr().String()
	go func() {
		_ = srv.Serve(ln)
	}()
	return nil
}

// Addr returns the proxy's 127.0.0.1 listen address, or "" when not running.
func (p *NetworkMarkerProxy) Addr() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.addr
}

// Stop gracefully shuts down the proxy. It is safe to call multiple times and
// before Start.
func (p *NetworkMarkerProxy) Stop() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	srv := p.server
	transport := p.transport
	p.server = nil
	p.listener = nil
	p.addr = ""
	p.mu.Unlock()
	if transport != nil {
		defer transport.CloseIdleConnections()
	}
	if srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		_ = srv.Close()
		return err
	}
	return nil
}

func (p *NetworkMarkerProxy) emit(marker NetworkErrorMarker) {
	if p.onError != nil {
		p.onError(marker)
	}
}

func (p *NetworkMarkerProxy) serveHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	method := r.Method
	requestPath := r.URL.Path
	if requestPath == "" {
		requestPath = "/"
	}
	requestHost := strings.TrimSpace(r.Host)
	if requestHost == "" && r.URL != nil {
		requestHost = r.URL.Host
	}

	if method == http.MethodConnect {
		p.emit(NetworkErrorMarker{
			Ts:         time.Now().UnixMilli(),
			Method:     method,
			Host:       requestHost,
			Path:       requestPath,
			Status:     http.StatusMethodNotAllowed,
			DurationMs: time.Since(start).Milliseconds(),
		})
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	targetURL, err := p.resolveTarget(r)
	if err != nil {
		p.emit(NetworkErrorMarker{
			Ts:         time.Now().UnixMilli(),
			Method:     method,
			Host:       requestHost,
			Path:       requestPath,
			Status:     http.StatusBadRequest,
			DurationMs: time.Since(start).Milliseconds(),
		})
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	outURL := *targetURL
	outReq := r.Clone(r.Context())
	outReq.RequestURI = ""
	outReq.URL = &outURL
	outReq.Host = outURL.Host
	removeHopByHopHeaders(outReq.Header)
	outReq.Header.Del("Proxy-Authorization")

	resp, err := p.transport.RoundTrip(outReq)
	durationMs := time.Since(start).Milliseconds()
	if err != nil {
		p.emit(NetworkErrorMarker{
			Ts:         time.Now().UnixMilli(),
			Method:     method,
			Host:       outURL.Host,
			Path:       outURL.Path,
			Status:     http.StatusBadGateway,
			DurationMs: durationMs,
		})
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		p.emit(NetworkErrorMarker{
			Ts:         time.Now().UnixMilli(),
			Method:     method,
			Host:       outURL.Host,
			Path:       outURL.Path,
			Status:     resp.StatusCode,
			DurationMs: durationMs,
		})
	}

	removeHopByHopHeaders(resp.Header)
	copyProxyHeaders(w.Header(), resp.Header)
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (p *NetworkMarkerProxy) resolveTarget(r *http.Request) (*url.URL, error) {
	if r == nil || r.URL == nil {
		return nil, errors.New("missing request URL")
	}
	if p.target != nil && !r.URL.IsAbs() {
		u := *p.target
		u.Path = joinProxyURLPath(u.Path, r.URL.Path)
		u.RawPath = ""
		u.RawQuery = r.URL.RawQuery
		return &u, nil
	}
	if r.URL.IsAbs() {
		u := *r.URL
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, fmt.Errorf("unsupported URL scheme %q", u.Scheme)
		}
		if u.Host == "" {
			return nil, errors.New("missing URL host")
		}
		return &u, nil
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return nil, errors.New("missing request host")
	}
	u := &url.URL{
		Scheme:   "http",
		Host:     host,
		Path:     r.URL.Path,
		RawQuery: r.URL.RawQuery,
	}
	return u, nil
}

func joinProxyURLPath(basePath, reqPath string) string {
	if basePath == "" || basePath == "/" {
		if reqPath == "" {
			return "/"
		}
		if strings.HasPrefix(reqPath, "/") {
			return reqPath
		}
		return "/" + reqPath
	}
	if reqPath == "" {
		return basePath
	}
	return strings.TrimRight(basePath, "/") + "/" + strings.TrimLeft(reqPath, "/")
}

var proxyHopByHopHeaders = []string{
	"Connection",
	"Proxy-Connection",
	"Keep-Alive",
	"Proxy-Authenticate",
	"Proxy-Authorization",
	"Te",
	"Trailer",
	"Transfer-Encoding",
	"Upgrade",
}

func removeHopByHopHeaders(h http.Header) {
	if h == nil {
		return
	}
	for _, value := range h.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range proxyHopByHopHeaders {
		h.Del(name)
	}
}

func copyProxyHeaders(dst, src http.Header) {
	for key, values := range src {
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}
