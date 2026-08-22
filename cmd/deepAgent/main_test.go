package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
)

func TestIsExitCommand(t *testing.T) {
	for _, input := range []string{"/exit", "/quit", "  /exit  "} {
		if !isExitCommand(input) {
			t.Fatalf("isExitCommand(%q) = false, want true", input)
		}
	}
	if isExitCommand("/exiting") {
		t.Fatal("isExitCommand(\"/exiting\") = true, want false")
	}
}

func TestInteractiveRendererWritesAssistantNewlines(t *testing.T) {
	var output bytes.Buffer
	renderer := newInteractiveRenderer(&output)

	if err := renderer.renderComplete(schema.AssistantMessage("first line\nsecond line", nil)); err != nil {
		t.Fatalf("renderComplete() error = %v", err)
	}
	if got, want := output.String(), "first line\nsecond line\n"; got != want {
		t.Fatalf("rendered output = %q, want %q", got, want)
	}
}

func TestInteractiveRendererLabelsToolResults(t *testing.T) {
	var output bytes.Buffer
	renderer := newInteractiveRenderer(&output)

	message := schema.ToolMessage("first line\nsecond line", "call-1", schema.WithToolName("shell"))
	if err := renderer.renderComplete(message); err != nil {
		t.Fatalf("renderComplete() error = %v", err)
	}
	if got, want := output.String(), "[tool shell]\nfirst line\nsecond line\n"; got != want {
		t.Fatalf("rendered output = %q, want %q", got, want)
	}
}

func TestMessageHistoryStoresCompleteMessages(t *testing.T) {
	history := newMessageHistory()
	history.add(schema.AssistantMessage("complete", nil))

	got := history.messages()
	if len(got) != 1 || got[0].Content != "complete" {
		t.Fatalf("history = %#v, want one complete assistant message", got)
	}
}

func TestReadInteractiveInputStopsAtExit(t *testing.T) {
	var received []string
	err := readInteractiveInput(strings.NewReader("/exit\n"), func(input string) error {
		received = append(received, input)
		return nil
	})
	if err != nil {
		t.Fatalf("readInteractiveInput() error = %v", err)
	}
	if len(received) != 0 {
		t.Fatalf("received = %v, want no task", received)
	}
}

func TestLoadConfigUsesEmbeddedDefaults(t *testing.T) {
	cfg, _, err := loadConfig("")
	if err != nil {
		t.Fatalf("load embedded config: %v", err)
	}

	if cfg.Model.Provider == "" {
		t.Fatal("embedded model provider is empty")
	}
	if cfg.Model.APIKeyEnv == "" || cfg.Model.ModelName == "" {
		t.Fatalf("embedded model configuration is incomplete: %#v", cfg.Model)
	}
}

func TestLoadConfigRejectsTemperature(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	contents := `model:
  api_key_name: TEST_API_KEY
  base_url: https://api.example/v1
  model_name: test-model
  temperature: 0.7
agent:
  max_iterations: 1
workspace: .
`
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadConfig(path); err == nil {
		t.Fatal("loadConfig accepted removed model.temperature setting")
	}
}

func TestDumpMessageStreamRejectsNil(t *testing.T) {
	if err := dumpMessageStream(nil, newEventEmitter(&bytes.Buffer{}), outputRecord{}); err == nil {
		t.Fatal("dumpMessageStream(nil) returned nil, want an error")
	}
}

func TestEventEmitterWritesJSONLine(t *testing.T) {
	var buffer bytes.Buffer
	emitter := newEventEmitter(&buffer)

	if err := emitter.emit(outputRecord{
		Type: "message",
		Data: map[string]string{"content": "hello"},
	}); err != nil {
		t.Fatalf("emit: %v", err)
	}

	var got map[string]any
	if err := json.Unmarshal(buffer.Bytes(), &got); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if got["type"] != "message" {
		t.Fatalf("type = %v, want message", got["type"])
	}
}
