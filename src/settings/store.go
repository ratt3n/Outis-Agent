// Package settings stores the local model configuration used by new runs.
package settings

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	defaultAPIKeyEnv = "OPENAI_API_KEY"
	defaultBaseURL   = "https://openrouter.ai/api/v1"
	defaultModelName = "openai/gpt-4o-mini"
)

// ModelSettings contains the private, effective model configuration. APIKey
// must never be serialized into a public response or an event.
type ModelSettings struct {
	APIKey    string `json:"api_key,omitempty"`
	BaseURL   string `json:"base_url,omitempty"`
	ModelName string `json:"model,omitempty"`
}

// Options controls defaults used when the settings file is absent or partial.
type Options struct {
	Defaults  ModelSettings
	APIKeyEnv string
}

// Update is the Web-configurable model settings patch. An empty APIKey keeps
// the existing persisted key so a blank password-style field cannot erase it.
type Update struct {
	APIKey    string
	BaseURL   string
	ModelName string
}

// PublicSettings is safe to return from the Web API.
type PublicSettings struct {
	APIKeyConfigured bool   `json:"api_key_configured"`
	APIKeySource     string `json:"api_key_source"`
	BaseURL          string `json:"base_url"`
	ModelName        string `json:"model"`
}

// Store is the model settings boundary shared by the app and Web layers.
type Store interface {
	Snapshot() (ModelSettings, error)
	Update(Update) error
	Public() (PublicSettings, error)
}

type FileStore struct {
	mu        sync.RWMutex
	path      string
	settings  ModelSettings
	defaults  ModelSettings
	apiKeyEnv string
}

// NewFileStore opens a local settings file. A missing file is valid and uses
// the supplied defaults until the first Web update persists it.
func NewFileStore(path string, options Options) (*FileStore, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("settings store path is required")
	}
	defaults := normalizeSettings(options.Defaults)
	apiKeyEnv := strings.TrimSpace(options.APIKeyEnv)
	if apiKeyEnv == "" {
		apiKeyEnv = defaultAPIKeyEnv
	}
	store := &FileStore{
		path:      path,
		settings:  defaults,
		defaults:  defaults,
		apiKeyEnv: apiKeyEnv,
	}
	if err := store.load(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *FileStore) Snapshot() (ModelSettings, error) {
	if s == nil {
		return ModelSettings{}, fmt.Errorf("settings store is nil")
	}
	s.mu.RLock()
	settings := s.settings
	apiKeyEnv := s.apiKeyEnv
	s.mu.RUnlock()
	if strings.TrimSpace(settings.APIKey) == "" {
		settings.APIKey = strings.TrimSpace(os.Getenv(apiKeyEnv))
	}
	return settings, nil
}

func (s *FileStore) Update(update Update) error {
	if s == nil {
		return fmt.Errorf("settings store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	if apiKey := strings.TrimSpace(update.APIKey); apiKey != "" {
		next.APIKey = apiKey
	}
	next.BaseURL = strings.TrimSpace(update.BaseURL)
	if next.BaseURL == "" {
		next.BaseURL = s.defaults.BaseURL
	}
	next.ModelName = strings.TrimSpace(update.ModelName)
	if next.ModelName == "" {
		next.ModelName = s.defaults.ModelName
	}
	if err := persist(s.path, next); err != nil {
		return err
	}
	s.settings = next
	return nil
}

func (s *FileStore) Public() (PublicSettings, error) {
	if s == nil {
		return PublicSettings{}, fmt.Errorf("settings store is nil")
	}
	s.mu.RLock()
	persisted := s.settings
	apiKeyEnv := s.apiKeyEnv
	s.mu.RUnlock()
	public := PublicSettings{BaseURL: persisted.BaseURL, ModelName: persisted.ModelName}
	if strings.TrimSpace(persisted.APIKey) != "" {
		public.APIKeyConfigured = true
		public.APIKeySource = "settings"
	} else if strings.TrimSpace(os.Getenv(apiKeyEnv)) != "" {
		public.APIKeyConfigured = true
		public.APIKeySource = "environment"
	} else {
		public.APIKeySource = "none"
	}
	return public, nil
}

func (s *FileStore) load() error {
	info, statErr := os.Stat(s.path)
	if statErr == nil {
		if info.IsDir() {
			return fmt.Errorf("settings store %q is a directory", s.path)
		}
		if info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("settings store %q has insecure permissions %o; expected 600", s.path, info.Mode().Perm())
		}
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("stat settings store: %w", statErr)
	}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read settings store: %w", err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var decoded ModelSettings
	if err := decoder.Decode(&decoded); err != nil {
		return fmt.Errorf("decode settings store: %w", err)
	}
	decoded.APIKey = strings.TrimSpace(decoded.APIKey)
	decoded.BaseURL = strings.TrimSpace(decoded.BaseURL)
	if decoded.BaseURL == "" {
		decoded.BaseURL = s.defaults.BaseURL
	}
	decoded.ModelName = strings.TrimSpace(decoded.ModelName)
	if decoded.ModelName == "" {
		decoded.ModelName = s.defaults.ModelName
	}
	s.settings = decoded
	return nil
}

func persist(path string, settings ModelSettings) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create settings store directory: %w", err)
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings store: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create settings temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set settings temp file mode: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write settings temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync settings temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close settings temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace settings store: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("set settings store mode: %w", err)
	}
	return nil
}

func normalizeSettings(settings ModelSettings) ModelSettings {
	settings.APIKey = strings.TrimSpace(settings.APIKey)
	settings.BaseURL = strings.TrimSpace(settings.BaseURL)
	if settings.BaseURL == "" {
		settings.BaseURL = defaultBaseURL
	}
	settings.ModelName = strings.TrimSpace(settings.ModelName)
	if settings.ModelName == "" {
		settings.ModelName = defaultModelName
	}
	return settings
}
