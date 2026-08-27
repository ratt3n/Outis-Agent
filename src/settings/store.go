// Package settings 保存新 Run 使用的本地模型配置。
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

// ModelSettings 保存私有且生效的模型配置；APIKey 绝不能序列化到公开响应或事件中。
type ModelSettings struct {
	APIKey    string `json:"api_key,omitempty"`
	BaseURL   string `json:"base_url,omitempty"`
	ModelName string `json:"model,omitempty"`
}

// Options 控制设置文件缺失或字段不完整时使用的默认值。
type Options struct {
	Defaults  ModelSettings
	APIKeyEnv string
}

// Update 是 Web 可配置的模型设置补丁；空 APIKey 保留已保存的 key，避免空表单误删密钥。
type Update struct {
	APIKey    string
	BaseURL   string
	ModelName string
}

// PublicSettings 可安全返回给 Web API，不包含 API key 原文。
type PublicSettings struct {
	APIKeyConfigured bool   `json:"api_key_configured"`
	APIKeySource     string `json:"api_key_source"`
	BaseURL          string `json:"base_url"`
	ModelName        string `json:"model"`
}

// Store 是 app 与 Web 层共享的模型设置边界。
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

// NewFileStore 打开本地模型设置；文件缺失时先使用默认值，首次 Web 更新再持久化。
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

// Snapshot 返回当前模型设置，并在持久化 key 为空时从指定环境变量补取 API key。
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

// Update 应用 Web 配置并原子落盘；空 API key 保留已有值，避免表单清空密钥。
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

// Public 返回不含 API key 原文的状态摘要，供 UI 展示来源和是否已配置。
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

// load 读取模型设置并应用默认值；权限不安全或未知字段会阻止启动。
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

// persist 以 0600 临时文件同步并原子替换模型设置，避免 API key 写入半成品文件。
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

// normalizeSettings 清理用户输入并补齐 base URL、模型名默认值，保持运行时配置完整。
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
