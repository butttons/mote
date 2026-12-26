package daemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/butttons/mote/apps/cli/internal/webui"
)

type ServerOptions struct {
	Config                  *Config
	Manager                 *SessionManager
	Hub                     *EventHub
	Runner                  CommandRunner
	VideoSourceFactory      VideoSourceFactory
	LogSourceFactory        LogSourceFactory
	WsInputHandler          WsInputHandler
	NativeInputHub          *NativeInputHub
	AxTreeHub               *AxTreeHub
	AndroidAutomationDriver AndroidAutomationDriver
	IosPersistentDriver     *IosPersistentDriver
	AdbReverser             AdbReverser
	OnRestart               func()
}

type DaemonServerHandle struct {
	URL            string
	Port           int
	Server         *http.Server
	VideoHub       *VideoStreamHub
	LogHub         *LogStreamHub
	AxTreeHub      *AxTreeHub
	NativeInputHub *NativeInputHub
	daemon         *daemonServer
	closeOnce      sync.Once
	closeErr       error
}

type daemonServer struct {
	config              *Config
	manager             *SessionManager
	stopRestartWatch    func()
	hub                 *EventHub
	runner              CommandRunner
	nativeInputHub      *NativeInputHub
	axTreeHub           *AxTreeHub
	iosPersistentDriver *IosPersistentDriver
	videoHub            *VideoStreamHub
	logHub              *LogStreamHub
	webInspectorHub     *webInspectorHub
	forwardHub          *forwardHub
	wsInputHandler      WsInputHandler
	onRestart           func()
	cors                map[string]string

	unsubscribe     func()
	recorderMu      sync.Mutex
	recorders       map[string]func()
	logRecorders    map[string]LogSourceHandle
	wsMu            sync.Mutex
	wsClients       map[*wsClient]bool
	streamsMu       sync.Mutex
	streams         map[chan struct{}]bool
	transcodeMu     sync.Mutex
	videoTranscodes map[string]*videoTranscodeFlight
	teardownWg      sync.WaitGroup
}

func StartDaemonServer(options ServerOptions) (*DaemonServerHandle, error) {
	config := options.Config
	if config == nil {
		config = LoadConfig(nil)
	}
	runner := options.Runner
	if runner == nil {
		runner = NewExecCommandRunner()
	}
	iosPersistentDriver := options.IosPersistentDriver
	createdIosPersistentDriver := false
	if iosPersistentDriver == nil && options.AxTreeHub == nil && options.NativeInputHub == nil {
		iosPersistentDriver = NewIosPersistentDriver()
		createdIosPersistentDriver = true
	}
	manager := options.Manager
	hub := options.Hub
	if hub == nil && manager != nil {
		hub = manager.hub
	}
	if hub == nil {
		hub = NewEventHub()
	}
	if manager == nil {
		driver := NewDeviceDriver(config, runner, DeviceDriverOptions{IosPersistentDriver: iosPersistentDriver})
		manager = NewSessionManager(SessionManagerOptions{
			Config: config,
			Driver: driver,
			Hub:    hub,
		})
	} else {
		if manager.hub == nil {
			manager.hub = hub
		}
		if iosPersistentDriver != nil && manager.driver != nil {
			manager.driver.SetIosPersistentDriver(iosPersistentDriver)
		}
	}
	automationDriver := options.AndroidAutomationDriver
	if automationDriver == nil && options.AxTreeHub == nil && options.NativeInputHub == nil {
		automationDriver = NewAndroidUiAutomationDriver(config, runner)
	}
	if automationDriver != nil && manager.driver != nil {
		manager.driver.SetAndroidAutomationDriver(automationDriver)
	}
	nativeInputHub := options.NativeInputHub
	if nativeInputHub == nil {
		nativeInputHub = NewNativeInputHub(NativeInputHubOptions{
			Config:                  config,
			Manager:                 manager,
			AndroidAutomationDriver: automationDriver,
			IosPersistentDriver:     iosPersistentDriver,
		})
	} else {
		if automationDriver != nil {
			nativeInputHub.SetAndroidAutomationDriver(automationDriver)
		}
		if iosPersistentDriver != nil {
			nativeInputHub.SetIosPersistentDriver(iosPersistentDriver)
		}
	}
	axTreeHub := options.AxTreeHub
	if axTreeHub == nil {
		axTreeHub = NewAxTreeHub(AxTreeHubOptions{
			Config:              config,
			Runner:              runner,
			AndroidDriver:       automationDriver,
			IosPersistentDriver: iosPersistentDriver,
			ResolveTarget: func(sessionID string) (*AxSessionTarget, error) {
				session, apiErr := manager.GetSession(sessionID)
				if apiErr != nil {
					return nil, apiErr
				}
				target := axTargetForSession(session)
				return &target, nil
			},
		})
	} else if iosPersistentDriver != nil {
		axTreeHub.SetIosPersistentDriver(iosPersistentDriver)
	}
	if manager.driver != nil {
		nativeInputHub.SetIosOrientation(func(target InputSessionTarget) string {
			orient := manager.driver.IosOrientation(target.SessionID, target.UDID)
			if w, h, ok := axTreeHub.GetCachedSpace(target.SessionID); ok && w > 0 && h > 0 && w != h {
				if (w > h) != IsLandscapeOrientation(orient) {
					orient = manager.driver.RefreshIosOrientation(target.SessionID, target.UDID)
				}
			}
			return orient
		})
	}
	wsInputHandler := options.WsInputHandler
	if wsInputHandler == nil {
		wsInputHandler = func(target VideoSessionTarget, message WsInputMessage) {
			if axTreeHub != nil {
				axTreeHub.InvalidateSnapshotCache(target.SessionID)
			}
			nativeInputHub.HandleWsInput(InputSessionTarget{
				SessionID:   target.SessionID,
				Platform:    target.Platform,
				UDID:        target.UDID,
				Serial:      target.Serial,
				Width:       target.Width,
				Height:      target.Height,
				ClientID:    target.ClientID,
				ClientLabel: target.ClientLabel,
			}, message)
		}
	}
	videoFactory := options.VideoSourceFactory
	if videoFactory == nil {
		videoFactory = CreateDefaultVideoSourceFactory(config, manager)
	}
	videoHub := NewVideoStreamHub(videoFactory, wsInputHandler)
	logFactory := options.LogSourceFactory
	if logFactory == nil {
		logFactory = CreateDefaultLogSourceFactory(config)
	}
	logHub := NewLogStreamHub(logFactory)
	manager.SetInteractionBroadcaster(func(sessionID string, event InteractionEvent) {
		videoHub.BroadcastInteraction(sessionID, event)
	})
	cors := map[string]string{
		"Access-Control-Allow-Origin":  config.CorsOrigin,
		"Access-Control-Allow-Methods": "GET, POST, PUT, PATCH, DELETE, OPTIONS",
		"Access-Control-Allow-Headers": "Authorization, Content-Type, X-Filename",
	}
	ds := &daemonServer{
		config:              config,
		manager:             manager,
		hub:                 hub,
		runner:              runner,
		nativeInputHub:      nativeInputHub,
		axTreeHub:           axTreeHub,
		iosPersistentDriver: iosPersistentDriver,
		videoHub:            videoHub,
		logHub:              logHub,
		webInspectorHub:     newWebInspectorHub(),
		forwardHub:          newForwardHub(config, runner, options.AdbReverser),
		wsInputHandler:      wsInputHandler,
		onRestart:           options.OnRestart,
		cors:                cors,
		recorders:           map[string]func(){},
		logRecorders:        map[string]LogSourceHandle{},
		wsClients:           map[*wsClient]bool{},
		streams:             map[chan struct{}]bool{},
		videoTranscodes:     map[string]*videoTranscodeFlight{},
	}
	if config.RecordingStorage.IsConfigured() {
		recordingsDir := config.RecordingsDir
		storage := config.RecordingStorage
		go recoverPendingRecordingUploads(recordingsDir, storage)
	}
	go func() {
		if reaped := manager.ReapOrphanedQEMUProcesses(context.Background()); reaped > 0 {
			fmt.Fprintf(os.Stderr, "[mote] reaped %d orphaned mote QEMU/emulator process(es) on startup\n", reaped)
		}
	}()
	ds.unsubscribe = hub.Subscribe(func(message HostEvent) {
		if message.Type == "session.updated" && message.Session != nil {
			if message.Session.Status == "stopped" {
				sess := *message.Session
				hubTeardown := func() {
					id := sess.ID
					videoHub.StopSession(id)
					logHub.StopSession(id)
					nativeInputHub.StopSession(id)
					axTreeHub.StopSession(id)
					ds.webInspectorHub.StopSession(id)
					ds.forwardHub.StopSession(id)
					if iosPersistentDriver != nil && sess.Platform == "ios" && sess.Device.UDID != "" {
						if !manager.hasOtherActiveSessionForDevice(id, "ios", sess.Device.UDID) {
							iosPersistentDriver.CloseUDID(sess.Device.UDID)
						}
					}
				}
				if sess.Attached {
					ds.teardownWg.Add(1)
					go func() {
						defer ds.teardownWg.Done()
						ds.syncRecordingRecorder(sess)
						hubTeardown()
					}()
				} else {
					ds.syncRecordingRecorder(sess)
					ds.teardownWg.Add(1)
					go func() {
						defer ds.teardownWg.Done()
						hubTeardown()
					}()
				}
			} else {
				ds.syncRecordingRecorder(*message.Session)
			}
		} else if message.Type == "session.removed" {
			id := message.ID
			ds.detachRecordingRecorder(id)
			videoHub.StopSession(id)
			logHub.StopSession(id)
			nativeInputHub.StopSession(id)
			axTreeHub.StopSession(id)
			ds.webInspectorHub.StopSession(id)
			ds.forwardHub.StopSession(id)
		}
	})

	if runtime.GOOS == "darwin" {
		go precompileNativeHelpersFn()
		watchCtx, watchCancel := context.WithCancel(context.Background())
		ds.stopRestartWatch = watchCancel
		go ds.watchIosUserspaceRestarts(watchCtx, func(sess Session) {
			fmt.Fprintf(os.Stderr, "[mote] simulator userspace restarted for %s (%s); reattaching input, video and accessibility helpers\n", sess.ID, sess.Device.UDID)
			ds.nativeInputHub.ResetIosChannel(sess.ID)
			ds.axTreeHub.ResetIosChannel(sess.ID)
			if ds.manager.driver != nil {
				ds.manager.driver.closeIosScreenshotChannel(sess.Device.UDID)
				ds.manager.driver.closeIosPersistentUDID(sess.Device.UDID)
			}
			ds.videoHub.RestartSource(sess.ID)
		})
	}

	addrHost := config.Host
	if addrHost == "" {
		addrHost = "0.0.0.0"
	}
	addr := net.JoinHostPort(addrHost, strconv.Itoa(config.Port))
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		if createdIosPersistentDriver && iosPersistentDriver != nil {
			iosPersistentDriver.Close()
		}
		return nil, err
	}
	actualPort := config.Port
	if tcpAddr, ok := listener.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
	}
	displayHost := addrHost
	if displayHost == "0.0.0.0" || displayHost == "::" || displayHost == "" {
		displayHost = "127.0.0.1"
	}
	httpServer := &http.Server{Handler: http.HandlerFunc(ds.handleHTTP)}
	handle := &DaemonServerHandle{
		URL:            fmt.Sprintf("http://%s:%d", displayHost, actualPort),
		Port:           actualPort,
		Server:         httpServer,
		VideoHub:       videoHub,
		LogHub:         logHub,
		AxTreeHub:      axTreeHub,
		NativeInputHub: nativeInputHub,
		daemon:         ds,
	}
	go func() {
		_ = httpServer.Serve(listener)
	}()
	return handle, nil
}

func (h *DaemonServerHandle) Close() error {
	h.closeOnce.Do(func() {
		ds := h.daemon
		if ds.stopRestartWatch != nil {
			ds.stopRestartWatch()
		}
		if ds.unsubscribe != nil {
			ds.unsubscribe()
		}
		ds.teardownWg.Wait()
		if ds.manager != nil {
			ds.manager.WaitPendingTeardowns()
		}
		ds.recorderMu.Lock()
		detachers := make([]func(), 0, len(ds.recorders))
		for _, detach := range ds.recorders {
			detachers = append(detachers, detach)
		}
		ds.recorders = map[string]func(){}
		logSources := make([]LogSourceHandle, 0, len(ds.logRecorders))
		for _, source := range ds.logRecorders {
			logSources = append(logSources, source)
		}
		ds.logRecorders = map[string]LogSourceHandle{}
		ds.recorderMu.Unlock()
		for _, source := range logSources {
			if source != nil {
				source.Stop()
			}
		}
		for _, detach := range detachers {
			detach()
		}
		if h.VideoHub != nil {
			h.VideoHub.CloseAll()
		}
		if h.LogHub != nil {
			h.LogHub.CloseAll()
		}
		if h.NativeInputHub != nil {
			h.NativeInputHub.CloseAll()
		}
		if h.AxTreeHub != nil {
			h.AxTreeHub.CloseAll()
		}
		if ds.forwardHub != nil {
			ds.forwardHub.CloseAll()
		}
		if ds.iosPersistentDriver != nil {
			ds.iosPersistentDriver.Close()
		}
		if ds.manager != nil && ds.manager.driver != nil {
			reapCtx, reapCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if reaped, err := ds.manager.driver.ReapAllMoteQEMUProcesses(reapCtx); err == nil && reaped > 0 {
				fmt.Fprintf(os.Stderr, "[mote] reaped %d mote QEMU/emulator process(es) on shutdown\n", reaped)
			}
			reapCancel()
		}
		ds.streamsMu.Lock()
		for ch := range ds.streams {
			close(ch)
		}
		ds.streams = map[chan struct{}]bool{}
		ds.streamsMu.Unlock()
		ds.wsMu.Lock()
		clients := make([]*wsClient, 0, len(ds.wsClients))
		for client := range ds.wsClients {
			clients = append(clients, client)
		}
		ds.wsClients = map[*wsClient]bool{}
		ds.wsMu.Unlock()
		for _, client := range clients {
			client.Terminate()
		}
		if h.Server != nil {
			h.closeErr = h.Server.Close()
		}
	})
	return h.closeErr
}

