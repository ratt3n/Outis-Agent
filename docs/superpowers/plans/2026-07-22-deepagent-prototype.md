# Eino DeepAgent Prototype Implementation Plan

> 状态（2026-07-23）：此计划中的 `flag` 与外部默认配置参考已过期。当前实现使用 Kingpin、内嵌 `cmd/deepAgent/config.yaml` 和 JSON Lines 事件输出；请以 `cmd/deepAgent/main.go` 为准。

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a one-command CLI that runs Eino DeepAgent and prints its complete raw streaming events, tool calls, and tool results.

**Architecture:** Keep the prototype in `cmd/deepAgent/main.go`. Load model settings from YAML, construct the OpenAI-compatible model and official local backend, pass them to `deep.New`, execute through `adk.NewRunner`, and synchronously dump every event. This repository is not currently a Git worktree, so the plan intentionally contains no commit steps.

**Tech Stack:** Go 1.25.6, Eino v0.9.6, Eino OpenAI extension v0.1.13, Eino local backend v0.2.6, yaml.v3.

---

### Task 1: Add the exact dependencies

**Files:**
- Modify: `go.mod`
- Create: `go.sum`

- [ ] **Step 1: Add the dependencies**

Run from the repository root:

```bash
go get github.com/cloudwego/eino@v0.9.6
go get github.com/cloudwego/eino-ext/components/model/openai@v0.1.13
go get github.com/cloudwego/eino-ext/adk/backend/local@v0.2.6
go get gopkg.in/yaml.v3@v3.0.1
```

- [ ] **Step 2: Resolve the module graph**

Run:

```bash
go mod tidy
```

Expected: command exits successfully. Go MVS keeps Eino at v0.9.6 even though local backend v0.2.6 declares v0.9.1.

### Task 2: Create the local YAML configuration

**Files:**
- Create: `config/deep-agent.yaml`

- [ ] **Step 1: Create the configuration**

```yaml
model:
  api_key_env: OPENAI_API_KEY
  base_url: https://api.openai.com/v1
  name: gpt-5
  reasoning_effort: medium

agent:
  max_iterations: 20

workspace: .
```

- [ ] **Step 2: Export the secret only in the shell**

```bash
read -s "OPENAI_API_KEY?API key: "
export OPENAI_API_KEY
```

Expected: the YAML contains only the environment-variable name, never the actual key. Change `base_url` and `name` when using another OpenAI-compatible provider.

### Task 3: Implement the prototype

**Files:**
- Modify: `cmd/deepAgent/main.go`

- [ ] **Step 1: Replace the current skeleton with this reference implementation**

