package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/alecthomas/kingpin/v2"
	"github.com/cloudwego/eino-ext/adk/backend/local"
	einoopenai "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/prebuilt/deep"
	"github.com/cloudwego/eino/schema"
	"gopkg.in/yaml.v3"
)

const (
	defaultMaxIterations = 20
	defaultRunTimeout    = 5 * time.Minute
)

var (
	configPath = kingpin.Flag(
		"config",
		"指定外部 YAML 配置；不传则使用内嵌默认配置",
	).Short('c').String()
	task        = kingpin.Arg("task", "交给 DeepAgent 的任务文本").String()
	interactive = kingpin.Flag("interactive", "进入持续对话模式；输入 /exit 或 /quit 退出").Bool()
	logger      = slog.New(slog.NewJSONHandler(os.Stderr, nil))
)

//go:embed config.yaml
var embeddedConfig []byte

type Config struct {
	Model     ModelConfig `yaml:"model"`
	Agent     AgentConfig `yaml:"agent"`
	Workspace string      `yaml:"workspace"`
}

type ModelConfig struct {
	APIKeyEnv       string `yaml:"api_key_name"`
	BaseURL         string `yaml:"base_url"`
	ModelName       string `yaml:"model_name"`
	Provider        string `yaml:"provider"`
	ReasoningEffort string `yaml:"reasoning_effort"`
	Temperature     string `yaml:"temperature"`
}

type AgentConfig struct {
	MaxIterations int `yaml:"max_iterations"`
}

type outputRecord struct {
	Type      string   `json:"type"`
	AgentName string   `json:"agent_name,omitempty"`
	RunPath   []string `json:"run_path,omitempty"`
	Role      string   `json:"role,omitempty"`
	ToolName  string   `json:"tool_name,omitempty"`
	Data      any      `json:"data,omitempty"`
	Error     string   `json:"error,omitempty"`
}

type eventEmitter struct {
	encoder *json.Encoder
}

func newEventEmitter(writer io.Writer) *eventEmitter {
	return &eventEmitter{encoder: json.NewEncoder(writer)}
}

func (emitter *eventEmitter) emit(record outputRecord) error {
	return emitter.encoder.Encode(record)
}

func main() {
	kingpin.Parse()

	ctx := context.Background()
	var err error
	if *interactive {
		err = runInteractive(ctx, *configPath, os.Stdin, os.Stdout)
	} else if strings.TrimSpace(*task) == "" {
		err = errors.New("task is required unless --interactive is set")
	} else {
		err = run(ctx, *configPath, *task, newEventEmitter(os.Stdout))
	}
	if err != nil {
		logger.Error("deep-agent failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configPath, task string, emitter *eventEmitter) error {
	runtime, err := newAgentRuntime(ctx, configPath)
	if err != nil {
		return err
	}

	if err := emitter.emit(outputRecord{
		Type: "run_started",
		Data: map[string]string{
			"config":    runtime.configSource,
			"workspace": runtime.workspace,
		},
	}); err != nil {
		return fmt.Errorf("write run_started event: %w", err)
	}

	runCtx, cancel := context.WithTimeout(ctx, defaultRunTimeout)
	defer cancel()
	return dumpEvents(runtime.runner.Run(runCtx, []*schema.Message{schema.UserMessage(task)}), emitter)
}

type agentRuntime struct {
	runner       *adk.Runner
	configSource string
	workspace    string
}

func newAgentRuntime(ctx context.Context, configPath string) (*agentRuntime, error) {
	cfg, configSource, err := loadConfig(configPath)
	if err != nil {
		return nil, err
	}

	apiKey, ok := os.LookupEnv(cfg.Model.APIKeyEnv)
	if !ok || strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("environment variable %s not set", cfg.Model.APIKeyEnv)
	}

	workspace, err := filepath.Abs(cfg.Workspace)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace: %w", err)
	}
	if err = os.Chdir(workspace); err != nil {
		return nil, fmt.Errorf("change workspace to %q: %w", workspace, err)
	}

	chatModel, err := newChatModel(ctx, cfg.Model, apiKey)
	if err != nil {
		return nil, err
	}

	backend, err := local.NewBackend(ctx, &local.Config{})
	if err != nil {
		return nil, fmt.Errorf("create local backend: %w", err)
	}

	agent, err := deep.New(ctx, &deep.Config{
		Name:                   "deep-agent-demo",
		Description:            "Observe native Eino DeepAgent events",
		ChatModel:              chatModel,
		Instruction:            "",
		MaxIteration:           cfg.Agent.MaxIterations,
		Backend:                backend,
		StreamingShell:         backend,
		WithoutGeneralSubAgent: true,
	})
	if err != nil {
		return nil, fmt.Errorf("create DeepAgent: %w", err)
	}

	runner := adk.NewRunner(ctx, adk.RunnerConfig{
		Agent:           agent,
		EnableStreaming: true,
	})

	return &agentRuntime{
		runner:       runner,
		configSource: configSource,
		workspace:    workspace,
	}, nil
}