func logTargetForSession(session *Session) LogSessionTarget {
	target := LogSessionTarget{SessionID: session.ID, Platform: session.Platform}
	if session.Device.UDID != "" {
		if session.Platform == "ios" {
			target.UDID = session.Device.UDID
		} else {
			target.Serial = session.Device.UDID
		}
	}
	return target
}

func (s *daemonServer) syncRecordingRecorder(session Session) {
	shouldRecord := session.Recording && (session.Status == "running" || session.Status == "idle")
	if !shouldRecord {
		s.detachRecordingRecorder(session.ID)
		return
	}
	s.recorderMu.Lock()
	_, hasVideo := s.recorders[session.ID]
	_, hasLogs := s.logRecorders[session.ID]
	if hasVideo && hasLogs {
		s.recorderMu.Unlock()
		return
	}
	sessionID := session.ID
	if !hasVideo {
		detach := s.videoHub.AddRecorder(videoTargetForSession(&session), func(data []byte) {
			s.manager.RecordingVideoChunk(sessionID, data)
		})
		s.recorders[sessionID] = detach
	}
	if !hasLogs && s.logHub != nil && s.logHub.factory != nil {
		target := logTargetForSession(&session)
		factory := s.logHub.factory
		s.recorderMu.Unlock()
		source := factory(target, LogSourceCallbacks{
			OnEntry: func(entry DeviceLogEntry) {
				s.manager.RecordingLogEntry(sessionID, entry)
			},
			OnFatalError: func(reason string) {},
		})
		s.recorderMu.Lock()
		if existing, exists := s.logRecorders[sessionID]; exists {
			if source != nil {
				source.Stop()
			}
			_ = existing
		} else if source != nil {
			s.logRecorders[sessionID] = source
		}
	}
	s.recorderMu.Unlock()
}

func (s *daemonServer) detachRecordingRecorder(sessionID string) {
	s.recorderMu.Lock()
	detach := s.recorders[sessionID]
	delete(s.recorders, sessionID)
	logSource := s.logRecorders[sessionID]
	delete(s.logRecorders, sessionID)
	s.recorderMu.Unlock()
	if detach != nil {
		detach()
	}
	if logSource != nil {
		logSource.Stop()
	}
}

func (s *daemonServer) trackWSClient(client *wsClient) {
	s.wsMu.Lock()
	s.wsClients[client] = true
	s.wsMu.Unlock()
}

func (s *daemonServer) untrackWSClient(client *wsClient) {
	s.wsMu.Lock()
	delete(s.wsClients, client)
	s.wsMu.Unlock()
}

func splitPathSegments(escapedPath string) []string {
	parts := strings.Split(escapedPath, "/")
	out := []string{}
	for _, part := range parts {
		if part == "" {
			continue
		}
		decoded, err := url.PathUnescape(part)
		if err != nil {
			decoded = part
		}
		out = append(out, decoded)
	}
	return out
}

func (s *daemonServer) handleHTTP(w http.ResponseWriter, r *http.Request) {
	for key, value := range s.cors {
		w.Header().Set(key, value)
	}
	method := strings.ToUpper(r.Method)
	if method == "OPTIONS" {
		// Chrome's local-network preflight: a public page (the hosted viewer) may reach this loopback daemon.
		if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
		}
		w.WriteHeader(204)
		return
	}
	segments := splitPathSegments(r.URL.EscapedPath())
	if len(segments) > 0 && segments[0] == "api" {
		if !AuthorizedHTTP(r, s.config.AuthToken) && !(s.config.LocalTrust && isLocalTokenless(r, s.config.TrustedOrigins)) {
			writeAPIError(w, NewApiError(401, "UNAUTHORIZED", "A valid bearer token is required.", nil), s.cors)
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			s.handleWS(w, r, method, segments)
			return
		}
		s.handleAPI(w, r, method, segments)
		return
	}
	if method != "GET" && method != "HEAD" {
		writeJSONResponse(w, 405, map[string]any{"error": "Method not allowed", "code": "METHOD_NOT_ALLOWED"}, s.cors)
		return
	}
	if !servesViewer(r) {
		writeAPIError(w, NewApiError(404, "NOT_FOUND", "This host serves the API only. Open the viewer at https://mote.now/app and pair this host.", nil), s.cors)
		return
	}
	if r.URL.Path == "/" {
		w.Header().Set("Location", "/app")
		w.WriteHeader(302)
		return
	}
	s.serveStatic(w, r)
}

var staticMIMETypes = map[string]string{
	".html":  "text/html; charset=utf-8",
	".htm":   "text/html; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".mjs":   "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".map":   "application/json; charset=utf-8",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".ico":   "image/x-icon",
	".woff":  "font/woff",
	".woff2": "font/woff2",
	".ttf":   "font/ttf",
	".wasm":  "application/wasm",
	".txt":   "text/plain; charset=utf-8",
}

// viewerFS picks the viewer files: MOTE_WEB_DIST_DIR when set, else the build bundled into the binary.
func (s *daemonServer) viewerFS() (fs.FS, bool) {
	if s.config.WebDistDir != "" {
		if _, err := os.Stat(filepath.Join(s.config.WebDistDir, "index.html")); err == nil {
			return os.DirFS(s.config.WebDistDir), true
		}
		return nil, false
	}
	return webui.FS()
}

