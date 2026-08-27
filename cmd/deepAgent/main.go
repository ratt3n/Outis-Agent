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

// newEventEmitter 创建 JSON Lines 事件输出器，供命令行演示稳定消费 Agent 流。
func newEventEmitter(writer io.Writer) *eventEmitter {
	return &eventEmitter{encoder: json.NewEncoder(writer)}
}

// emit 写出一条完整事件；编码错误直接返回，避免演示输出与实际运行状态脱节。
func (emitter *eventEmitter) emit(record outputRecord) error {
	return emitter.encoder.Encode(record)
}

// main 解析兼容命令参数，选择单次任务或交互模式并以非零状态报告失败。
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

// run 初始化演示运行时并在超时边界内输出完整的 DeepAgent 事件流。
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

// newAgentRuntime 读取 YAML、解析工作目录并连接 OpenAI-compatible 模型，返回可复用 Runner。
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

// runInteractive 维护命令行消息历史，在每次输入后流式渲染 DeepAgent 输出。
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

// loadConfig 加载嵌入或外部 YAML，并校验模型、迭代次数和工作区等启动约束。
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

// newChatModel 使用已解析的 API key 创建聊天模型；密钥只停留在模型客户端配置中。
func newChatModel(ctx context.Context, cfg ModelConfig, apiKey string) (*einoopenai.ChatModel, error) {

	modelConfig := &einoopenai.ChatModelConfig{
		APIKey:  apiKey,
		BaseURL: cfg.BaseURL,
		Model:   cfg.ModelName,
	}

	if cfg.ReasoningEffort != "" {
		modelConfig.ReasoningEffort = einoopenai.ReasoningEffortLevel(cfg.ReasoningEffort)
	}

	chatModel, err := einoopenai.NewChatModel(ctx, modelConfig)
	if err != nil {
		return nil, fmt.Errorf("create chat model: %w", err)
	}
	return chatModel, nil
}

// dumpEvents 将原生 AgentEvent 转成 JSON Lines，保留动作、消息和错误的顺序。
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

// renderInteractiveEvents 消费交互 Runner 的事件并把完整消息追加到下一轮历史。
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

// renderInteractiveMessageStream 输出流式消息并拼接完整消息，保证历史只保存一次完整结果。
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

// dumpMessageStream 消费并合并消息流，避免逐块输出造成 JSON Lines 消费者重复拼接。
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

// formatRunPath 将 Eino 运行步骤转换成可序列化的字符串路径，便于事件定位。
func formatRunPath(path []adk.RunStep) []string {
	parts := make([]string, 0, len(path))
	for i := range path {
		parts = append(parts, path[i].String())
	}
	return parts
}

// withType 复制基础事件并设置记录类型和载荷，保持调用方的基础字段不变。
func withType(base outputRecord, recordType string, data any) outputRecord {
	base.Type = recordType
	base.Data = data
	return base
}

// withError 将错误文本写入事件副本；调用方应保证 err 非 nil。
func withError(base outputRecord, recordType string, err error) outputRecord {
	base.Type = recordType
	base.Error = err.Error()
	return base
}

// isExitCommand 判断交互输入是否为受支持的退出命令。
func isExitCommand(input string) bool {
	switch strings.TrimSpace(input) {
	case "/exit", "/quit":
		return true
	default:
		return false
	}
}

// readInteractiveInput 逐行读取交互输入，跳过空行并在退出命令或回调失败时停止。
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

// newInteractiveRenderer 创建终端渲染器，输出目标由调用方注入以便测试。
func newInteractiveRenderer(writer io.Writer) *interactiveRenderer {
	return &interactiveRenderer{writer: writer}
}

// renderComplete 渲染完整消息并单独标注工具输出，保持交互终端可读。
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

// renderToolCalls 输出消息中的工具调用名称和参数，便于人工观察 Agent 控制流。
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

// writeLine 写入一行并补齐换行符；已有换行的内容不会重复追加。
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

// newMessageHistory 创建交互历史容器；历史仅保存完整消息而非流式分块。
func newMessageHistory() *messageHistory {
	return &messageHistory{}
}

// add 只接收完整消息。保存流式分块会导致下一轮复用上下文时重复模型的部分输出。
func (history *messageHistory) add(message *schema.Message) {
	if message != nil {
		history.messagesValue = append(history.messagesValue, message)
	}
}

// messages 返回历史切片副本，避免 Runner 或测试调用方修改内部顺序。
func (history *messageHistory) messages() []*schema.Message {
	return append([]*schema.Message(nil), history.messagesValue...)
}
