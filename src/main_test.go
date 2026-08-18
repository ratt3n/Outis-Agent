package main

import "testing"

func TestValidateListenAddressRequiresLoopback(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8080", "[::1]:8080", "localhost:8080"} {
		if err := validateListenAddress(address); err != nil {
			t.Fatalf("validateListenAddress(%q): %v", address, err)
		}
	}
	for _, address := range []string{"0.0.0.0:8080", ":8080", "10.0.0.2:8080"} {
		if err := validateListenAddress(address); err == nil {
			t.Fatalf("validateListenAddress(%q) unexpectedly succeeded", address)
		}
	}
}

func TestModelSettingsOptionsUseStartupDefaults(t *testing.T) {
	options := modelSettingsOptions("OPENAI_API_KEY", "https://openrouter.ai/api/v1", "openai/gpt-4o-mini")
	if options.APIKeyEnv != "OPENAI_API_KEY" || options.Defaults.BaseURL != "https://openrouter.ai/api/v1" || options.Defaults.ModelName != "openai/gpt-4o-mini" {
		t.Fatalf("options = %#v", options)
	}
}