func (s *daemonServer) serveStatic(w http.ResponseWriter, r *http.Request) {
	pathname := r.URL.Path
	isWebEntry := pathname == "/" || pathname == "/app" || pathname == "/app/" || pathname == "/index.html"
	root, ok := s.viewerFS()
	if !ok {
		if isWebEntry {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(404)
			_, _ = io.WriteString(w, "mote web build not found. Use a release binary built with ./motex build, or set MOTE_WEB_DIST_DIR.\n")
			return
		}
		writeAPIError(w, NewApiError(404, "NOT_FOUND", "Not found", nil), s.cors)
		return
	}
	webPath := ""
	switch {
	case pathname == "/app" || pathname == "/app/":
		webPath = ""
	case strings.HasPrefix(pathname, "/app/"):
		webPath = pathname[len("/app/"):]
	default:
		webPath = strings.TrimLeft(pathname, "/")
	}
	relative := path.Clean("/" + webPath)[1:]
	if relative == "" {
		relative = "index.html"
	}
	filePath := relative
	if info, err := fs.Stat(root, filePath); err != nil || info.IsDir() {
		filePath = "index.html" // SPA fallback
	}
	info, err := fs.Stat(root, filePath)
	if err != nil {
		writeAPIError(w, NewApiError(404, "NOT_FOUND", "Not found", nil), s.cors)
		return
	}
	ext := strings.ToLower(path.Ext(filePath))
	contentType := staticMIMETypes[ext]
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	cacheControl := "public, max-age=31536000, immutable"
	if ext == ".html" {
		cacheControl = "no-cache"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Cache-Control", cacheControl)
	w.WriteHeader(200)
	if strings.ToUpper(r.Method) == "HEAD" {
		return
	}
	file, err := root.Open(filePath)
	if err != nil {
		return
	}
	defer file.Close()
	_, _ = io.Copy(w, file)
}

func (s *daemonServer) handleAPI(w http.ResponseWriter, r *http.Request, method string, segments []string) {
	// GET /api/health
	if method == "GET" && len(segments) == 2 && segments[1] == "health" {
		writeJSONResponse(w, 200, s.manager.Health(), s.cors)
		return
	}
	// POST /api/host/recover
	if method == "POST" && len(segments) == 3 && segments[1] == "host" && segments[2] == "recover" {
		var req HostRecoverRequest
		if r.Body != nil {
			defer r.Body.Close()
			raw, _ := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes))
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Invalid JSON body.", nil), s.cors)
					return
				}
			}
		}
		result := s.manager.RecoverHost(r.Context(), req)
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	// POST /api/prune
	if method == "POST" && len(segments) == 2 && segments[1] == "prune" {
		var req PruneRequest
		if r.Body != nil {
			defer r.Body.Close()
			raw, _ := io.ReadAll(io.LimitReader(r.Body, maxJSONBodyBytes))
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Invalid JSON body.", nil), s.cors)
					return
				}
			}
		}
		report, err := s.manager.RunPrune(r.Context(), req)
		if err != nil {
			if apiErr, ok := err.(*ApiError); ok {
				writeAPIError(w, apiErr, s.cors)
				return
			}
			writeAPIError(w, NewApiError(500, "PRUNE_FAILED", err.Error(), nil), s.cors)
			return
		}
		writeJSONResponse(w, 200, report, s.cors)
		return
	}
	// POST /api/host/restart
	if method == "POST" && len(segments) == 3 && segments[1] == "host" && segments[2] == "restart" {
		s.manager.DrainActiveSessions("restart")
		writeJSONResponse(w, 200, map[string]any{"ok": true, "restarting": true}, s.cors)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		onRestart := s.onRestart
		if onRestart == nil {
			onRestart = func() {
				time.Sleep(150 * time.Millisecond)
				os.Exit(0)
			}
		}
		go onRestart()
		return
	}
	// GET/PATCH /api/config
	if len(segments) == 2 && segments[1] == "config" {
		if method == "GET" {
			writeJSONResponse(w, 200, s.manager.GetConfig(), s.cors)
			return
		}
		if method == "PATCH" {
			body, apiErr := readJSONBody(r, maxJSONBodyBytes)
			if apiErr != nil {
				writeAPIError(w, apiErr, s.cors)
				return
			}
			result, updateErr := s.manager.UpdateConfig(body)
			if updateErr != nil {
				writeAPIError(w, updateErr, s.cors)
				return
			}
			writeJSONResponse(w, 200, result, s.cors)
			return
		}
	}
	// GET /api/devices
	if method == "GET" && len(segments) == 2 && segments[1] == "devices" {
		result, err := s.manager.ListTemplates()
		if err != nil {
			writeAPIError(w, err, s.cors)
			return
		}
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	// GET /api/templates
	if method == "GET" && len(segments) == 2 && segments[1] == "templates" {
		result, err := s.manager.ListTemplateInfos()
		if err != nil {
			writeAPIError(w, err, s.cors)
			return
		}
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	// POST /api/templates/promote
	if method == "POST" && len(segments) == 3 && segments[1] == "templates" && segments[2] == "promote" {
		rawBody, apiErr := readJSONBody(r, maxJSONBodyBytes)
		if apiErr != nil {
			writeAPIError(w, apiErr, s.cors)
			return
		}
		body, _ := rawBody.(map[string]any)
		if body == nil {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Request body must be a JSON object.", nil), s.cors)
			return
		}
		sessionID, _ := body["sessionId"].(string)
		recyclePool := true
		if raw, exists := body["recyclePool"]; exists && raw != nil {
			v, ok := raw.(bool)
			if !ok {
				writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"recyclePool" must be a boolean when provided.`, nil), s.cors)
				return
			}
			recyclePool = v
		}
		result, err := s.manager.PromoteSessionToTemplate(sessionID, recyclePool)
		if err != nil {
			writeAPIError(w, err, s.cors)
			return
		}
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	// POST /api/templates/reset
	if method == "POST" && len(segments) == 3 && segments[1] == "templates" && segments[2] == "reset" {
		rawBody, apiErr := readJSONBody(r, maxJSONBodyBytes)
		if apiErr != nil {
			writeAPIError(w, apiErr, s.cors)
			return
		}
		body, _ := rawBody.(map[string]any)
		if body == nil {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Request body must be a JSON object.", nil), s.cors)
			return
		}
		device, _ := body["device"].(string)
		runtimeStr, _ := body["runtime"].(string)
		recyclePool := true
		if raw, exists := body["recyclePool"]; exists && raw != nil {
			v, ok := raw.(bool)
			if !ok {
				writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"recyclePool" must be a boolean when provided.`, nil), s.cors)
				return
			}
			recyclePool = v
		}
		result, err := s.manager.ResetGoldenTemplate(device, runtimeStr, recyclePool)
		if err != nil {
			writeAPIError(w, err, s.cors)
			return
		}
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	// POST /api/warm-pool/recycle
	if method == "POST" && len(segments) == 3 && segments[1] == "warm-pool" && segments[2] == "recycle" {
		var body map[string]any
		if r.ContentLength > 0 {
			rawBody, apiErr := readJSONBody(r, maxJSONBodyBytes)
			if apiErr != nil {
				writeAPIError(w, apiErr, s.cors)
				return
			}
			var ok bool
			body, ok = rawBody.(map[string]any)
			if !ok {
				writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Request body must be a JSON object.", nil), s.cors)
				return
			}
		}
		device, _ := body["device"].(string)
		runtimeStr, _ := body["runtime"].(string)
		result, err := s.manager.RecycleWarmPool(device, runtimeStr)
		if err != nil {
			writeAPIError(w, err, s.cors)
			return
		}
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	// GET /api/artifacts/:filename
	if method == "GET" && len(segments) == 3 && segments[1] == "artifacts" {
		s.handleArtifact(w, r, segments[2])
		return
	}
	// /api/state
	if len(segments) >= 2 && segments[1] == "state" {
		s.handleState(w, r, method, segments)
		return
	}
	// /api/recordings...
	if len(segments) >= 2 && segments[1] == "recordings" {
		if s.handleRecordings(w, r, method, segments) {
			return
		}
	}
	// /api/sessions
	if len(segments) == 2 && segments[1] == "sessions" {
		if method == "GET" {
			writeJSONResponse(w, 200, s.manager.ListSessions(), s.cors)
			return
		}
		if method == "POST" {
			body, apiErr := readJSONBody(r, maxJSONBodyBytes)
			if apiErr != nil {
				writeAPIError(w, apiErr, s.cors)
				return
			}
			if bodyMap, ok := body.(map[string]any); ok {
				requestedName := ""
				if rawName, ok := bodyMap["name"].(string); ok {
					requestedName = strings.TrimSpace(rawName)
				}
				forceNew, _ := bodyMap["forceNew"].(bool)
				if requestedName != "" && !forceNew {
					requestedPlatform, _ := bodyMap["platform"].(string)
					for _, session := range s.manager.ListSessions() {
						if session.Name == requestedName && session.Platform == requestedPlatform &&
							(session.Status == "running" || session.Status == "idle") {
							w.Header().Set("X-Mote-Reused", "true")
							writeJSONResponse(w, 200, struct {
								Session
								Reused  bool `json:"reused"`
								PoolHit bool `json:"poolHit"`
							}{Session: session, Reused: true, PoolHit: false}, s.cors)
							return
						}
					}
				}
			}
			session, createErr := s.manager.CreateSession(body)
			if createErr != nil {
				writeAPIError(w, createErr, s.cors)
				return
			}
			if bodyMap, ok := body.(map[string]any); ok {
				if autoDismiss, _ := bodyMap["autoDismissAlerts"].(bool); autoDismiss {
					dismissed := DismissSystemAlerts(DismissSystemAlertsOptions{
						SessionID:      session.ID,
						AxTarget:       axTargetForSession(session),
						InputTarget:    inputTargetForSession(session),
						AxTreeHub:      s.axTreeHub,
						NativeInputHub: s.nativeInputHub,
						RecordActivity: func(draft RecordActivityDraft) {
							_, _ = s.manager.RecordActivity(session.ID, draft)
						},
					})
					_ = dismissed
				}
			}
			writeJSONResponse(w, 201, session, s.cors)
			return
		}
		writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
		return
	}
	// /api/sessions/:id...
	if len(segments) >= 3 && segments[1] == "sessions" {
		sessionID := segments[2]
		if len(segments) == 3 {
			switch method {
			case "GET":
				session, err := s.manager.GetSession(sessionID)
				if err != nil {
					writeAPIError(w, err, s.cors)
					return
				}
				writeJSONResponse(w, 200, session, s.cors)
				return
			case "PATCH":
				body, apiErr := readJSONBody(r, maxJSONBodyBytes)
				if apiErr != nil {
					writeAPIError(w, apiErr, s.cors)
					return
				}
				bodyMap, _ := body.(map[string]any)
				session, err := s.manager.UpdateSession(sessionID, bodyMap)
				if err != nil {
					writeAPIError(w, err, s.cors)
					return
				}
				writeJSONResponse(w, 200, session, s.cors)
				return
			case "DELETE":
				forget := r.URL.Query().Get("forget") == "true" || r.URL.Query().Get("forget") == "1"
				var session *Session
				var err *ApiError
				if forget {
					session, err = s.manager.ForgetSession(sessionID)
				} else {
					session, err = s.manager.StopSession(sessionID)
				}
				if err != nil {
					writeAPIError(w, err, s.cors)
					return
				}
				writeJSONResponse(w, 200, map[string]any{"ok": true, "id": sessionID, "session": session}, s.cors)
				return
			default:
				writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
				return
			}
		}
		if len(segments) == 4 {
			switch segments[3] {
			case "stop":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					var endedBy string
					if bodyMap, ok := body.(map[string]any); ok {
						if value, ok := bodyMap["endedBy"].(string); ok {
							endedBy = value
						}
					}
					session, err := s.manager.StopSession(sessionID, StopSessionOptions{EndedBy: endedBy})
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					writeJSONResponse(w, 200, session, s.cors)
					return
				}
			case "mark":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, ok := body.(map[string]any)
					if !ok {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Request body must be a JSON object.", nil), s.cors)
						return
					}
					label, _ := bodyMap["label"].(string)
					actor := "agent"
					if a, ok := bodyMap["actor"].(string); ok && (a == "agent" || a == "human" || a == "system") {
						actor = a
					}
					marker, markErr := s.manager.AddMark(sessionID, label, actor)
					if markErr != nil {
						writeAPIError(w, markErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, map[string]any{
						"ok":     true,
						"t":      marker.T,
						"kind":   marker.Kind,
						"label":  marker.Label,
						"actor":  marker.Actor,
						"marker": marker,
					}, s.cors)
					return
				}
			case "activity":
				if method == "GET" {
					activity, err := s.manager.Activity(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					if actorParam := r.URL.Query().Get("actor"); r.URL.Query().Has("actor") {
						if actorParam != "human" && actorParam != "agent" && actorParam != "system" {
							writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"actor" must be one of "human", "agent", or "system".`, nil), s.cors)
							return
						}
						filtered := []ActivityEntry{}
						for _, entry := range activity {
							if entry.Actor == actorParam {
								filtered = append(filtered, entry)
							}
						}
						activity = filtered
					}
					if r.URL.Query().Has("limit") {
						rawLimit := r.URL.Query().Get("limit")
						parsed, parseErr := strconv.ParseFloat(strings.TrimSpace(rawLimit), 64)
						if parseErr != nil || parsed != float64(int(parsed)) || parsed <= 0 {
							writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"limit" must be a positive integer.`, nil), s.cors)
							return
						}
						limit := int(parsed)
						if limit < len(activity) {
							activity = activity[len(activity)-limit:]
						}
					}
					writeJSONResponse(w, 200, map[string]any{"sessionId": sessionID, "activity": activity}, s.cors)
					return
				}
			case "screenshots":
				if method == "GET" {
					screenshots, err := s.manager.Screenshots(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					writeJSONResponse(w, 200, screenshots, s.cors)
					return
				}
			case "logs":
				if method == "GET" {
					lines := 200
					if r.URL.Query().Has("lines") {
						raw := r.URL.Query().Get("lines")
						if parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil && isFinite(parsed) {
							clamped := int(parsed)
							if clamped > 500 {
								clamped = 500
							}
							if clamped < 1 {
								clamped = 1
							}
							lines = clamped
						}
					}
					filter := SessionLogsFilter{
						App:  strings.TrimSpace(r.URL.Query().Get("app")),
						Tag:  strings.TrimSpace(r.URL.Query().Get("tag")),
						Grep: strings.TrimSpace(r.URL.Query().Get("grep")),
					}
					result, err := s.manager.LogsWithFilter(sessionID, lines, filter)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "thumbnail":
				if method == "GET" {
					data, err := s.manager.SessionThumbnail(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					w.Header().Set("Content-Type", "image/png")
					w.Header().Set("Content-Length", strconv.Itoa(len(data)))
					w.Header().Set("Cache-Control", "no-store")
					w.WriteHeader(200)
					_, _ = w.Write(data)
					return
				}
			case "screenshot":
				if method == "POST" || method == "GET" {
					options := CaptureScreenshotOptions{}
					if method == "POST" {
						body, apiErr := readJSONBody(r, maxJSONBodyBytes)
						if apiErr != nil {
							writeAPIError(w, apiErr, s.cors)
							return
						}
						if bodyMap, ok := body.(map[string]any); ok {
							if rawWindow, exists := bodyMap["window"]; exists {
								window, ok := rawWindow.(bool)
								if !ok {
									writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "window must be a boolean.", nil), s.cors)
									return
								}
								options.Window = window
							}
							if rawFormat, exists := bodyMap["format"]; exists && rawFormat != nil {
								text, _ := rawFormat.(string)
								format, ok := NormalizeScreenshotFormat(text)
								if !ok {
									writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `format must be "png" or "jpeg".`, nil), s.cors)
									return
								}
								options.Format = format
							}
							if rawQuality, exists := bodyMap["quality"]; exists && rawQuality != nil {
								quality, ok := rawQuality.(float64)
								if !ok || quality < 1 || quality > 100 {
									writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "quality must be a number from 1 to 100.", nil), s.cors)
									return
								}
								options.Quality = int(quality)
							}
							if rawLongPress, exists := bodyMap["longPress"]; exists && rawLongPress != nil {
								longPress, parseErr := parseScreenshotLongPress(rawLongPress)
								if parseErr != nil {
									writeAPIError(w, parseErr, s.cors)
									return
								}
								options.LongPress = longPress
							}
						}
					}
					if options.LongPress != nil && !options.Window {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"longPress" requires "window": true.`, nil), s.cors)
						return
					}
					shot, err := s.manager.CaptureScreenshotWithOptions(sessionID, options)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					writeJSONResponse(w, 200, shot, s.cors)
					return
				}
			case "snapshot":
				if method == "GET" || method == "POST" {
					if method == "POST" {
						_, _ = readJSONBody(r, maxJSONBodyBytes)
					}
					session, err := s.getRunningSession(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					result, execErr := s.executeSnapshotAction(session, true)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					elements, _ := result["elements"].([]AxElement)
					spaceW, spaceH := inferSnapshotSpace(elements, axTargetForSession(session))
					ApplySnapshotQuery(result, session.Platform, ParseSnapshotQuery(r.URL.Query()), spaceW, spaceH)
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "diff":
				if method == "GET" || method == "POST" {
					if method == "POST" {
						_, _ = readJSONBody(r, maxJSONBodyBytes)
					}
					session, err := s.getRunningSession(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					result, execErr := s.executeDiffAction(session)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "wait":
				if method == "POST" {
					session, err := s.getRunningSession(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					result, execErr := s.executeWaitAction(session, body, false)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "find":
				if method == "POST" {
					session, err := s.getRunningSession(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					result, execErr := s.executeFindAction(session, body)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "open":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					result, execErr := s.executeOpenAction(sessionID, body)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "input":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					result, execErr := s.executeInputAction(sessionID, body)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "batch":
				if method == "POST" {
					session, batchErr := s.getRunningSession(sessionID)
					if batchErr != nil {
						writeAPIError(w, batchErr, s.cors)
						return
					}
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					result, execErr := s.executeBatchAction(session, body)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "clear-data":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					app, _ := bodyMap["app"].(string)
					if app == "" {
						app, _ = bodyMap["bundleId"].(string)
					}
					if app == "" {
						app, _ = bodyMap["packageId"].(string)
					}
					if strings.TrimSpace(app) == "" {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `clear-data requires a non-empty "app" string.`, nil), s.cors)
						return
					}
					result, execErr := s.manager.ClearAppData(sessionID, strings.TrimSpace(app))
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "container":
				if len(segments) == 4 && method == "GET" {
					app := strings.TrimSpace(r.URL.Query().Get("app"))
					relPath := r.URL.Query().Get("path")
					result, apiErr := s.manager.ListAppContainer(sessionID, app, relPath)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "prefs":
				if method == "GET" {
					app := strings.TrimSpace(r.URL.Query().Get("app"))
					key := r.URL.Query().Get("key")
					file := r.URL.Query().Get("file")
					result, apiErr := s.manager.GetAppPrefs(sessionID, app, key, file)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
				if method == "PUT" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					app, _ := bodyMap["app"].(string)
					key, _ := bodyMap["key"].(string)
					file, _ := bodyMap["file"].(string)
					prefType, _ := bodyMap["type"].(string)
					valRaw := ""
					if v, ok := bodyMap["value"]; ok && v != nil {
						valRaw = fmt.Sprintf("%v", v)
					}
					result, setErr := s.manager.SetAppPref(sessionID, strings.TrimSpace(app), key, valRaw, prefType, file)
					if setErr != nil {
						writeAPIError(w, setErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
				if method == "DELETE" {
					app := strings.TrimSpace(r.URL.Query().Get("app"))
					key := r.URL.Query().Get("key")
					file := r.URL.Query().Get("file")
					result, delErr := s.manager.DeleteAppPref(sessionID, app, key, file)
					if delErr != nil {
						writeAPIError(w, delErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "appearance":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					mode, _ := bodyMap["appearance"].(string)
					if mode == "" {
						mode, _ = bodyMap["mode"].(string)
					}
					mode = strings.ToLower(strings.TrimSpace(mode))
					if mode != "dark" && mode != "light" {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `appearance must be "dark" or "light".`, nil), s.cors)
						return
					}
					result, execErr := s.manager.SetAppearance(sessionID, mode)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "location":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					lat, okLat := numberValue(bodyMap["latitude"])
					if !okLat {
						lat, okLat = numberValue(bodyMap["lat"])
					}
					lng, okLng := numberValue(bodyMap["longitude"])
					if !okLng {
						lng, okLng = numberValue(bodyMap["lng"])
					}
					if !okLat || !okLng {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `location requires numeric "latitude" and "longitude".`, nil), s.cors)
						return
					}
					result, execErr := s.manager.SetLocation(sessionID, lat, lng)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "services":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					action, _ := bodyMap["action"].(string)
					action = strings.ToLower(strings.TrimSpace(action))
					if action != "enable" && action != "disable" {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"action" must be "enable" or "disable".`, nil), s.cors)
						return
					}
					services, ok := stringSliceValue(bodyMap["services"])
					if !ok || len(services) == 0 {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"services" must be a non-empty array of category IDs or daemon labels.`, nil), s.cors)
						return
					}
					result, execErr := s.manager.ToggleSessionServices(r.Context(), sessionID, services, action == "enable")
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "push":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					bundleID, _ := bodyMap["bundleId"].(string)
					if bundleID == "" {
						bundleID, _ = bodyMap["bundle"].(string)
					}
					var payload []byte
					switch value := bodyMap["payload"].(type) {
					case map[string]any, []any:
						payload, _ = json.Marshal(value)
					case string:
						payload = []byte(value)
					}
					if len(payload) == 0 {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `push requires a JSON object "payload".`, nil), s.cors)
						return
					}
					pushType, _ := bodyMap["pushType"].(string)
					if pushType == "" {
						pushType, _ = bodyMap["push_type"].(string)
					}
					result, execErr := s.manager.PushNotification(sessionID, strings.TrimSpace(bundleID), payload, strings.TrimSpace(pushType))
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "clipboard":
				if method == "GET" {
					result, execErr := s.manager.GetClipboard(sessionID)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					text, okText := bodyMap["text"].(string)
					if !okText {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `clipboard requires string "text".`, nil), s.cors)
						return
					}
					result, execErr := s.manager.SetClipboard(sessionID, text)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "biometric":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					action, _ := bodyMap["action"].(string)
					result, execErr := s.manager.Biometric(sessionID, action)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "device":
				if method == "GET" {
					result, execErr := s.manager.GetDeviceSettings(sessionID)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					if bodyMap == nil {
						bodyMap = map[string]any{}
					}
					overrides := DeviceOverrides{}
					overrides.Appearance, _ = bodyMap["appearance"].(string)
					overrides.TextSize, _ = bodyMap["textSize"].(string)
					overrides.LargerA11ySizes, _ = bodyMap["largerA11ySizes"].(string)
					overrides.IncreaseContrast, _ = bodyMap["increaseContrast"].(string)
					overrides.ReduceMotion, _ = bodyMap["reduceMotion"].(string)
					overrides.ReduceTransparency, _ = bodyMap["reduceTransparency"].(string)
					overrides.ShowBorders, _ = bodyMap["showBorders"].(string)
					overrides.ColorFilter, _ = bodyMap["colorFilter"].(string)
					overrides.VoiceOver, _ = bodyMap["voiceOver"].(string)
					if lg, ok := bodyMap["liquidGlass"].(string); ok {
						overrides.LiquidGlass = lg
					} else if lgNum, ok := numberValue(bodyMap["liquidGlass"]); ok {
						overrides.LiquidGlass = formatGoNumber(lgNum)
					}
					overrides.Orientation, _ = bodyMap["orientation"].(string)
					overrides.Location, _ = bodyMap["location"].(string)
					overrides.Posture, _ = bodyMap["posture"].(string)
					if ha, ok := bodyMap["hingeAngle"].(string); ok {
						overrides.HingeAngle = ha
					} else if haNum, ok := numberValue(bodyMap["hingeAngle"]); ok {
						overrides.HingeAngle = formatGoNumber(haNum)
					}
					result, execErr := s.manager.ApplyDeviceOverrides(sessionID, overrides)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					if strings.TrimSpace(overrides.Posture) != "" || strings.TrimSpace(overrides.HingeAngle) != "" {
						if updated, gErr := s.manager.GetSession(sessionID); gErr == nil && s.videoHub != nil {
							s.videoHub.RestartSourceWithTarget(sessionID, videoTargetForSession(updated))
						}
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "pinch", "edge-swipe":
				if method == "POST" {
					session, err := s.getRunningSession(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					if session.Platform != "ios" {
						writeAPIError(w, NewApiError(400, "GESTURE_UNSUPPORTED", "pinch and edge-swipe are supported on iOS simulators only.", nil), s.cors)
						return
					}
					duration := 400
					if d, ok := bodyMap["durationMs"].(float64); ok && d > 0 {
						duration = int(d)
					}
					target := inputTargetForSession(session)
					var done bool
					detail := ""
					if segments[3] == "pinch" {
						scale := 2.0
						if v, ok := bodyMap["scale"].(float64); ok && v > 0 {
							scale = v
						}
						cx, cy := 0.5, 0.5
						if ref, ok := bodyMap["ref"].(string); ok && strings.TrimSpace(ref) != "" {
							resolved := s.axTreeHub.ResolveRef(sessionID, strings.TrimSpace(ref))
							if resolved == nil {
								writeAPIError(w, NewApiError(404, "REF_NOT_FOUND", "Unknown ref "+ref+"; take a fresh snapshot.", nil), s.cors)
								return
							}
							cx, cy = resolved.X, resolved.Y
						} else {
							if v, ok := bodyMap["x"].(float64); ok {
								cx = v
							}
							if v, ok := bodyMap["y"].(float64); ok {
								cy = v
							}
						}
						done = s.nativeInputHub.PinchNormalized(target, cx, cy, scale, duration)
						detail = fmt.Sprintf("pinch x%.2f at %.2f,%.2f", scale, cx, cy)
					} else {
						edge, _ := bodyMap["edge"].(string)
						if _, ok := iosEdgeCodes[strings.ToLower(strings.TrimSpace(edge))]; !ok {
							writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `edge must be one of "left", "right", "top", "bottom".`, nil), s.cors)
							return
						}
						done = s.nativeInputHub.EdgeSwipeNormalized(target, edge, duration)
						detail = "edge-swipe from " + edge
					}
					if !done {
						writeAPIError(w, NewApiError(502, "GESTURE_FAILED", "The gesture could not be delivered to the simulator.", nil), s.cors)
						return
					}
					s.axTreeHub.InvalidateSnapshotCache(sessionID)
					_, _ = s.manager.RecordActivity(sessionID, RecordActivityDraft{Kind: "gesture", Command: segments[3], Detail: detail, Status: "ok"})
					writeJSONResponse(w, 200, map[string]any{"ok": true, "sessionId": sessionID, "gesture": segments[3], "detail": detail}, s.cors)
					return
				}
			case "shake":
				if method == "POST" {
					result, execErr := s.manager.Shake(sessionID)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "rotate":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					target := ""
					if bodyMap != nil {
						if o, ok := bodyMap["orientation"].(string); ok && strings.TrimSpace(o) != "" {
							target = o
						} else if dir, ok := bodyMap["direction"].(string); ok && strings.TrimSpace(dir) != "" {
							target = dir
						}
					}
					result, execErr := s.manager.Rotate(sessionID, target)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "display-info":
				if method == "GET" {
					result, execErr := s.manager.DisplayInfo(sessionID)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "status-bar":
				if method == "GET" {
					result, execErr := s.manager.StatusBar(sessionID, StatusBarParams{Action: "list"})
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
				if method == "DELETE" {
					result, execErr := s.manager.StatusBar(sessionID, StatusBarParams{Action: "clear"})
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					bodyMap, _ := body.(map[string]any)
					if bodyMap == nil {
						bodyMap = map[string]any{}
					}
					params := StatusBarParams{}
					params.Action, _ = bodyMap["action"].(string)
					params.Time, _ = bodyMap["time"].(string)
					params.DataNetwork, _ = bodyMap["dataNetwork"].(string)
					params.WiFiMode, _ = bodyMap["wifiMode"].(string)
					params.WiFiBars, _ = bodyMap["wifiBars"].(string)
					params.CellularMode, _ = bodyMap["cellularMode"].(string)
					params.CellularBars, _ = bodyMap["cellularBars"].(string)
					params.OperatorName, _ = bodyMap["operatorName"].(string)
					params.BatteryState, _ = bodyMap["batteryState"].(string)
					params.BatteryLevel, _ = bodyMap["batteryLevel"].(string)
					result, execErr := s.manager.StatusBar(sessionID, params)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			case "install":
				if method == "POST" {
					s.handleInstall(w, r, sessionID)
					return
				}
			case "hot-reload":
				if method == "POST" {
					s.handleHotReload(w, r, sessionID)
					return
				}
				writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
				return
			case "files":
				if method == "POST" {
					s.handleFilePush(w, r, sessionID)
					return
				}
				writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
				return
			case "apps":
				if method == "GET" {
					apps, err := s.manager.SessionApps(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					writeJSONResponse(w, 200, map[string]any{"sessionId": sessionID, "apps": apps}, s.cors)
					return
				}
			case "vitals":
				if method == "GET" {
					samples, err := s.manager.SessionVitals(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					resp := map[string]any{"sessionId": sessionID, "samples": samples}
					if session, getErr := s.manager.GetSession(sessionID); getErr == nil {
						meta := vitalsMetadataForPlatform(session.Platform)
						if meta.Scope != "" {
							resp["scope"] = meta.Scope
						}
						if meta.CPUNote != "" {
							resp["cpuNote"] = meta.CPUNote
						}
						if meta.CPUCores > 0 {
							resp["cpuCores"] = meta.CPUCores
						}
					}
					writeJSONResponse(w, 200, resp, s.cors)
					return
				}
			case "ensure":
				if method == "POST" {
					s.handleEnsure(w, r, method, segments)
					return
				}
			case "stream":
				if method == "GET" {
					session, err := s.manager.GetSession(sessionID)
					if err != nil {
						writeAPIError(w, err, s.cors)
						return
					}
					if session.Status != "running" && session.Status != "idle" {
						writeAPIError(w, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", sessionID, session.Status), nil), s.cors)
						return
					}
					s.streamMJPEG(w, r, sessionID)
					return
				}
			case "tap", "fill", "type", "swipe", "press", "dismiss-alert", "scroll", "longpress":
				if method == "POST" {
					body, apiErr := readJSONBody(r, maxJSONBodyBytes)
					if apiErr != nil {
						writeAPIError(w, apiErr, s.cors)
						return
					}
					if segments[3] == "dismiss-alert" {
						s.handleDismissAlert(w, sessionID)
						return
					}
					actionBody := normalizeDirectActionBody(segments[3], body)
					result, execErr := s.executeInputAction(sessionID, actionBody)
					if execErr != nil {
						writeAPIError(w, execErr, s.cors)
						return
					}
					writeJSONResponse(w, 200, result, s.cors)
					return
				}
			}
		}
	}
	if len(segments) == 5 && segments[1] == "sessions" && segments[3] == "state" && (segments[4] == "save" || segments[4] == "restore") {
		s.handleSessionState(w, r, method, segments[2], segments[4])
		return
	}
	if len(segments) == 5 && segments[1] == "sessions" && segments[3] == "install" {
		if method == "GET" {
			s.handleInstallJob(w, r, segments[2], segments[4])
			return
		}
		writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
		return
	}
	if len(segments) == 5 && segments[1] == "sessions" && segments[3] == "web" && segments[4] == "eval" && method == "POST" {
		sessionID := segments[2]
		body, apiErr := readJSONBody(r, maxJSONBodyBytes)
		if apiErr != nil {
			writeAPIError(w, apiErr, s.cors)
			return
		}
		bodyMap, _ := body.(map[string]any)
		expr, _ := bodyMap["expression"].(string)
		if strings.TrimSpace(expr) == "" {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `web/eval requires a non-empty "expression" string.`, nil), s.cors)
			return
		}
		result, evalErr := s.manager.EvalWebJS(r.Context(), sessionID, expr)
		if evalErr != nil {
			writeAPIError(w, evalErr, s.cors)
			return
		}
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	if len(segments) == 5 && segments[1] == "sessions" && segments[3] == "web" && (segments[4] == "console" || segments[4] == "network") && method == "GET" {
		sessionID := segments[2]
		session, apiErr := s.manager.GetSession(sessionID)
		if apiErr != nil {
			writeAPIError(w, apiErr, s.cors)
			return
		}
		if session.Status != "running" && session.Status != "idle" {
			writeAPIError(w, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", sessionID, session.Status), nil), s.cors)
			return
		}
		limit := webInspectorDefaultLim
		if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
			if n, err := strconv.Atoi(rawLimit); err == nil && n > 0 {
				limit = n
			}
		}
		target := session.Device.UDID
		if session.Platform != "ios" && session.Platform != "android" {
			writeAPIError(w, NewApiError(400, "UNSUPPORTED_PLATFORM", fmt.Sprintf("web %s is not supported on platform %q", segments[4], session.Platform), nil), s.cors)
			return
		}
		if segments[4] == "console" {
			entries := s.webInspectorHub.Console(sessionID, session.Platform, target, limit)
			writeJSONResponse(w, 200, map[string]any{"ok": true, "entries": entries}, s.cors)
			return
		}
		entries := s.webInspectorHub.Network(sessionID, session.Platform, target, limit)
		writeJSONResponse(w, 200, map[string]any{"ok": true, "entries": entries}, s.cors)
		return
	}
	if len(segments) == 5 && segments[1] == "sessions" && segments[3] == "container" && segments[4] == "file" {
		sessionID := segments[2]
		app := strings.TrimSpace(r.URL.Query().Get("app"))
		relPath := r.URL.Query().Get("path")
		if method == "GET" {
			data, truncated, apiErr := s.manager.ReadAppContainerFile(sessionID, app, relPath)
			if apiErr != nil {
				writeAPIError(w, apiErr, s.cors)
				return
			}
			if truncated {
				w.Header().Set("X-Mote-Truncated", "true")
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(200)
			_, _ = w.Write(data)
			return
		}
		if method == "PUT" {
			defer r.Body.Close()
			limited := io.LimitReader(r.Body, maxContainerFileBytes+1)
			data, readErr := io.ReadAll(limited)
			if readErr != nil {
				writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Failed to read request body.", nil), s.cors)
				return
			}
			if len(data) > maxContainerFileBytes {
				writeAPIError(w, NewApiError(413, "PAYLOAD_TOO_LARGE", fmt.Sprintf("File exceeds maximum allowed size of %d bytes.", maxContainerFileBytes), nil), s.cors)
				return
			}
			result, apiErr := s.manager.WriteAppContainerFile(sessionID, app, relPath, data)
			if apiErr != nil {
				writeAPIError(w, apiErr, s.cors)
				return
			}
			writeJSONResponse(w, 200, result, s.cors)
			return
		}
		writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
		return
	}
	writeAPIError(w, NewApiError(404, "NOT_FOUND", "API route not found.", nil), s.cors)
}

func (s *daemonServer) handleState(w http.ResponseWriter, r *http.Request, method string, segments []string) {
	if len(segments) == 2 {
		if method != "GET" {
			writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
			return
		}
		writeJSONResponse(w, 200, map[string]any{"states": s.manager.ListAppStates()}, s.cors)
		return
	}
	if len(segments) == 3 {
		if method != "DELETE" {
			writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
			return
		}
		name := strings.TrimSpace(segments[2])
		if err := s.manager.DeleteAppState(name); err != nil {
			writeAPIError(w, err, s.cors)
			return
		}
		writeJSONResponse(w, 200, map[string]any{"ok": true, "name": name}, s.cors)
		return
	}
	writeAPIError(w, NewApiError(404, "NOT_FOUND", "API route not found.", nil), s.cors)
}

func (s *daemonServer) handleSessionState(w http.ResponseWriter, r *http.Request, method, sessionID, action string) {
	if method != "POST" {
		writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
		return
	}
	body, apiErr := readJSONBody(r, maxJSONBodyBytes)
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	bodyMap, _ := body.(map[string]any)
	if bodyMap == nil {
		bodyMap = map[string]any{}
	}
	name, _ := bodyMap["name"].(string)
	app, _ := bodyMap["app"].(string)
	if strings.TrimSpace(app) == "" {
		if bundleID, ok := bodyMap["bundleId"].(string); ok {
			app = bundleID
		}
	}
	if strings.TrimSpace(app) == "" {
		if packageID, ok := bodyMap["packageId"].(string); ok {
			app = packageID
		}
	}
	launch := false
	if rawLaunch, exists := bodyMap["launch"]; exists && rawLaunch != nil {
		value, ok := rawLaunch.(bool)
		if !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"launch" must be a boolean when provided.`, nil), s.cors)
			return
		}
		launch = value
	}
	var result map[string]any
	var execErr *ApiError
	if action == "save" {
		result, execErr = s.manager.SaveAppState(sessionID, name, app, launch)
	} else {
		result, execErr = s.manager.RestoreAppState(sessionID, name, app, launch)
	}
	if execErr != nil {
		writeAPIError(w, execErr, s.cors)
		return
	}
	writeJSONResponse(w, 200, result, s.cors)
}