func runInteractive(ctx context.Context, configPath string, input io.Reader, output io.Writer) error {
	renderer := newInteractiveRenderer(output)
	if _, err := io.WriteString(output, "Interactive mode. Type /exit or /quit to exit.\n> "); err != nil {
		return fmt.Errorf("write interactive prompt: %w", err)
	}

	// 收到真实任务后才初始化依赖 API 的运行时，因此未配置模型 Key 时 /exit 仍可直接退出。
	var runtime *agentRuntime
	history := newMessageHistory()
	return readInteractiveInput(input, func(userInput string) error {
		if runtime == nil {
			var err error
			runtime, err = newAgentRuntime(ctx, configPath)
			if err != nil {
				return err
			}
			if _, err = io.WriteString(output, "[workspace "+runtime.workspace+"]\n"); err != nil {
				return fmt.Errorf("write workspace: %w", err)
			}
		}

		history.add(schema.UserMessage(userInput))
		turnCtx, cancel := context.WithTimeout(ctx, defaultRunTimeout)
		defer cancel()
		if err := renderInteractiveEvents(runtime.runner.Run(turnCtx, history.messages()), renderer, history); err != nil {
			return err
		}
		_, err := io.WriteString(output, "> ")
		return err
	})
}

func loadConfig(configPath string) (*Config, string, error) {
	data := embeddedConfig
	source := "embedded config"
	if configPath != "" {
		var err error
		data, err = os.ReadFile(configPath)
		if err != nil {
			return nil, "", fmt.Errorf("read config %q: %w", configPath, err)
		}
		source = configPath
	}

	cfg := &Config{}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(cfg); err != nil {
		return nil, "", fmt.Errorf("decode %s: %w", source, err)
	}

	cfg.Model.APIKeyEnv = strings.TrimSpace(cfg.Model.APIKeyEnv)
	cfg.Model.BaseURL = strings.TrimSpace(cfg.Model.BaseURL)
	cfg.Model.ModelName = strings.TrimSpace(cfg.Model.ModelName)
	cfg.Model.Provider = strings.ToLower(strings.TrimSpace(cfg.Model.Provider))
	cfg.Model.ReasoningEffort = strings.ToLower(strings.TrimSpace(cfg.Model.ReasoningEffort))
	cfg.Model.Temperature = strings.TrimSpace(cfg.Model.Temperature)
	cfg.Workspace = strings.TrimSpace(cfg.Workspace)

	if cfg.Model.Provider == "" {
		cfg.Model.Provider = "openai-compatible"
	}
	if cfg.Model.APIKeyEnv == "" || cfg.Model.ModelName == "" {
		return nil, "", errors.New("model.api_key_name and model.model_name are required")
	}
	if cfg.Model.BaseURL == "" {
		return nil, "", errors.New("model.base_url is required")
	}
	if cfg.Agent.MaxIterations < 0 {
		return nil, "", errors.New("agent.max_iterations must not be negative")
	}
	if cfg.Agent.MaxIterations == 0 {
		cfg.Agent.MaxIterations = defaultMaxIterations
	}
	if cfg.Workspace == "" {
		cfg.Workspace = "."
	}

	return cfg, source, nil
}