```go
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/cloudwego/eino-ext/adk/backend/local"
	einoopenai "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/prebuilt/deep"
	"github.com/cloudwego/eino/schema"
	"gopkg.in/yaml.v3"
)

const (
	defaultConfigPath    = "config/deep-agent.yaml"
	defaultMaxIterations = 20
)

type Config struct {
	Model     ModelConfig `yaml:"model"`
	Agent     AgentConfig `yaml:"agent"`
	Workspace string      `yaml:"workspace"`
}

type ModelConfig struct {
	APIKeyEnv       string `yaml:"api_key_env"`
	BaseURL         string `yaml:"base_url"`
	Name            string `yaml:"name"`
	ReasoningEffort string `yaml:"reasoning_effort"`
}

type AgentConfig struct {
	MaxIterations int `yaml:"max_iterations"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "deep-agent:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	configPath, task, err := parseCLI(args)
	if err != nil {
		return err
	}

	cfg, err := loadConfig(configPath)
	if err != nil {
		return err
	}

	apiKey, ok := os.LookupEnv(cfg.Model.APIKeyEnv)
	if !ok || strings.TrimSpace(apiKey) == "" {
		return fmt.Errorf("environment variable %s is not set", cfg.Model.APIKeyEnv)
	}

	workspace, err := filepath.Abs(cfg.Workspace)
	if err != nil {
		return fmt.Errorf("resolve workspace: %w", err)
	}
	info, err := os.Stat(workspace)
	if err != nil {
		return fmt.Errorf("stat workspace %q: %w", workspace, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("workspace %q is not a directory", workspace)
	}
	if err := os.Chdir(workspace); err != nil {
		return fmt.Errorf("change workspace to %q: %w", workspace, err)
	}

	chatModel, err := newChatModel(ctx, cfg.Model, apiKey)
	if err != nil {
		return err
	}

	backend, err := local.NewBackend(ctx, &local.Config{})
	if err != nil {
		return fmt.Errorf("create local backend: %w", err)
	}

	agent, err := deep.New(ctx, &deep.Config{
		Name:                   "deep-agent-demo",
		Description:            "Observe the native Eino DeepAgent behavior",
		ChatModel:              chatModel,
		Instruction:            "",
		MaxIteration:           cfg.Agent.MaxIterations,
		Backend:                backend,
		StreamingShell:         backend,
		WithoutGeneralSubAgent: true,
	})
	if err != nil {
		return fmt.Errorf("create DeepAgent: %w", err)
	}

	runner := adk.NewRunner(ctx, adk.RunnerConfig{
		Agent:           agent,
		EnableStreaming: true,
	})

	fmt.Fprintf(os.Stdout, "workspace: %s\n", workspace)
	iter := runner.Run(ctx, []*schema.Message{schema.UserMessage(task)})
	if err := consumeEvents(iter); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func parseCLI(args []string) (configPath string, task string, err error) {
	fs := flag.NewFlagSet("deepAgent", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	config := fs.String("config", defaultConfigPath, "path to YAML config")
	if err := fs.Parse(args); err != nil {
		return "", "", err
	}

	task = strings.TrimSpace(strings.Join(fs.Args(), " "))
	if task == "" {
		return "", "", errors.New("task text is required")
	}
	return *config, task, nil
}

func loadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open config %q: %w", path, err)
	}
	defer f.Close()

	var cfg Config
	decoder := yaml.NewDecoder(f)
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config %q: %w", path, err)
	}

	cfg.Model.APIKeyEnv = strings.TrimSpace(cfg.Model.APIKeyEnv)
	cfg.Model.BaseURL = strings.TrimSpace(cfg.Model.BaseURL)
	cfg.Model.Name = strings.TrimSpace(cfg.Model.Name)
	cfg.Model.ReasoningEffort = strings.ToLower(strings.TrimSpace(cfg.Model.ReasoningEffort))
	cfg.Workspace = strings.TrimSpace(cfg.Workspace)

	if cfg.Model.APIKeyEnv == "" {
		return Config{}, errors.New("model.api_key_env is required")
	}
	if cfg.Model.Name == "" {
		return Config{}, errors.New("model.name is required")
	}
	if cfg.Agent.MaxIterations < 0 {
		return Config{}, errors.New("agent.max_iterations must not be negative")
	}
	if cfg.Agent.MaxIterations == 0 {
		cfg.Agent.MaxIterations = defaultMaxIterations
	}
	if cfg.Workspace == "" {
		cfg.Workspace = "."
	}

	return cfg, nil
}

func newChatModel(ctx context.Context, cfg ModelConfig, apiKey string) (*einoopenai.ChatModel, error) {
	modelConfig := &einoopenai.ChatModelConfig{
		APIKey:  apiKey,
		BaseURL: cfg.BaseURL,
		Model:   cfg.Name,
	}

	switch cfg.ReasoningEffort {
	case "":
	case "low":
		modelConfig.ReasoningEffort = einoopenai.ReasoningEffortLevelLow
	case "medium":
		modelConfig.ReasoningEffort = einoopenai.ReasoningEffortLevelMedium
	case "high":
		modelConfig.ReasoningEffort = einoopenai.ReasoningEffortLevelHigh
	default:
		return nil, fmt.Errorf(
			"unsupported model.reasoning_effort %q: want low, medium, or high",
			cfg.ReasoningEffort,
		)
	}

	chatModel, err := einoopenai.NewChatModel(ctx, modelConfig)
	if err != nil {
		return nil, fmt.Errorf("create chat model: %w", err)
	}
	return chatModel, nil
}

func consumeEvents(iter *adk.AsyncIterator[*adk.AgentEvent]) error {
	sequence := 0
	for {
		event, ok := iter.Next()
		if !ok {
			return nil
		}
		sequence++

		if event == nil {
			fmt.Fprintf(os.Stdout, "\n=== event %d ===\n<nil>\n", sequence)
			continue
		}
		if err := dumpEvent(sequence, event); err != nil {
			return err
		}
	}
}