func normalizeDirectActionBody(kind string, raw any) any {
	body, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	if _, hasType := body["type"]; hasType {
		return body
	}
	if _, hasTag := body["_tag"]; hasTag {
		return body
	}
	copyBody := map[string]any{}
	for k, v := range body {
		copyBody[k] = v
	}
	switch kind {
	case "tap", "press":
		if _, ok := body["ref"]; ok {
			copyBody["type"] = "tap"
			return copyBody
		}
		if _, ok := body["selector"]; ok {
			copyBody["type"] = "tap"
			return copyBody
		}
		if kind == "press" {
			if _, ok := body["key"]; ok {
				copyBody["type"] = "key"
				return copyBody
			}
			if _, ok := body["button"]; ok {
				copyBody["type"] = "button"
				return copyBody
			}
		}
		x, okX := numberValue(body["x"])
		y, okY := numberValue(body["y"])
		if okX && okY && x <= 1 && y <= 1 {
			copyBody["_tag"] = "tap"
		} else {
			copyBody["type"] = "tap"
		}
	case "fill":
		copyBody["type"] = "fill"
	case "type":
		copyBody["type"] = "type"
	case "swipe":
		x1, ok1 := numberValue(body["x1"])
		y1, ok2 := numberValue(body["y1"])
		x2, ok3 := numberValue(body["x2"])
		y2, ok4 := numberValue(body["y2"])
		if ok1 && ok2 && ok3 && ok4 && x1 <= 1 && y1 <= 1 && x2 <= 1 && y2 <= 1 {
			copyBody["_tag"] = "swipe"
		} else {
			copyBody["type"] = "swipe"
		}
	case "scroll":
		copyBody["type"] = "scroll"
	case "longpress":
		copyBody["type"] = "longpress"
	}
	return copyBody
}

