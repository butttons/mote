package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/butttons/mote/apps/cli/internal/client"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/butttons/mote/apps/cli/internal/daemon"
)

func runDaemon(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	daemon.SanitizeDeveloperDir(os.Getenv, os.Unsetenv, stderr)
	port := 6080
	if rawPort, ok := args.stringFlag("port"); ok {
		parsed, err := strconv.Atoi(strings.TrimSpace(rawPort))
		if err != nil || parsed < 0 || parsed > 65535 {
			return fail(stderr, "--port must be an integer between 0 and 65535.")
		}
		port = parsed
	} else if envPort := strings.TrimSpace(getenv("MOTE_PORT")); envPort != "" {
		if parsed, err := strconv.Atoi(envPort); err == nil && parsed >= 0 && parsed <= 65535 {
			port = parsed
		}
	}
	host := "127.0.0.1"
	if rawHost, ok := args.stringFlag("host"); ok {
		host = strings.TrimSpace(rawHost)
		if host == "" {
			return fail(stderr, "--host must be a non-empty host or IP address.")
		}
	} else if envHost := strings.TrimSpace(getenv("MOTE_HOST")); envHost != "" {
		host = envHost
	}
	config := daemon.LoadConfig(getenv)
	config.Port = port
	config.Host = host
	daemon.ApplyPersistedHostSettings(config)

	if rawToken, ok := args.stringFlag("token"); ok {
		config.AuthToken = strings.TrimSpace(rawToken)
	} else if envToken := strings.TrimSpace(getenv("MOTE_AUTH_TOKEN")); envToken != "" {
		config.AuthToken = envToken
	} else {
		token := daemon.ReadAuthToken(config.ConfigDir)
		if token == "" {
			ensured, tokenPath, created, err := daemon.EnsureAuthToken(config.ConfigDir)
			if err != nil {
				return fail(stderr, "failed to load auth token: %v", err)
			}
			token = ensured
			if created {
				fmt.Fprintf(stderr, "[mote] generated auth token at %s\n", tokenPath)
			}
		}
		config.AuthToken = token
	}

	runner := daemon.NewExecCommandRunner()
	driver := daemon.NewDeviceDriver(config, runner)
	hub := daemon.NewEventHub()
	var manager *daemon.SessionManager
	warmPool := daemon.NewWarmPoolManager(config, driver, hub, func() int {
		if manager == nil {
			return 0
		}
		return manager.ActiveSessionCount()
	})
	manager = daemon.NewSessionManager(daemon.SessionManagerOptions{
		Config:   config,
		Driver:   driver,
		Hub:      hub,
		WarmPool: warmPool,
	})

	stopLoops := make(chan struct{})
	runCleanup := func() {
		daemon.CleanupExpiredRecordings(daemon.CleanupRecordingsOptions{
			ArtifactsDir:     config.ArtifactsDir,
			RecordingsDir:    config.RecordingsDir,
			RetentionDays:    config.RecordingRetentionDays,
			RecordingStorage: config.RecordingStorage,
		})
		if config.BuildCacheDir != "" {
			maxBytes := config.BuildCacheMaxBytes
			if maxBytes <= 0 {
				maxBytes = int64(daemon.DefaultBuildCacheMaxGB) * daemon.BytesPerGB
			}
			daemon.PruneBuildCache(config.BuildCacheDir, maxBytes, daemon.DefaultBuildCacheMaxAge)
		}
		manager.ReapOrphanedClones(context.Background())
	}
	runCleanup()
	reaperInterval := config.IdleReaperIntervalMs
	if reaperInterval <= 0 {
		reaperInterval = 5000
	}
	go func() {
		ticker := time.NewTicker(time.Duration(reaperInterval) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopLoops:
				return
			case <-ticker.C:
				manager.ReapIdle(0)
			}
		}
	}()
	cleanupInterval := config.RecordingCleanupIntervalMs
	if cleanupInterval <= 0 {
		cleanupInterval = 60 * 60 * 1000
	}
	go func() {
		ticker := time.NewTicker(time.Duration(cleanupInterval) * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopLoops:
				return
			case <-ticker.C:
				runCleanup()
			}
		}
	}()
	if config.WarmPoolSize > 0 {
		warmPool.Start()
	}

	server, err := daemon.StartDaemonServer(daemon.ServerOptions{
		Config:  config,
		Manager: manager,
		Hub:     hub,
		Runner:  runner,
	})
	if err != nil {
		close(stopLoops)
		return fail(stderr, "failed to start daemon: %v", err)
	}
	fmt.Fprintf(stdout, "[mote] daemon listening on %s (max %d sessions)\n", server.URL, config.MaxSessions)
	viewerPort := strconv.Itoa(config.Port)
	if parsed, parseErr := client.ParseURL(server.URL); parseErr == nil && parsed.Port() != "" {
		viewerPort = parsed.Port()
	}
	fmt.Fprintf(stdout, "[mote] viewer: http://localhost:%s/app (local access skips the token)\n", viewerPort)
	fmt.Fprintln(stdout, "[mote] next:   mote lease --platform ios --name demo   ·   mote mcp")

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)
	sig := <-signals
	fmt.Fprintf(stdout, "[mote] %s received, shutting down...\n", sig.String())
	close(stopLoops)
	_ = server.Close()
	if config.WarmPoolSize > 0 {
		warmPool.Shutdown()
	}
	manager.StopAll()
	return 0
}