func dumpEvent(sequence int, event *adk.AgentEvent) error {
	fmt.Fprintf(os.Stdout, "\n=== event %d ===\n", sequence)
	fmt.Fprintf(os.Stdout, "agent_name: %s\n", event.AgentName)
	if path := formatRunPath(event.RunPath); path != "" {
		fmt.Fprintf(os.Stdout, "run_path: %s\n", path)
	}

	if event.Err != nil {
		fmt.Fprintf(os.Stderr, "event_error: %v\n", event.Err)
		return event.Err
	}
	if event.Action != nil {
		dumpJSON("action", event.Action)
	}
	if event.Output == nil {
		return nil
	}
	if event.Output.CustomizedOutput != nil {
		dumpJSON("customized_output", event.Output.CustomizedOutput)
	}

	messageOutput := event.Output.MessageOutput
	if messageOutput == nil {
		return nil
	}
	fmt.Fprintf(os.Stdout, "role: %s\n", messageOutput.Role)
	fmt.Fprintf(os.Stdout, "tool_name: %s\n", messageOutput.ToolName)
	fmt.Fprintf(os.Stdout, "streaming: %t\n", messageOutput.IsStreaming)

	if messageOutput.IsStreaming {
		return dumpMessageStream(messageOutput.MessageStream)
	}
	dumpJSON("message", messageOutput.Message)
	return nil
}

func dumpMessageStream(stream *schema.StreamReader[*schema.Message]) error {
	if stream == nil {
		return errors.New("streaming message has a nil MessageStream")
	}
	defer stream.Close()

	chunkNumber := 0
	var chunks []*schema.Message
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("receive message stream: %w", err)
		}
		if chunk == nil {
			return errors.New("message stream returned a nil chunk")
		}
		chunkNumber++
		dumpJSON(fmt.Sprintf("message_chunk[%d]", chunkNumber), chunk)
		chunks = append(chunks, chunk)
	}

	if len(chunks) == 0 {
		return errors.New("message stream returned no chunks")
	}
	message, err := schema.ConcatMessages(chunks)
	if err != nil {
		return fmt.Errorf("concatenate message stream: %w", err)
	}
	dumpJSON("message_complete", message)
	return nil
}

func formatRunPath(steps []adk.RunStep) string {
	parts := make([]string, 0, len(steps))
	for i := range steps {
		parts = append(parts, steps[i].String())
	}
	return strings.Join(parts, " > ")
}

func dumpJSON(label string, value any) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stdout, "%s: %#v\n", label, value)
		fmt.Fprintf(os.Stderr, "%s_json_error: %v\n", label, err)
		return
	}
	fmt.Fprintf(os.Stdout, "%s:\n%s\n", label, data)
}
```

- [ ] **Step 2: Format the source**

Run:

```bash
gofmt -w cmd/deepAgent/main.go
```

Expected: command exits successfully and imports are grouped automatically.

### Task 4: Verify the prototype

**Files:**
- Verify: `cmd/deepAgent/main.go`
- Verify: `config/deep-agent.yaml`

- [ ] **Step 1: Compile every package**

Run:

```bash
go test ./...
```

Expected: all packages report `ok` or `[no test files]`.

- [ ] **Step 2: Check the missing-task error**

Run:

```bash
go run ./cmd/deepAgent
```

Expected stderr contains:

```text
deep-agent: task text is required
```

- [ ] **Step 3: Check the missing-secret error**

Run in a shell where the configured variable is unset:

```bash
env -u OPENAI_API_KEY go run ./cmd/deepAgent "只回复 hello"
```

Expected stderr contains:

```text
deep-agent: environment variable OPENAI_API_KEY is not set
```

- [ ] **Step 4: Run the real smoke test**

Run after exporting a valid key:

```bash
go run ./cmd/deepAgent "先查看当前目录，然后执行 pwd，最后告诉我这个项目有哪些文件"
```

Expected: terminal output contains `role: assistant`, tool calls in `message_chunk` or `message_complete`, `role: tool`, a non-empty `tool_name`, tool-result messages, and a final assistant message.

The local backend and shell are not sandboxed. They inherit the current user permissions and can access paths outside `workspace`.