func (s *daemonServer) handleDismissAlert(w http.ResponseWriter, sessionID string) {
	session, err := s.getRunningSession(sessionID)
	if err != nil {
		writeAPIError(w, err, s.cors)
		return
	}
	dismissed := DismissSystemAlerts(DismissSystemAlertsOptions{
		SessionID:      session.ID,
		AxTarget:       axTargetForSession(session),
		InputTarget:    inputTargetForSession(session),
		AxTreeHub:      s.axTreeHub,
		NativeInputHub: s.nativeInputHub,
		RecordActivity: func(draft RecordActivityDraft) {
			_, _ = s.manager.RecordActivity(session.ID, draft)
		},
	})
	writeJSONResponse(w, 200, map[string]any{"ok": true, "dismissedAlerts": dismissed}, s.cors)
}

func (s *daemonServer) getRunningSession(id string) (*Session, *ApiError) {
	session, err := s.manager.GetSession(id)
	if err != nil {
		return nil, err
	}
	if session.Status != "running" && session.Status != "idle" {
		return nil, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", id, session.Status), nil)
	}
	return session, nil
}

func parseScreenshotLongPress(raw any) (*ScreenshotLongPressOptions, *ApiError) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, NewApiError(400, "INVALID_REQUEST", `"longPress" must be an object with x, y, durationMs, and optional settleMs.`, nil)
	}
	x, okX := numberValue(obj["x"])
	y, okY := numberValue(obj["y"])
	if !okX || !okY || math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) || x < 0 || x > 1 || y < 0 || y > 1 {
		return nil, NewApiError(400, "INVALID_REQUEST", `"longPress.x" and "longPress.y" must be normalized numbers between 0 and 1.`, nil)
	}
	parseInt := func(key string) (int, bool) {
		value, exists := obj[key]
		if !exists || value == nil {
			return 0, false
		}
		num, ok := numberValue(value)
		if !ok || math.IsNaN(num) || math.IsInf(num, 0) || math.Trunc(num) != num || num > math.MaxInt32 || num < math.MinInt32 {
			return 0, false
		}
		return int(num), true
	}
	durationMs, ok := parseInt("durationMs")
	if !ok || durationMs <= 0 {
		return nil, NewApiError(400, "INVALID_REQUEST", `"longPress.durationMs" must be a positive integer.`, nil)
	}
	longPress := &ScreenshotLongPressOptions{X: x, Y: y, DurationMs: durationMs}
	if rawSettle, exists := obj["settleMs"]; exists && rawSettle != nil {
		settleMs, ok := parseInt("settleMs")
		if !ok || settleMs < 0 {
			return nil, NewApiError(400, "INVALID_REQUEST", `"longPress.settleMs" must be a non-negative integer.`, nil)
		}
		longPress.SettleMs = &settleMs
	}
	return longPress, nil
}