func newChatModel(ctx context.Context, cfg ModelConfig, apiKey string) (*einoopenai.ChatModel, error) {

	modelConfig := &einoopenai.ChatModelConfig{
		APIKey:  apiKey,
		BaseURL: cfg.BaseURL,
		Model:   cfg.ModelName,
	}

	if cfg.ReasoningEffort != "" {
		modelConfig.ReasoningEffort = einoopenai.ReasoningEffortLevel(cfg.ReasoningEffort)
	}
	if cfg.Temperature != "" {
		temperature, err := strconv.ParseFloat(cfg.Temperature, 32)
		if err != nil || temperature < 0 || temperature > 2 {
			return nil, fmt.Errorf("model.temperature must be a number from 0 to 2")
		}
		value := float32(temperature)
		modelConfig.Temperature = &value
	}

	chatModel, err := einoopenai.NewChatModel(ctx, modelConfig)
	if err != nil {
		return nil, fmt.Errorf("create chat model: %w", err)
	}
	return chatModel, nil
}

func dumpEvents(iter *adk.AsyncIterator[*adk.AgentEvent], emitter *eventEmitter) error {
	for {
		event, ok := iter.Next()
		if !ok {
			return nil
		}
		if event == nil {
			if err := emitter.emit(outputRecord{Type: "event_error", Error: "received nil AgentEvent"}); err != nil {
				return err
			}
			continue
		}

		base := outputRecord{
			AgentName: event.AgentName,
			RunPath:   formatRunPath(event.RunPath),
		}
		if err := emitter.emit(withType(base, "event", nil)); err != nil {
			return err
		}
		if event.Err != nil {
			if err := emitter.emit(withError(base, "event_error", event.Err)); err != nil {
				return err
			}
			return event.Err
		}
		if event.Action != nil {
			if err := emitter.emit(withType(base, "action", event.Action)); err != nil {
				return err
			}
		}
		if event.Output == nil {
			continue
		}
		if event.Output.CustomizedOutput != nil {
			if err := emitter.emit(withType(base, "customized_output", event.Output.CustomizedOutput)); err != nil {
				return err
			}
		}

		output := event.Output.MessageOutput
		if output == nil {
			continue
		}
		messageBase := base
		messageBase.Role = string(output.Role)
		messageBase.ToolName = output.ToolName

		if output.IsStreaming {
			if err := dumpMessageStream(output.MessageStream, emitter, messageBase); err != nil {
				return err
			}
			continue
		}
		if err := emitter.emit(withType(messageBase, "message", output.Message)); err != nil {
			return err
		}
	}
}

func renderInteractiveEvents(iter *adk.AsyncIterator[*adk.AgentEvent], renderer *interactiveRenderer, history *messageHistory) error {
	for {
		event, ok := iter.Next()
		if !ok {
			return nil
		}
		if event == nil {
			return errors.New("received nil AgentEvent")
		}
		if event.Err != nil {
			return event.Err
		}
		if event.Output == nil || event.Output.MessageOutput == nil {
			continue
		}

		output := event.Output.MessageOutput
		if output.IsStreaming {
			complete, err := renderInteractiveMessageStream(output.MessageStream, output.Role, output.ToolName, renderer)
			if err != nil {
				return err
			}
			history.add(complete)
			continue
		}
		if output.Message == nil {
			continue
		}
		if err := renderer.renderComplete(output.Message); err != nil {
			return err
		}
		history.add(output.Message)
	}
}

func renderInteractiveMessageStream(
	stream *schema.StreamReader[*schema.Message],
	role schema.RoleType,
	toolName string,
	renderer *interactiveRenderer,
) (*schema.Message, error) {
	if stream == nil {
		return nil, errors.New("streaming message has a nil MessageStream")
	}
	defer stream.Close()

	var chunks []*schema.Message
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("receive interactive message stream: %w", err)
		}
		if chunk == nil {
			return nil, errors.New("interactive message stream returned a nil chunk")
		}
		// 文本模式直接写入已解码的消息内容；与 JSON Lines 不同，真实换行会保留为终端换行。
		if role == schema.Assistant && chunk.Content != "" {
			if _, err := io.WriteString(renderer.writer, chunk.Content); err != nil {
				return nil, fmt.Errorf("write assistant chunk: %w", err)
			}
		}
		chunks = append(chunks, chunk)
	}
	if len(chunks) == 0 {
		return nil, errors.New("interactive message stream returned no chunks")
	}

	complete, err := schema.ConcatMessages(chunks)
	if err != nil {
		return nil, fmt.Errorf("concatenate interactive message stream: %w", err)
	}
	if complete.Role == "" {
		complete.Role = role
	}
	if complete.ToolName == "" {
		complete.ToolName = toolName
	}
	if role != schema.Assistant {
		if err := renderer.renderComplete(complete); err != nil {
			return nil, err
		}
		return complete, nil
	}
	if complete.Content != "" && !strings.HasSuffix(complete.Content, "\n") {
		if _, err := io.WriteString(renderer.writer, "\n"); err != nil {
			return nil, fmt.Errorf("terminate assistant message: %w", err)
		}
	}
	if err := renderer.renderToolCalls(complete); err != nil {
		return nil, err
	}
	return complete, nil
}

