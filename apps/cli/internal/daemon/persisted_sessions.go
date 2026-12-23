package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// PersistedSession tracks a stopped simulator clone kept on disk so a future
// lease with the same platform + name + persist=true boots it back up with all
// installed apps, Keychain items, permissions, and app data intact.
type PersistedSession struct {
	Name         string `json:"name"`
	Platform     string `json:"platform"`
	UDID         string `json:"udid"`
	CloneName    string `json:"cloneName,omitempty"`
	TemplateID   string `json:"templateId,omitempty"`
	TemplateName string `json:"templateName,omitempty"`
	Runtime      string `json:"runtime,omitempty"`
	ScreenWidth  int    `json:"screenWidth,omitempty"`
	ScreenHeight int    `json:"screenHeight,omitempty"`
	SavedAt      int64  `json:"savedAt"`
}

func persistedSessionKey(platform, name string) string {
	return strings.ToLower(strings.TrimSpace(platform)) + "\x00" + strings.TrimSpace(name)
}

func persistedSessionsPath(config *Config) string {
	return filepath.Join(stateDirForConfig(config), "persisted-sessions.json")
}

func loadPersistedSessions(config *Config) map[string]PersistedSession {
	out := map[string]PersistedSession{}
	data, err := os.ReadFile(persistedSessionsPath(config))
	if err != nil {
		return out
	}
	var entries []PersistedSession
	if err := json.Unmarshal(data, &entries); err != nil {
		return out
	}
	for _, entry := range entries {
		if entry.Platform == "" || strings.TrimSpace(entry.Name) == "" || strings.TrimSpace(entry.UDID) == "" {
			continue
		}
		out[persistedSessionKey(entry.Platform, entry.Name)] = entry
	}
	return out
}

func savePersistedSessions(config *Config, entries map[string]PersistedSession) error {
	dir := stateDirForConfig(config)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	list := make([]PersistedSession, 0, len(entries))
	for _, entry := range entries {
		list = append(list, entry)
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	target := persistedSessionsPath(config)
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}

func (s *SessionManager) persistedUDIDs() map[string]bool {
	out := map[string]bool{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, entry := range s.persistedSessions {
		if entry.UDID != "" {
			out[entry.UDID] = true
		}
	}
	return out
}

func (s *SessionManager) lookupPersistedSession(platform, name string) (PersistedSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.persistedSessions[persistedSessionKey(platform, name)]
	return entry, ok
}

func (s *SessionManager) upsertPersistedSession(st sessionState) {
	udid := st.udid
	if st.platform == "android" {
		udid = st.cloneName
	} else if udid == "" {
		udid = st.deviceID
	}
	if (st.platform != "ios" && st.platform != "android") || strings.TrimSpace(st.name) == "" || strings.TrimSpace(udid) == "" {
		return
	}
	entry := PersistedSession{
		Name:         strings.TrimSpace(st.name),
		Platform:     st.platform,
		UDID:         udid,
		CloneName:    st.cloneName,
		TemplateID:   st.templateID,
		TemplateName: st.templateName,
		Runtime:      st.runtime,
		ScreenWidth:  st.screenWidth,
		ScreenHeight: st.screenHeight,
		SavedAt:      nowMillis(),
	}
	s.mu.Lock()
	if s.persistedSessions == nil {
		s.persistedSessions = map[string]PersistedSession{}
	}
	s.persistedSessions[persistedSessionKey(entry.Platform, entry.Name)] = entry
	snapshot := make(map[string]PersistedSession, len(s.persistedSessions))
	for k, v := range s.persistedSessions {
		snapshot[k] = v
	}
	cfg := s.config
	s.mu.Unlock()
	_ = savePersistedSessions(cfg, snapshot)
}

func (s *SessionManager) removePersistedSession(platform, name string) (PersistedSession, bool) {
	key := persistedSessionKey(platform, name)
	s.mu.Lock()
	entry, existed := s.persistedSessions[key]
	if !existed {
		s.mu.Unlock()
		return PersistedSession{}, false
	}
	delete(s.persistedSessions, key)
	snapshot := make(map[string]PersistedSession, len(s.persistedSessions))
	for k, v := range s.persistedSessions {
		snapshot[k] = v
	}
	cfg := s.config
	s.mu.Unlock()
	_ = savePersistedSessions(cfg, snapshot)
	return entry, true
}