func (s *daemonServer) handleArtifact(w http.ResponseWriter, r *http.Request, filename string) {
	if filename == "" || strings.Contains(filename, "/") || strings.Contains(filename, "\\") || strings.Contains(filename, "..") {
		writeAPIError(w, NewApiError(400, "INVALID_ARTIFACT", "Invalid artifact filename.", nil), s.cors)
		return
	}
	root, err := filepath.Abs(s.config.ArtifactsDir)
	if err != nil {
		writeAPIError(w, NewApiError(500, "INTERNAL_ERROR", err.Error(), nil), s.cors)
		return
	}
	filePath, err := filepath.Abs(filepath.Join(root, filename))
	if err != nil || !strings.HasPrefix(filePath, root+string(os.PathSeparator)) {
		writeAPIError(w, NewApiError(400, "INVALID_ARTIFACT", "Invalid artifact filename.", nil), s.cors)
		return
	}
	if r.URL.Query().Get("thumb") == "1" {
		thumb := GetArtifactThumbnail(ArtifactThumbnailOptions{
			SourcePath: filePath,
			Filename:   filename,
			Width:      ClampThumbWidth(r.URL.Query().Get("w")),
		})
		if thumb != nil {
			w.Header().Set("Content-Type", thumb.ContentType)
			w.Header().Set("Content-Length", strconv.Itoa(len(thumb.Data)))
			w.Header().Set("Cache-Control", thumb.CacheControl)
			w.WriteHeader(200)
			_, _ = w.Write(thumb.Data)
			return
		}
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		writeAPIError(w, NewApiError(404, "ARTIFACT_NOT_FOUND", "Artifact not found.", nil), s.cors)
		return
	}
	ext := strings.ToLower(filepath.Ext(filename))
	contentType := "image/png"
	if ext == ".jpg" || ext == ".jpeg" {
		contentType = "image/jpeg"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(200)
	_, _ = w.Write(data)
}

func (s *daemonServer) writeRecordingStorageRedirect(w http.ResponseWriter, r *http.Request, recordingID string, meta *RecordingMeta, filename string) bool {
	if meta == nil || meta.Storage == nil || !strings.EqualFold(strings.TrimSpace(meta.Storage.Provider), "s3") {
		return false
	}
	if !s.config.RecordingStorage.IsConfigured() {
		return false
	}
	location, err := presignRecordingStorageObject(s.config.RecordingStorage, meta, recordingID, filename, recordingStorageRedirectTTL)
	if err != nil || strings.TrimSpace(location) == "" {
		return false
	}
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
	return true
}

func (s *daemonServer) tryRedirectOffloadedRecording(w http.ResponseWriter, r *http.Request, recordingID, filename string, allowVideoFallback bool) bool {
	meta := ReadRecordingMeta(s.config.RecordingsDir, recordingID)
	if meta == nil || meta.Storage == nil || !strings.EqualFold(strings.TrimSpace(meta.Storage.Provider), "s3") {
		return false
	}
	if !recordingStorageHasFile(meta, filename) && !(allowVideoFallback && filename == RecordingVideoFile) {
		return false
	}
	return s.writeRecordingStorageRedirect(w, r, recordingID, meta, filename)
}

func (s *daemonServer) handleRecordings(w http.ResponseWriter, r *http.Request, method string, segments []string) bool {
	if len(segments) == 2 {
		if method != "GET" {
			writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
			return true
		}
		all := ListRecordings(s.config.RecordingsDir)
		activeIDs := map[string]bool{}
		if s.manager != nil {
			for _, sess := range s.manager.ListSessions() {
				if sess.Status != "stopped" && sess.Status != "ended" && sess.Status != "failed" {
					activeIDs[sess.ID] = true
				}
			}
		}
		completed := make([]RecordingMeta, 0, len(all))
		for _, rec := range all {
			if activeIDs[rec.ID] || activeIDs[rec.SessionID] {
				continue
			}
			completed = append(completed, rec)
		}
		writeJSONResponse(w, 200, map[string]any{"recordings": completed}, s.cors)
		return true
	}
	if len(segments) == 3 && segments[2] == "storage" {
		if method != "GET" {
			writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
			return true
		}
		writeJSONResponse(w, 200, GetRecordingStorageStats(s.config.RecordingsDir), s.cors)
		return true
	}
	if len(segments) == 3 && segments[2] == "prune-videos" {
		if method != "POST" {
			writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
			return true
		}
		body, apiErr := readJSONBody(r, maxJSONBodyBytes)
		if apiErr != nil {
			writeAPIError(w, apiErr, s.cors)
			return true
		}
		olderThanDays := 0
		if bodyMap, ok := body.(map[string]any); ok {
			if raw, exists := bodyMap["olderThanDays"]; exists {
				num, ok := raw.(float64)
				if !ok || !isFinite(num) || num < 0 {
					writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"olderThanDays" must be a non-negative number.`, nil), s.cors)
					return true
				}
				olderThanDays = int(math.Floor(num))
			}
		}
		prunedCount, freedBytes := PruneRecordingVideos(s.config.RecordingsDir, s.config.RecordingStorage, olderThanDays, 0)
		writeJSONResponse(w, 200, map[string]any{
			"ok":          true,
			"prunedCount": prunedCount,
			"freedBytes":  freedBytes,
		}, s.cors)
		return true
	}
	recordingID := segments[2]
	if !IsSafeRecordingID(recordingID) {
		writeAPIError(w, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", recordingID), nil), s.cors)
		return true
	}
	if len(segments) == 3 {
		if method == "GET" {
			meta := ReadRecordingMeta(s.config.RecordingsDir, recordingID)
			if meta == nil {
				writeAPIError(w, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", recordingID), nil), s.cors)
				return true
			}
			markers := ReadRecordingMarkersOffloaded(r.Context(), s.config.RecordingsDir, s.config.RecordingStorage, meta, recordingID)
			crashes := ReadRecordingCrashes(s.config.RecordingsDir, recordingID)
			vitals := ReadRecordingVitalsOffloaded(r.Context(), s.config.RecordingsDir, s.config.RecordingStorage, meta, recordingID)
			writeJSONResponse(w, 200, map[string]any{"recording": meta, "markers": markers, "crashes": crashes, "vitals": vitals}, s.cors)
			return true
		}
		if method == "DELETE" {
			meta := ReadRecordingMeta(s.config.RecordingsDir, recordingID)
			if !DeleteRecordingDirectory(s.config.RecordingsDir, recordingID) {
				writeAPIError(w, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", recordingID), nil), s.cors)
				return true
			}
			if meta != nil {
				deleteRecordingStorageObjects(s.config.RecordingsDir, s.config.RecordingStorage, meta, recordingID)
			}
			writeJSONResponse(w, 200, map[string]any{"ok": true}, s.cors)
			return true
		}
		writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
		return true
	}
	if len(segments) == 4 {
		switch segments[3] {
		case "video":
			if method == "DELETE" {
				freedBytes, found, err := DeleteRecordingVideo(s.config.RecordingsDir, s.config.RecordingStorage, recordingID, 0)
				if !found {
					writeAPIError(w, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", recordingID), nil), s.cors)
					return true
				}
				if err != nil {
					writeAPIError(w, NewApiError(500, "VIDEO_DELETE_FAILED", "Failed to delete recording video: "+err.Error(), nil), s.cors)
					return true
				}
				writeJSONResponse(w, 200, map[string]any{
					"ok":         true,
					"id":         recordingID,
					"freedBytes": freedBytes,
				}, s.cors)
				return true
			}
			if method != "GET" && method != "HEAD" {
				return false
			}
			s.serveRecordingVideo(w, r, recordingID, method)
			return true
		case "thumbnail", "thumb":
			if method != "GET" {
				return false
			}
			filePath := RecordingFilePath(s.config.RecordingsDir, recordingID, RecordingThumbFile)
			data, err := os.ReadFile(filePath)
			if err != nil {
				if s.tryRedirectOffloadedRecording(w, r, recordingID, RecordingThumbFile, false) {
					return true
				}
				writeAPIError(w, NewApiError(404, "RECORDING_THUMBNAIL_NOT_FOUND", "Recording thumbnail not found.", nil), s.cors)
				return true
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.WriteHeader(200)
			_, _ = w.Write(data)
			return true
		case "logs":
			if method != "GET" {
				return false
			}
			lines := []string{}
			filePath := RecordingFilePath(s.config.RecordingsDir, recordingID, RecordingLogsFile)
			if data, err := os.ReadFile(filePath); err == nil {
				for _, line := range strings.Split(string(data), "\n") {
					trimmed := strings.TrimRight(line, "\r")
					if strings.TrimSpace(trimmed) != "" {
						lines = append(lines, trimmed)
					}
				}
			} else if os.IsNotExist(err) && s.tryRedirectOffloadedRecording(w, r, recordingID, RecordingLogsFile, false) {
				return true
			}
			writeJSONResponse(w, 200, map[string]any{"recordingId": recordingID, "lines": lines, "count": len(lines)}, s.cors)
			return true
		case "markers":
			if method != "GET" {
				return false
			}
			filePath := RecordingFilePath(s.config.RecordingsDir, recordingID, RecordingMarkersFile)
			if _, err := os.Stat(filePath); err != nil && os.IsNotExist(err) && s.tryRedirectOffloadedRecording(w, r, recordingID, RecordingMarkersFile, false) {
				return true
			}
			markers := ReadRecordingMarkers(s.config.RecordingsDir, recordingID)
			writeJSONResponse(w, 200, map[string]any{"recordingId": recordingID, "markers": markers, "count": len(markers)}, s.cors)
			return true
		case "crashes":
			if method != "GET" {
				writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
				return true
			}
			if ReadRecordingMeta(s.config.RecordingsDir, recordingID) == nil {
				writeAPIError(w, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", recordingID), nil), s.cors)
				return true
			}
			crashes := ReadRecordingCrashes(s.config.RecordingsDir, recordingID)
			writeJSONResponse(w, 200, map[string]any{"recordingId": recordingID, "crashes": crashes, "count": len(crashes)}, s.cors)
			return true
		case "upload":
			if method != "POST" {
				writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
				return true
			}
			if !s.config.RecordingStorage.IsConfigured() {
				writeAPIError(w, NewApiError(400, "STORAGE_NOT_CONFIGURED", "Recording storage (S3 / R2) is not configured on this host.", nil), s.cors)
				return true
			}
			meta := ReadRecordingMeta(s.config.RecordingsDir, recordingID)
			if meta == nil {
				writeAPIError(w, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", recordingID), nil), s.cors)
				return true
			}
			if meta.StorageState == "uploading" {
				writeAPIError(w, NewApiError(409, "UPLOAD_IN_PROGRESS", "An upload is already in progress for this recording.", nil), s.cors)
				return true
			}
			enqueueRecordingUploadTask(s.config.RecordingsDir, s.config.RecordingStorage, recordingID)
			writeJSONResponse(w, 202, map[string]any{"ok": true, "id": recordingID, "storageState": "uploading"}, s.cors)
			return true
		case "share":
			if method != "POST" && method != "DELETE" {
				writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
				return true
			}
			if !s.config.CloudShareConfigured() {
				writeAPIError(w, NewApiError(400, "CLOUD_NOT_CONFIGURED", "Mote Cloud is not configured. Set cloudUrl and cloudToken (or MOTE_CLOUD_URL / MOTE_CLOUD_TOKEN).", nil), s.cors)
				return true
			}
			if method == "DELETE" {
				replayID := strings.TrimSpace(r.URL.Query().Get("replayId"))
				if apiErr := DeleteCloudReplay(r.Context(), s.config.CloudURL, s.config.CloudToken, replayID); apiErr != nil {
					writeAPIError(w, apiErr, s.cors)
					return true
				}
				writeJSONResponse(w, 200, map[string]any{"ok": true, "id": replayID}, s.cors)
				return true
			}
			meta := ReadRecordingMeta(s.config.RecordingsDir, recordingID)
			if meta == nil {
				writeAPIError(w, NewApiError(404, "RECORDING_NOT_FOUND", fmt.Sprintf("Recording %s not found.", recordingID), nil), s.cors)
				return true
			}
			var fromSec, toSec *float64
			rawBody, bodyErr := readJSONBody(r, maxJSONBodyBytes)
			if bodyErr != nil {
				writeAPIError(w, bodyErr, s.cors)
				return true
			}
			bodyMap, ok := rawBody.(map[string]any)
			if !ok {
				writeAPIError(w, NewApiError(400, "INVALID_REQUEST", "Request body must be a JSON object.", nil), s.cors)
				return true
			}
			if rawFrom, exists := bodyMap["fromSec"]; exists && rawFrom != nil {
				switch val := rawFrom.(type) {
				case float64:
					if !isFinite(val) {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"fromSec" must be a finite number.`, nil), s.cors)
						return true
					}
					fromSec = &val
				case string:
					if strings.HasPrefix(strings.TrimSpace(val), "@") {
						markers := ReadRecordingMarkersOffloaded(r.Context(), s.config.RecordingsDir, s.config.RecordingStorage, meta, recordingID)
						resolved, markErr := ResolveMarkTimestamp(markers, val)
						if markErr != nil {
							writeAPIError(w, markErr, s.cors)
							return true
						}
						fromSec = &resolved
					} else {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"fromSec" must be a finite number or @mark reference.`, nil), s.cors)
						return true
					}
				default:
					writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"fromSec" must be a finite number or @mark reference.`, nil), s.cors)
					return true
				}
			}
			if rawTo, exists := bodyMap["toSec"]; exists && rawTo != nil {
				switch val := rawTo.(type) {
				case float64:
					if !isFinite(val) {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"toSec" must be a finite number.`, nil), s.cors)
						return true
					}
					toSec = &val
				case string:
					if strings.HasPrefix(strings.TrimSpace(val), "@") {
						markers := ReadRecordingMarkersOffloaded(r.Context(), s.config.RecordingsDir, s.config.RecordingStorage, meta, recordingID)
						resolved, markErr := ResolveMarkTimestamp(markers, val)
						if markErr != nil {
							writeAPIError(w, markErr, s.cors)
							return true
						}
						toSec = &resolved
					} else {
						writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"toSec" must be a finite number or @mark reference.`, nil), s.cors)
						return true
					}
				default:
					writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"toSec" must be a finite number or @mark reference.`, nil), s.cors)
					return true
				}
			}
			shareOpts := ShareRecordingOptions{
				RecordingsDir: s.config.RecordingsDir,
				ArtifactsDir:  s.config.ArtifactsDir,
				CloudURL:      s.config.CloudURL,
				CloudToken:    s.config.CloudToken,
				ID:            recordingID,
				Meta:          meta,
				Storage:       s.config.RecordingStorage,
				FromSec:       fromSec,
				ToSec:         toSec,
			}
			if asyncFlag, ok := bodyMap["async"].(bool); ok && asyncFlag {
				job := createShareJob(recordingID)
				go func() {
					updateShareJob(job.JobID, "running", "trimming_and_uploading", nil, "")
					result, apiErr := ShareRecordingToCloud(context.Background(), shareOpts)
					if apiErr != nil {
						updateShareJob(job.JobID, "error", "error", nil, apiErr.Message)
						return
					}
					updateShareJob(job.JobID, "done", "done", result, "")
				}()
				writeJSONResponse(w, 202, map[string]any{
					"ok":          true,
					"jobId":       job.JobID,
					"recordingId": recordingID,
					"status":      "running",
					"stage":       "queued",
				}, s.cors)
				return true
			}
			result, apiErr := ShareRecordingToCloud(r.Context(), shareOpts)
			if apiErr != nil {
				writeAPIError(w, apiErr, s.cors)
				return true
			}
			writeJSONResponse(w, 200, result, s.cors)
			return true
		}
	}
	if len(segments) == 6 && segments[3] == "share" && segments[4] == "jobs" {
		if method != "GET" {
			writeAPIError(w, NewApiError(405, "METHOD_NOT_ALLOWED", "Method not allowed.", nil), s.cors)
			return true
		}
		jobID := segments[5]
		job := getShareJob(recordingID, jobID)
		if job == nil {
			writeAPIError(w, NewApiError(404, "SHARE_JOB_NOT_FOUND", fmt.Sprintf("Share job %s not found.", jobID), nil), s.cors)
			return true
		}
		writeJSONResponse(w, 200, job, s.cors)
		return true
	}
	return false
}

var rangeHeaderRegex = regexp.MustCompile(`^bytes=(\d*)-(\d*)$`)

func (s *daemonServer) serveRecordingVideo(w http.ResponseWriter, r *http.Request, recordingID, method string) {
	res, ok := ParseRecordingVideoRes(r.URL.Query().Get("res"))
	if !ok {
		writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"res" must be one of "540p", "720p", "1080p", "original", or empty.`, nil), s.cors)
		return
	}
	if res != ResolutionOriginal {
		dir := RecordingDirFor(s.config.RecordingsDir, recordingID)
		cachedPath := filepath.Join(dir, RecordingTranscodedVideoFile(res))
		if info, statErr := os.Stat(cachedPath); statErr == nil && info.Mode().IsRegular() {
			s.serveCachedRecordingVideo(w, r, cachedPath)
			return
		}
		sourcePath := filepath.Join(dir, RecordingVideoFile)
		if info, statErr := os.Stat(sourcePath); statErr != nil || !info.Mode().IsRegular() {
			meta := ReadRecordingMeta(s.config.RecordingsDir, recordingID)
			if meta != nil && meta.Storage != nil && strings.EqualFold(strings.TrimSpace(meta.Storage.Provider), "s3") {
				target := RecordingVideoFile
				if recordingStorageHasFile(meta, RecordingTranscodedVideoFile(res)) {
					target = RecordingTranscodedVideoFile(res)
				}
				if s.writeRecordingStorageRedirect(w, r, recordingID, meta, target) {
					return
				}
			}
			writeAPIError(w, NewApiError(404, "RECORDING_VIDEO_NOT_FOUND", "Recording video not found.", nil), s.cors)
			return
		}
		resolvedPath, apiErr := s.ensureTranscodedRecordingVideo(recordingID, res)
		if apiErr != nil {
			writeAPIError(w, apiErr, s.cors)
			return
		}
		s.serveCachedRecordingVideo(w, r, resolvedPath)
		return
	}
	filePath := RecordingFilePath(s.config.RecordingsDir, recordingID, RecordingVideoFile)
	info, err := os.Stat(filePath)
	if err != nil || !info.Mode().IsRegular() {
		if s.tryRedirectOffloadedRecording(w, r, recordingID, RecordingVideoFile, true) {
			return
		}
		writeAPIError(w, NewApiError(404, "RECORDING_VIDEO_NOT_FOUND", "Recording video not found.", nil), s.cors)
		return
	}
	totalSize := info.Size()
	baseHeaders := func() {
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Cache-Control", "private, max-age=3600")
	}
	rangeHeader := strings.TrimSpace(r.Header.Get("Range"))
	start := int64(0)
	end := totalSize - 1
	if end < 0 {
		end = 0
	}
	partial := false
	if rangeHeader != "" {
		match := rangeHeaderRegex.FindStringSubmatch(rangeHeader)
		valid := true
		if match == nil || (match[1] == "" && match[2] == "") {
			valid = false
		} else if match[1] == "" {
			suffix, convErr := strconv.ParseInt(match[2], 10, 64)
			if convErr != nil || suffix <= 0 || totalSize == 0 {
				valid = false
			} else {
				start = totalSize - suffix
				if start < 0 {
					start = 0
				}
				end = totalSize - 1
				partial = true
			}
		} else {
			requestedStart, err1 := strconv.ParseInt(match[1], 10, 64)
			requestedEnd := totalSize - 1
			var err2 error
			if match[2] != "" {
				requestedEnd, err2 = strconv.ParseInt(match[2], 10, 64)
			}
			if err1 != nil || err2 != nil || requestedStart < 0 || requestedStart >= totalSize ||
				requestedEnd < requestedStart {
				valid = false
			} else {
				start = requestedStart
				end = requestedEnd
				if end > totalSize-1 {
					end = totalSize - 1
				}
				partial = true
			}
		}
		if !valid {
			baseHeaders()
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", totalSize))
			w.WriteHeader(416)
			return
		}
	}
	var contentLength int64
	if totalSize == 0 {
		contentLength = 0
	} else {
		contentLength = end - start + 1
	}
	baseHeaders()
	if partial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
		w.Header().Set("Content-Length", strconv.FormatInt(contentLength, 10))
		w.WriteHeader(206)
	} else {
		w.Header().Set("Content-Length", strconv.FormatInt(contentLength, 10))
		w.WriteHeader(200)
	}
	if method == "HEAD" || totalSize == 0 {
		return
	}
	file, err := os.Open(filePath)
	if err != nil {
		return
	}
	defer file.Close()
	if start > 0 {
		_, _ = file.Seek(start, io.SeekStart)
	}
	_, _ = io.CopyN(w, file, contentLength)
}

