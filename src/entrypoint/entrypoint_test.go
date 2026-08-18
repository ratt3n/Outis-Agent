package entrypoint

import "testing"

func TestParseUsesWebStartupDefaults(t *testing.T) {
	options, err := Parse(nil)
	if err != nil {
		t.Fatalf("Parse(nil): %v", err)
	}
	if options.Address != "127.0.0.1:8080" {
		t.Fatalf("Address = %q, want 127.0.0.1:8080", options.Address)
	}
	if options.BaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("BaseURL = %q", options.BaseURL)
	}
	if options.ModelName != "openai/gpt-4o-mini" {
		t.Fatalf("ModelName = %q", options.ModelName)
	}
}

func TestParsePreservesExplicitWebStartupOptions(t *testing.T) {
	options, err := Parse([]string{
		"--addr", "127.0.0.1:18080",
		"--data-dir", "/tmp/outis-agent",
		"--api-key-env", "OUTIS_API_KEY",
		"--base-url", "https://api.example/v1",
		"--model", "model-a",
	})
	if err != nil {
		t.Fatalf("Parse(options): %v", err)
	}
	if options.Address != "127.0.0.1:18080" || options.DataDir != "/tmp/outis-agent" || options.APIKeyEnv != "OUTIS_API_KEY" {
		t.Fatalf("startup options = %#v", options)
	}
	if options.BaseURL != "https://api.example/v1" || options.ModelName != "model-a" {
		t.Fatalf("model options = %#v", options)
	}
}