func dumpMessageStream(stream *schema.StreamReader[*schema.Message], emitter *eventEmitter, base outputRecord) error {
	if stream == nil {
		return errors.New("streaming message has a nil MessageStream")
	}
	defer stream.Close()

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
		// if err := emitter.emit(withType(base, "message_chunk", chunk)); err != nil {
		// 	return err
		// }
		chunks = append(chunks, chunk)
	}

	if len(chunks) == 0 {
		return errors.New("message stream returned no chunks")
	}
	complete, err := schema.ConcatMessages(chunks)
	if err != nil {
		return fmt.Errorf("concatenate message stream: %w", err)
	}
	return emitter.emit(withType(base, "message_complete", complete))
}

func formatRunPath(path []adk.RunStep) []string {
	parts := make([]string, 0, len(path))
	for i := range path {
		parts = append(parts, path[i].String())
	}
	return parts
}

func withType(base outputRecord, recordType string, data any) outputRecord {
	base.Type = recordType
	base.Data = data
	return base
}

func withError(base outputRecord, recordType string, err error) outputRecord {
	base.Type = recordType
	base.Error = err.Error()
	return base
}

func isExitCommand(input string) bool {
	switch strings.TrimSpace(input) {
	case "/exit", "/quit":
		return true
	default:
		return false
	}
}

func readInteractiveInput(reader io.Reader, handle func(string) error) error {
	scanner := bufio.NewScanner(reader)
	for scanner.Scan() {
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}
		if isExitCommand(input) {
			return nil
		}
		if err := handle(input); err != nil {
			return err
		}
	}
	return scanner.Err()
}

type interactiveRenderer struct {
	writer io.Writer
}

func newInteractiveRenderer(writer io.Writer) *interactiveRenderer {
	return &interactiveRenderer{writer: writer}
}

func (renderer *interactiveRenderer) renderComplete(message *schema.Message) error {
	if message == nil {
		return errors.New("cannot render a nil message")
	}
	switch message.Role {
	case schema.Assistant:
		if message.Content != "" {
			if err := renderer.writeLine(message.Content); err != nil {
				return err
			}
		}
		return renderer.renderToolCalls(message)
	case schema.Tool:
		toolName := message.ToolName
		if toolName == "" {
			toolName = "unknown"
		}
		if err := renderer.writeLine("[tool " + toolName + "]"); err != nil {
			return err
		}
		return renderer.writeLine(message.Content)
	default:
		return renderer.writeLine("[" + string(message.Role) + "] " + message.Content)
	}
}

func (renderer *interactiveRenderer) renderToolCalls(message *schema.Message) error {
	for _, call := range message.ToolCalls {
		name := call.Function.Name
		if name == "" {
			name = "unknown"
		}
		if err := renderer.writeLine("[tool call " + name + "] " + call.Function.Arguments); err != nil {
			return err
		}
	}
	return nil
}

func (renderer *interactiveRenderer) writeLine(content string) error {
	if _, err := io.WriteString(renderer.writer, content); err != nil {
		return err
	}
	if strings.HasSuffix(content, "\n") {
		return nil
	}
	_, err := io.WriteString(renderer.writer, "\n")
	return err
}

type messageHistory struct {
	messagesValue []*schema.Message
}

func newMessageHistory() *messageHistory {
	return &messageHistory{}
}

// add 只接收完整消息。保存流式分块会导致下一轮复用上下文时重复模型的部分输出。
func (history *messageHistory) add(message *schema.Message) {
	if message != nil {
		history.messagesValue = append(history.messagesValue, message)
	}
}

func (history *messageHistory) messages() []*schema.Message {
	return append([]*schema.Message(nil), history.messagesValue...)
}