func (s *daemonServer) ensureTranscodedRecordingVideo(recordingID string, res RecordingResolution) (string, *ApiError) {
	dir := RecordingDirFor(s.config.RecordingsDir, recordingID)
	cachedPath := filepath.Join(dir, RecordingTranscodedVideoFile(res))
	sourcePath := filepath.Join(dir, RecordingVideoFile)
	if info, err := os.Stat(cachedPath); err == nil && info.Mode().IsRegular() {
		return cachedPath, nil
	}
	if info, err := os.Stat(sourcePath); err != nil || !info.Mode().IsRegular() {
		return "", NewApiError(404, "RECORDING_VIDEO_NOT_FOUND", "Recording video not found.", nil)
	}
	key := recordingID + "\x00" + string(res)
	s.transcodeMu.Lock()
	if s.videoTranscodes == nil {
		s.videoTranscodes = map[string]*videoTranscodeFlight{}
	}
	if flight, exists := s.videoTranscodes[key]; exists {
		s.transcodeMu.Unlock()
		<-flight.done
		if flight.err != nil {
			return "", flight.err
		}
		return cachedPath, nil
	}
	if info, err := os.Stat(cachedPath); err == nil && info.Mode().IsRegular() {
		s.transcodeMu.Unlock()
		return cachedPath, nil
	}
	flight := &videoTranscodeFlight{done: make(chan struct{})}
	s.videoTranscodes[key] = flight
	s.transcodeMu.Unlock()

	apiErr := transcodeRecordingVideo(sourcePath, cachedPath, res)
	s.transcodeMu.Lock()
	flight.err = apiErr
	close(flight.done)
	delete(s.videoTranscodes, key)
	s.transcodeMu.Unlock()
	if apiErr != nil {
		return "", apiErr
	}
	return cachedPath, nil
}

func (s *daemonServer) serveCachedRecordingVideo(w http.ResponseWriter, r *http.Request, filePath string) {
	file, err := os.Open(filePath)
	if err != nil {
		writeAPIError(w, NewApiError(404, "RECORDING_VIDEO_NOT_FOUND", "Recording video not found.", nil), s.cors)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeAPIError(w, NewApiError(404, "RECORDING_VIDEO_NOT_FOUND", "Recording video not found.", nil), s.cors)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, filepath.Base(filePath), info.ModTime(), file)
}

func (s *daemonServer) handleInstall(w http.ResponseWriter, r *http.Request, sessionID string) {
	session, err := s.manager.GetSession(sessionID)
	if err != nil {
		writeAPIError(w, err, s.cors)
		return
	}
	if session.Status != "running" && session.Status != "idle" {
		writeAPIError(w, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", sessionID, session.Status), nil), s.cors)
		return
	}
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	rawFilenameHeader := r.Header.Get("X-Filename")
	isBinaryUpload := strings.Contains(contentType, "application/octet-stream") ||
		strings.Contains(contentType, "application/zip") ||
		strings.Contains(contentType, "application/gzip") ||
		strings.Contains(contentType, "application/x-gzip") ||
		strings.Contains(contentType, "application/vnd.android.package-archive") ||
		(strings.TrimSpace(rawFilenameHeader) != "" && !strings.Contains(contentType, "application/json"))
	if isBinaryUpload {
		rawFilename := strings.TrimSpace(rawFilenameHeader)
		if rawFilename == "" {
			rawFilename = r.URL.Query().Get("filename")
		}
		filename := SanitizeFilename(rawFilename, session.Platform)
		launchParam := strings.ToLower(r.URL.Query().Get("launch"))
		launch := launchParam == "true" || launchParam == "1"
		hotReloadParam := strings.ToLower(r.URL.Query().Get("hotReload"))
		hotReload := hotReloadParam == "true" || hotReloadParam == "1"
		deltaParam := strings.ToLower(r.URL.Query().Get("delta"))
		delta := deltaParam == "true" || deltaParam == "1"
		var grantPtr *bool
		grantParam := strings.ToLower(r.URL.Query().Get("grantPermissions"))
		if grantParam == "false" || grantParam == "0" {
			value := false
			grantPtr = &value
		} else if grantParam == "true" || grantParam == "1" {
			value := true
			grantPtr = &value
		}
		uploadDir, dirErr := os.MkdirTemp("", "mote-upload-")
		if dirErr != nil {
			writeAPIError(w, NewApiError(500, "INTERNAL_ERROR", dirErr.Error(), nil), s.cors)
			return
		}
		cleanupUpload := true
		defer func() {
			if cleanupUpload {
				_ = os.RemoveAll(uploadDir)
			}
		}()
		destPath := filepath.Join(uploadDir, filename)
		bytesRead, readErr := readBinaryBodyToFile(r, destPath, MaxAppArtifactBytes)
		if readErr != nil {
			writeAPIError(w, readErr, s.cors)
			return
		}
		if bytesRead == 0 {
			writeAPIError(w, NewApiError(400, "EMPTY_ARTIFACT", "Uploaded app artifact is empty.", nil), s.cors)
			return
		}
		request := InstallAppRequest{
			FilePath:         destPath,
			Filename:         filename,
			Launch:           launch,
			GrantPermissions: grantPtr,
			HotReload:        hotReload,
			Delta:            delta,
		}
		asyncParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("async")))
		if asyncParam == "true" || asyncParam == "1" {
			status, startErr := s.manager.StartInstallJob(sessionID, request, uploadDir)
			if startErr != nil {
				writeAPIError(w, startErr, s.cors)
				return
			}
			cleanupUpload = false
			writeJSONResponse(w, 202, status, s.cors)
			return
		}
		result, installErr := s.manager.InstallApp(sessionID, request)
		if installErr != nil {
			writeAPIError(w, installErr, s.cors)
			return
		}
		writeJSONResponse(w, 200, result, s.cors)
		return
	}
	body, apiErr := readJSONBody(r, maxJSONBodyBytes)
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	bodyMap, ok := body.(map[string]any)
	if !ok {
		writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `Request body must be a JSON object with a "url" field or a binary upload.`, nil), s.cors)
		return
	}
	urlValue, ok := bodyMap["url"].(string)
	if !ok || strings.TrimSpace(urlValue) == "" {
		writeAPIError(w, NewApiError(400, "INVALID_URL", `"url" must be a non-empty string.`, nil), s.cors)
		return
	}
	urlValue = strings.TrimSpace(urlValue)
	if _, err := validateHTTPURL(urlValue); err != nil {
		writeAPIError(w, NewApiError(400, "INVALID_URL", "Install URL must be a valid HTTP or HTTPS URL.", nil), s.cors)
		return
	}
	async := false
	asyncParam := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("async")))
	if asyncParam == "true" || asyncParam == "1" {
		async = true
	}
	if rawAsync, exists := bodyMap["async"]; exists && rawAsync != nil {
		value, ok := rawAsync.(bool)
		if !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"async" must be a boolean when provided.`, nil), s.cors)
			return
		}
		if value {
			async = true
		}
	}
	launch := false
	if rawLaunch, exists := bodyMap["launch"]; exists && rawLaunch != nil {
		value, ok := rawLaunch.(bool)
		if !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"launch" must be a boolean when provided.`, nil), s.cors)
			return
		}
		launch = value
	}
	var grantPtr *bool
	if rawGrant, exists := bodyMap["grantPermissions"]; exists && rawGrant != nil {
		value, ok := rawGrant.(bool)
		if !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"grantPermissions" must be a boolean when provided.`, nil), s.cors)
			return
		}
		grantPtr = &value
	}
	request := InstallAppRequest{
		URL:              urlValue,
		Launch:           launch,
		GrantPermissions: grantPtr,
	}
	if rawInfo, exists := bodyMap["buildInfo"]; exists && rawInfo != nil {
		encoded, _ := json.Marshal(rawInfo)
		var info AppBuildInfo
		if json.Unmarshal(encoded, &info) != nil {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"buildInfo" must be an object when provided.`, nil), s.cors)
			return
		}
		request.BuildInfo = &info
	}
	if async {
		status, startErr := s.manager.StartInstallJob(sessionID, request, "")
		if startErr != nil {
			writeAPIError(w, startErr, s.cors)
			return
		}
		writeJSONResponse(w, 202, status, s.cors)
		return
	}
	result, installErr := s.manager.InstallApp(sessionID, request)
	if installErr != nil {
		writeAPIError(w, installErr, s.cors)
		return
	}
	writeJSONResponse(w, 200, result, s.cors)
}

func (s *daemonServer) handleInstallJob(w http.ResponseWriter, r *http.Request, sessionID, jobID string) {
	status, apiErr := s.manager.GetInstallJob(sessionID, jobID)
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	writeJSONResponse(w, 200, status, s.cors)
}