func runAttach(args ParsedArgs, getenv func(string) string, stdout, stderr io.Writer) int {
	if len(args.Positionals) > 1 {
		return fail(stderr, "attach accepts at most one deviceId/UDID. Usage: mote attach [deviceId] [--platform ios|android] [--host <name|url>] [--record|--no-record] [-q]")
	}
	platform := ""
	if rawPlatform, ok := args.stringFlag("platform"); ok {
		platform = strings.ToLower(strings.TrimSpace(rawPlatform))
		if platform != "ios" && platform != "android" {
			return fail(stderr, "--platform must be ios or android.")
		}
	}
	recordFlag := args.truthyFlag("record")
	noRecordFlag := args.truthyFlag("no-record")
	if recordFlag && noRecordFlag {
		return fail(stderr, "--record and --no-record cannot be used together.")
	}
	timeout, timeoutErr := parseLeaseTimeout(args)
	if timeoutErr != nil {
		return fail(stderr, "%v", timeoutErr)
	}
	autoScreenshots := ""
	if rawFlag, exists := args.Flags["auto-screenshots"]; exists {
		rawMode, ok := rawFlag.(string)
		mode := strings.ToLower(strings.TrimSpace(rawMode))
		if !ok || (mode != "off" && mode != "on-error" && mode != "on-action") {
			return fail(stderr, "--auto-screenshots must be one of off, on-error, or on-action.")
		}
		autoScreenshots = mode
	}
	body := map[string]any{
		"attach": true,
		"record": recordFlag,
	}
	if len(args.Positionals) == 1 && strings.TrimSpace(args.Positionals[0]) != "" {
		body["deviceId"] = strings.TrimSpace(args.Positionals[0])
	}
	if platform != "" {
		body["platform"] = platform
	}
	if rawName, ok := args.stringFlag("name"); ok && strings.TrimSpace(rawName) != "" {
		body["name"] = strings.TrimSpace(rawName)
	}
	if timeout.specified {
		body["idleTimeoutSec"] = timeout.value
	}
	if autoScreenshots != "" {
		body["autoScreenshots"] = autoScreenshots
	}
	hosts, hostErr := selectHosts(args, getenv)
	if hostErr != nil {
		return fail(stderr, "%v", hostErr)
	}
	var raw []byte
	var lastErr error
	for _, host := range hosts {
		var err error
		raw, err = client.RequestJSON("POST", strings.TrimRight(host.URL, "/")+"/api/sessions", body, 120_000, host.Token)
		if err == nil {
			lastErr = nil
			break
		}
		lastErr = err
	}
	if lastErr != nil {
		return client.FailError(stderr, lastErr)
	}
	var session client.Session
	if err := json.Unmarshal(raw, &session); err != nil {
		return fail(stderr, "invalid session response: %v", err)
	}
	if args.boolFlag("quiet") {
		fmt.Fprintln(stdout, session.ID)
		return 0
	}
	if args.boolFlag("json") {
		fmt.Fprintln(stdout, string(raw))
		return 0
	}
	fmt.Fprintf(stdout, "Session ID: %s\n", session.ID)
	if session.Device != nil {
		deviceID := session.Device.UDID
		if deviceID != "" {
			fmt.Fprintf(stdout, "Device: %s / %s (%s)\n", session.Platform, session.Device.Name, deviceID)
		} else {
			fmt.Fprintf(stdout, "Device: %s / %s\n", session.Platform, session.Device.Name)
		}
	}
	return 0
}
