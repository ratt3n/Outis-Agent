package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileStorePersistsSettingsAndRedactsPublicView(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	store, err := NewFileStore(path, Options{
		Defaults:  ModelSettings{BaseURL: "https://default.example/v1", ModelName: "default-model"},
		APIKeyEnv: "OUTIS_TEST_API_KEY",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(Update{APIKey: "sk-secret", BaseURL: "https://api.example/v1", ModelName: "model-a"}); err != nil {
		t.Fatal(err)
	}

	got, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got.APIKey != "sk-secret" || got.BaseURL != "https://api.example/v1" || got.ModelName != "model-a" {
		t.Fatalf("snapshot = %#v", got)
	}
	public, err := store.Public()
	if err != nil {
		t.Fatal(err)
	}
	if !public.APIKeyConfigured || strings.Contains(fmt.Sprintf("%#v", public), "sk-secret") {
		t.Fatalf("public settings leaked key: %#v", public)
	}
	if err := store.Update(Update{BaseURL: "https://api.example/v2", ModelName: "model-b"}); err != nil {
		t.Fatal(err)
	}
	got, err = store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got.APIKey != "sk-secret" {
		t.Fatalf("empty API key replaced existing key: %#v", got)
	}
	if mode := mustFileMode(t, path); mode != 0o600 {
		t.Fatalf("settings mode = %o, want 600", mode)
	}

	reloaded, err := NewFileStore(path, Options{APIKeyEnv: "OUTIS_TEST_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	got, err = reloaded.Snapshot()
	if err != nil || got.APIKey != "sk-secret" || got.ModelName != "model-b" {
		t.Fatalf("reloaded = %#v, err=%v", got, err)
	}
}

func TestFileStoreUsesEnvironmentKeyWhenFileKeyIsAbsent(t *testing.T) {
	t.Setenv("OUTIS_TEST_API_KEY", "env-secret")
	store, err := NewFileStore(filepath.Join(t.TempDir(), "settings.json"), Options{APIKeyEnv: "OUTIS_TEST_API_KEY"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got.APIKey != "env-secret" {
		t.Fatalf("API key = %q, want env fallback", got.APIKey)
	}
	public, err := store.Public()
	if err != nil {
		t.Fatal(err)
	}
	if !public.APIKeyConfigured || public.APIKeySource != "environment" {
		t.Fatalf("public = %#v", public)
	}
}

func TestFileStoreAppliesCustomDefaultsToPartialFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"api_key":"saved-key"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := NewFileStore(path, Options{Defaults: ModelSettings{
		BaseURL:   "https://custom.example/v1",
		ModelName: "custom-model",
	}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseURL != "https://custom.example/v1" || got.ModelName != "custom-model" {
		t.Fatalf("partial file snapshot = %#v", got)
	}
}

func mustFileMode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}