func (s *daemonServer) handleEnsure(w http.ResponseWriter, r *http.Request, method string, segments []string) {
	sessionID := segments[2]
	body, apiErr := readJSONBody(r, maxJSONBodyBytes)
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	bodyMap, ok := body.(map[string]any)
	if !ok {
		writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `Request body must be a JSON object with a "url" and/or "app" field.`, nil), s.cors)
		return
	}
	if rawURL, exists := bodyMap["url"]; exists && rawURL != nil {
		if _, ok := rawURL.(string); !ok {
			writeAPIError(w, NewApiError(400, "INVALID_URL", `"url" must be a string when provided.`, nil), s.cors)
			return
		}
	}
	launch := false
	if rawLaunch, exists := bodyMap["launch"]; exists && rawLaunch != nil {
		value, ok := rawLaunch.(bool)
		if !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"launch" must be a boolean when provided.`, nil), s.cors)
			return
		}
		launch = value
	}
	var grantPtr *bool
	if rawGrant, exists := bodyMap["grantPermissions"]; exists && rawGrant != nil {
		value, ok := rawGrant.(bool)
		if !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"grantPermissions" must be a boolean when provided.`, nil), s.cors)
			return
		}
		grantPtr = &value
	}
	var autoDismissPtr *bool
	if rawAuto, exists := bodyMap["autoDismissAlerts"]; exists && rawAuto != nil {
		value, ok := rawAuto.(bool)
		if !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"autoDismissAlerts" must be a boolean when provided.`, nil), s.cors)
			return
		}
		autoDismissPtr = &value
	}
	var appCandidate any
	for _, key := range []string{"app", "bundleId", "packageId", "appId"} {
		if value, exists := bodyMap[key]; exists && value != nil {
			appCandidate = value
			break
		}
	}
	if appCandidate != nil {
		if _, ok := appCandidate.(string); !ok {
			writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `"app" must be a non-empty string when provided.`, nil), s.cors)
			return
		}
	}
	urlValue := ""
	if rawURL, ok := bodyMap["url"].(string); ok {
		urlValue = strings.TrimSpace(rawURL)
	}
	app := ""
	if rawApp, ok := appCandidate.(string); ok {
		app = strings.TrimSpace(rawApp)
	}
	if urlValue == "" && app == "" {
		writeAPIError(w, NewApiError(400, "INVALID_REQUEST", `Provide a non-empty "url" and/or "app" to ensure.`, nil), s.cors)
		return
	}
	response := map[string]any{"ok": true}
	if urlValue != "" {
		launchInstall := false
		if app == "" {
			launchInstall = launch
		}
		installResult, installErr := s.manager.InstallApp(sessionID, InstallAppRequest{
			URL:              urlValue,
			Launch:           launchInstall,
			GrantPermissions: grantPtr,
		})
		if installErr != nil {
			writeAPIError(w, installErr, s.cors)
			return
		}
		response["ok"] = true
		if installResult.BundleID != "" {
			response["bundleId"] = installResult.BundleID
		}
	}
	if app != "" {
		openBody := map[string]any{"app": app}
		if autoDismissPtr != nil {
			openBody["autoDismissAlerts"] = *autoDismissPtr
		}
		openResult, openErr := s.executeOpenAction(sessionID, openBody)
		if openErr != nil {
			writeAPIError(w, openErr, s.cors)
			return
		}
		for k, v := range openResult {
			response[k] = v
		}
	}
	writeJSONResponse(w, 200, response, s.cors)
}

func (s *daemonServer) streamMJPEG(w http.ResponseWriter, r *http.Request, sessionID string) {
	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate, private")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	stopCh := make(chan struct{})
	s.streamsMu.Lock()
	s.streams[stopCh] = true
	s.streamsMu.Unlock()
	defer func() {
		s.streamsMu.Lock()
		delete(s.streams, stopCh)
		s.streamsMu.Unlock()
	}()
	interval := s.config.StreamIntervalMs
	if interval <= 0 {
		interval = 500
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-stopCh:
			return
		default:
		}
		png, apiErr := s.manager.CaptureFrame(sessionID)
		if apiErr != nil {
			if apiErr.Code == "SESSION_NOT_FOUND" || apiErr.Code == "SESSION_NOT_RUNNING" {
				return
			}
		} else if len(png) > 0 {
			if _, err := fmt.Fprintf(w, "--frame\r\nContent-Type: image/png\r\nContent-Length: %d\r\n\r\n", len(png)); err != nil {
				return
			}
			if _, err := w.Write(png); err != nil {
				return
			}
			if _, err := w.Write([]byte("\r\n")); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		timer := time.NewTimer(time.Duration(interval) * time.Millisecond)
		select {
		case <-r.Context().Done():
			timer.Stop()
			return
		case <-stopCh:
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// ---------------------------------------------------------------------------
// WebSocket upgrade handling

func (s *daemonServer) handleWS(w http.ResponseWriter, r *http.Request, method string, segments []string) {
	if len(segments) == 2 && segments[1] == "ws" {
		s.handleEventWS(w, r)
		return
	}
	if len(segments) == 3 && segments[1] == "ws" && segments[2] == "rpc" {
		s.handleRPCWS(w, r)
		return
	}
	var sessionID, kind string
	if len(segments) == 4 && segments[1] == "sessions" {
		sessionID = segments[2]
		kind = segments[3]
	} else if len(segments) == 5 && segments[1] == "sessions" && segments[3] == "ws" {
		sessionID = segments[2]
		kind = segments[4]
	} else if len(segments) == 5 && segments[1] == "sessions" && segments[3] == "hot-reload" && segments[4] == "ws" {
		sessionID = segments[2]
		kind = "hot-reload"
	}
	if sessionID != "" && kind == "hot-reload" {
		s.handleHotReloadWS(w, r, sessionID)
		return
	}
	if sessionID != "" && kind == "forward" {
		s.handleForwardWS(w, r, sessionID)
		return
	}
	if sessionID != "" && (kind == "video" || kind == "input" || kind == "logs" || kind == "activity") {
		s.handleSessionWS(w, r, sessionID, kind)
		return
	}
	writeAPIError(w, NewApiError(404, "NOT_FOUND", "WebSocket route not found.", nil), s.cors)
}

func (s *daemonServer) upgradeAndClient(w http.ResponseWriter, r *http.Request) (*wsConn, *wsClient, bool) {
	conn, err := upgradeWebSocket(w, r)
	if err != nil {
		if !strings.Contains(err.Error(), "hijack") {
			// Response may not be writable after a failed hijack attempt.
		}
		return nil, nil, false
	}
	client := newWSClient(conn)
	s.trackWSClient(client)
	return conn, client, true
}

func (s *daemonServer) handleEventWS(w http.ResponseWriter, r *http.Request) {
	conn, client, ok := s.upgradeAndClient(w, r)
	if !ok {
		return
	}
	_ = conn
	defer func() {
		client.Close(1000, "")
		s.untrackWSClient(client)
	}()
	unsub := s.hub.Subscribe(func(message HostEvent) {
		payload, err := marshalJSON(message)
		if err == nil {
			client.SendText(string(payload))
		}
	})
	defer unsub()
	for {
		_, _, err := conn.readMessage()
		if err != nil {
			return
		}
	}
}

func (s *daemonServer) handleSessionWS(w http.ResponseWriter, r *http.Request, sessionID, kind string) {
	session, apiErr := s.manager.GetSession(sessionID)
	if apiErr != nil {
		writeAPIError(w, apiErr, s.cors)
		return
	}
	if kind != "activity" && session.Status != "running" && session.Status != "idle" {
		writeAPIError(w, NewApiError(409, "SESSION_NOT_RUNNING", fmt.Sprintf("Session %s is %s, not running.", sessionID, session.Status), nil), s.cors)
		return
	}
	conn, client, ok := s.upgradeAndClient(w, r)
	if !ok {
		return
	}
	defer func() {
		client.Close(1000, "")
		s.untrackWSClient(client)
	}()
	switch kind {
	case "video":
		target := withViewerIdentity(videoTargetForSession(session), r)
		s.videoHub.AddClient(target, client)
		for {
			opcode, payload, err := conn.readMessage()
			if err != nil {
				return
			}
			if opcode != wsOpcodeText {
				continue
			}
			if t, ok := ParseVideoPing(payload); ok {
				data, _ := marshalJSON(VideoPongMessage{Type: "pong", T: t})
				client.SendText(string(data))
				continue
			}
			if ParseVideoKeyframeRequest(payload) {
				s.videoHub.RequestKeyframe(target.SessionID)
				continue
			}
			if quality, ok := ParseVideoQualityRequest(payload); ok {
				s.videoHub.SetQuality(target.SessionID, quality)
				continue
			}
			if inputMsg, ok := ParseWsInputMessage(payload); ok {
				s.wsInputHandler(target, *inputMsg)
			}
		}
	case "input":
		target := withViewerIdentity(videoInputTargetForSession(session), r)
		for {
			opcode, payload, err := conn.readMessage()
			if err != nil {
				return
			}
			if opcode != wsOpcodeText {
				continue
			}
			if t, ok := ParseVideoPing(payload); ok {
				data, _ := marshalJSON(VideoPongMessage{Type: "pong", T: t})
				client.SendText(string(data))
				continue
			}
			if ParseVideoKeyframeRequest(payload) {
				s.videoHub.RequestKeyframe(target.SessionID)
				continue
			}
			if quality, ok := ParseVideoQualityRequest(payload); ok {
				s.videoHub.SetQuality(target.SessionID, quality)
				continue
			}
			if inputMsg, ok := ParseWsInputMessage(payload); ok {
				s.wsInputHandler(target, *inputMsg)
			}
		}
	case "logs":
		target := LogSessionTarget{SessionID: session.ID, Platform: session.Platform}
		if session.Platform == "ios" {
			target.UDID = session.Device.UDID
		} else {
			target.Serial = session.Device.UDID
		}
		s.logHub.AddClient(target, client)
		for {
			_, _, err := conn.readMessage()
			if err != nil {
				return
			}
		}
	case "activity":
		unsub := s.hub.Subscribe(func(message HostEvent) {
			if message.Type == "activity" && message.Entry != nil && message.Entry.SessionID == sessionID {
				payload, err := marshalJSON(message)
				if err == nil {
					client.SendText(string(payload))
				}
			}
		})
		defer unsub()
		for {
			_, _, err := conn.readMessage()
			if err != nil {
				return
			}
		}
	}
}

// ---------------------------------------------------------------------------
// /api/ws/rpc

func (s *daemonServer) handleRPCWS(w http.ResponseWriter, r *http.Request) {
	conn, client, ok := s.upgradeAndClient(w, r)
	if !ok {
		return
	}
	defer func() {
		client.Close(1000, "")
		s.untrackWSClient(client)
	}()
	for {
		opcode, payload, err := conn.readMessage()
		if err != nil {
			return
		}
		if opcode == wsOpcodeBinary {
			s.sendRPCError(client, nil, 400, "INVALID_REQUEST", "RPC messages must be JSON text frames.", 0)
			continue
		}
		message := append([]byte{}, payload...)
		go s.handleRPCMessage(client, message)
	}
}

func (s *daemonServer) sendRPCReply(client *wsClient, reply map[string]any) {
	data, err := marshalJSON(reply)
	if err != nil {
		return
	}
	client.SendText(string(data))
}

func (s *daemonServer) sendRPCError(client *wsClient, id any, status int, code, message string, elapsedMs int64) {
	s.sendRPCReply(client, map[string]any{
		"id":          id,
		"status":      status,
		"body":        map[string]any{"error": message, "code": code},
		"contentType": "application/json; charset=utf-8",
		"elapsedMs":   elapsedMs,
	})
}

type internalDispatchResult struct {
	Status      int
	Headers     http.Header
	Body        []byte
	ContentType string
}

func (s *daemonServer) dispatchInternalAPI(method, rawPath string, body any, hasBody bool) (*internalDispatchResult, *ApiError) {
	requestURL, err := url.Parse(rawPath)
	if err != nil {
		return nil, NewApiError(400, "INVALID_URL", "Invalid RPC path.", nil)
	}
	base := "http://localhost"
	if requestURL.Scheme == "http" || requestURL.Scheme == "https" {
		// Disallow absolute URLs: RPC paths must be /api/...
	}
	pathname := requestURL.Path
	if pathname != "/api" && !strings.HasPrefix(pathname, "/api/") {
		return nil, NewApiError(400, "INVALID_PATH", `RPC path must start with "/api/".`, nil)
	}
	segments := splitPathSegments(requestURL.EscapedPath())
	if len(segments) == 4 && segments[0] == "api" && segments[1] == "sessions" && segments[3] == "stream" {
		return nil, NewApiError(400, "STREAMING_UNSUPPORTED", "Streaming endpoints are not supported over WebSocket RPC.", nil)
	}
	var bodyReader io.Reader
	if hasBody {
		payload, marshalErr := marshalJSON(body)
		if marshalErr != nil {
			return nil, NewApiError(400, "INVALID_JSON", marshalErr.Error(), nil)
		}
		bodyReader = bytes.NewReader(payload)
	}
	target := base + pathname
	if requestURL.RawQuery != "" {
		target += "?" + requestURL.RawQuery
	}
	req := httptest.NewRequest(method, target, bodyReader)
	req.Header.Set("Accept", "application/json")
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	s.handleAPI(recorder, req, method, segments)
	status := recorder.Code
	if status == 0 {
		status = 200
	}
	result := &internalDispatchResult{
		Status:      status,
		Headers:     recorder.Header().Clone(),
		Body:        recorder.Body.Bytes(),
		ContentType: recorder.Header().Get("Content-Type"),
	}
	return result, nil
}

func (s *daemonServer) handleRPCMessage(client *wsClient, rawText []byte) {
	startedAt := time.Now()
	elapsed := func() int64 { return time.Since(startedAt).Milliseconds() }
	var parsed any
	if err := json.Unmarshal(rawText, &parsed); err != nil {
		s.sendRPCError(client, nil, 400, "INVALID_JSON", "RPC message must be valid JSON.", elapsed())
		return
	}
	message, ok := parsed.(map[string]any)
	if !ok {
		s.sendRPCError(client, nil, 400, "INVALID_REQUEST", "RPC message must be a JSON object.", elapsed())
		return
	}
	var id any
	switch v := message["id"].(type) {
	case string:
		id = v
	case float64:
		if isFinite(v) {
			id = v
		}
	}
	if id == nil {
		s.sendRPCError(client, nil, 400, "INVALID_REQUEST", `RPC message requires a string or number "id".`, elapsed())
		return
	}
	methodString, _ := message["method"].(string)
	method := strings.ToUpper(methodString)
	switch method {
	case "GET", "POST", "DELETE", "PATCH", "PUT", "HEAD":
	default:
		s.sendRPCError(client, id, 400, "INVALID_METHOD", `RPC "method" must be one of GET, POST, DELETE, PATCH, PUT, or HEAD.`, elapsed())
		return
	}
	pathString, _ := message["path"].(string)
	if strings.TrimSpace(pathString) == "" {
		s.sendRPCError(client, id, 400, "INVALID_REQUEST", `RPC message requires a non-empty "path".`, elapsed())
		return
	}
	body, hasBody := message["body"]
	result, apiErr := s.dispatchInternalAPI(method, pathString, body, hasBody)
	if apiErr != nil {
		s.sendRPCError(client, id, apiErr.Status, apiErr.Code, apiErr.Message, elapsed())
		return
	}
	reply := map[string]any{
		"id":        id,
		"status":    result.Status,
		"elapsedMs": elapsed(),
	}
	replyBody := any(nil)
	encoding := ""
	if strings.Contains(strings.ToLower(result.ContentType), "json") {
		if len(result.Body) > 0 {
			var decoded any
			if err := json.Unmarshal(result.Body, &decoded); err == nil {
				replyBody = decoded
			} else {
				replyBody = base64.StdEncoding.EncodeToString(result.Body)
				encoding = "base64"
			}
		}
	} else if len(result.Body) > 0 {
		replyBody = base64.StdEncoding.EncodeToString(result.Body)
		encoding = "base64"
	}
	reply["body"] = replyBody
	if result.ContentType != "" {
		reply["contentType"] = result.ContentType
	}
	if encoding != "" {
		reply["encoding"] = encoding
	}
	s.sendRPCReply(client, reply)
}

// withViewerIdentity tags a viewer socket with its ?clientId= and ?clientLabel= (trimmed, max 40 runes).
func withViewerIdentity(target VideoSessionTarget, r *http.Request) VideoSessionTarget {
	clip := func(v string) string {
		v = strings.TrimSpace(v)
		if runes := []rune(v); len(runes) > 40 {
			v = string(runes[:40])
		}
		return v
	}
	q := r.URL.Query()
	target.ClientID = clip(q.Get("clientId"))
	target.ClientLabel = clip(q.Get("clientLabel"))
	return target
}
