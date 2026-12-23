package daemon

func (s *daemonServer) maybeAutoScreenshot(sessionID string, failed bool, action bool, apiErrCode string) {
	if s == nil || s.manager == nil || sessionID == "" {
		return
	}
	mode := s.manager.AutoScreenshotsMode(sessionID)
	if mode == "" || mode == AutoScreenshotsOff {
		return
	}
	if failed {
		switch apiErrCode {
		case "INVALID_INPUT", "INVALID_REQUEST", "SESSION_NOT_FOUND", "SESSION_NOT_RUNNING", "SESSION_STOPPING":
			return
		}
		if mode != AutoScreenshotsOnError && mode != AutoScreenshotsOnAction {
			return
		}
	} else {
		if !action || mode != AutoScreenshotsOnAction {
			return
		}
	}
	go func() {
		_, _ = s.manager.CaptureScreenshot(sessionID, "system")
	}()
}
