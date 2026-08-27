package runtime

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/filesystem"
	"github.com/cloudwego/eino/adk/prebuilt/deep"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

const defaultMaxIterations = 20

type Config struct {
	ChatModel       model.ChatModel
	Tools           []tool.BaseTool
	Instruction     string
	MaxIterations   int
	Backend         filesystem.Backend
	StreamingShell  filesystem.StreamingShell
	CheckpointStore adk.CheckPointStore
}

type Runtime struct {
	agent       adk.ResumableAgent
	runner      *adk.Runner
	checkpoints adk.CheckPointStore
}

// New 构造单 DeepAgent 运行时，固定顺序执行工具并接入可恢复 checkpoint。
func New(ctx context.Context, cfg Config) (*Runtime, error) {
	if cfg.ChatModel == nil {
		return nil, fmt.Errorf("chat model is required")
	}
	if cfg.MaxIterations < 0 {
		return nil, fmt.Errorf("max iterations must not be negative")
	}
	if cfg.MaxIterations == 0 {
		cfg.MaxIterations = defaultMaxIterations
	}
	checkpoints := cfg.CheckpointStore
	if checkpoints == nil {
		checkpoints = NewMemoryCheckpointStore()
	}
	agent, err := deep.New(ctx, &deep.Config{
		Name:                   "authorized-src-agent",
		Description:            "Single-agent authorized SRC exploration runtime",
		ChatModel:              cfg.ChatModel,
		Instruction:            cfg.Instruction,
		MaxIteration:           cfg.MaxIterations,
		Backend:                cfg.Backend,
		StreamingShell:         cfg.StreamingShell,
		WithoutGeneralSubAgent: true,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools:               append([]tool.BaseTool(nil), cfg.Tools...),
				ExecuteSequentially: true,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create DeepAgent: %w", err)
	}
	return &Runtime{
		agent:       agent,
		runner:      adk.NewRunner(ctx, adk.RunnerConfig{Agent: agent, EnableStreaming: true, CheckPointStore: checkpoints}),
		checkpoints: checkpoints,
	}, nil
}

// Start 为一个新 Turn 启动流式 Agent；checkpointID 是后续认证或用户中断恢复的关联键。
func (r *Runtime) Start(ctx context.Context, checkpointID, input string) (Stream, error) {
	if r == nil || r.runner == nil {
		return nil, fmt.Errorf("runtime is not configured")
	}
	if checkpointID == "" {
		return nil, fmt.Errorf("checkpoint id is required")
	}
	return &agentStream{iter: r.runner.Run(ctx, []*schema.Message{schema.UserMessage(input)}, adk.WithCheckPointID(checkpointID))}, nil
}

// Resume 向指定中断注入控制面数据并继续同一 checkpoint，凭据本身只以引用形式传递。
func (r *Runtime) Resume(ctx context.Context, checkpointID, interruptID string, data any) (Stream, error) {
	if r == nil || r.runner == nil {
		return nil, fmt.Errorf("runtime is not configured")
	}
	if checkpointID == "" || interruptID == "" {
		return nil, fmt.Errorf("checkpoint id and interrupt id are required")
	}
	iter, err := r.runner.ResumeWithParams(ctx, checkpointID, &adk.ResumeParams{Targets: map[string]any{interruptID: data}})
	if err != nil {
		return nil, fmt.Errorf("resume DeepAgent: %w", err)
	}
	return &agentStream{iter: iter}, nil
}

type Event struct {
	Role        string
	ToolName    string
	Content     string
	Auth        *domain.AuthRequest
	InterruptID string
	Interrupted bool
	Err         error
}

type Stream interface {
	Next() (Event, bool)
}

type agentStream struct {
	iter    *adk.AsyncIterator[*adk.AgentEvent]
	pending *Event
}

// Next 将 Eino AgentEvent 转成控制面事件，并把中断事件排在同一批消息之前返回。
func (s *agentStream) Next() (Event, bool) {
	if s == nil || s.iter == nil {
		return Event{}, false
	}
	if s.pending != nil {
		event := *s.pending
		s.pending = nil
		return event, true
	}
	event, ok := s.iter.Next()
	if !ok {
		return Event{}, false
	}
	if event == nil {
		return Event{Err: fmt.Errorf("DeepAgent emitted a nil event")}, true
	}
	if event.Err != nil {
		return Event{Err: event.Err}, true
	}
	if event.Action != nil && event.Action.Interrupted != nil {
		interrupt := Event{Interrupted: true, Auth: authFromInterrupt(event.Action.Interrupted)}
		if len(event.Action.Interrupted.InterruptContexts) > 0 {
			interrupt.InterruptID = event.Action.Interrupted.InterruptContexts[0].ID
		}
		if event.Output == nil || event.Output.MessageOutput == nil {
			return interrupt, true
		}
		s.pending = &interrupt
	}
	if event.Output == nil || event.Output.MessageOutput == nil {
		return Event{}, true
	}
	output := event.Output.MessageOutput
	if output.IsStreaming {
		message, err := consumeMessageStream(output.MessageStream)
		if err != nil {
			return Event{Err: err}, true
		}
		return Event{Role: string(output.Role), ToolName: output.ToolName, Content: message.Content}, true
	}
	if output.Message == nil {
		return Event{}, true
	}
	return Event{Role: string(output.Role), ToolName: output.ToolName, Content: output.Message.Content}, true
}

// consumeMessageStream 读取并拼接流式消息后关闭 reader，避免把半条消息交给控制面。
func consumeMessageStream(stream *schema.StreamReader[*schema.Message]) (*schema.Message, error) {
	if stream == nil {
		return nil, fmt.Errorf("DeepAgent emitted a nil message stream")
	}
	defer stream.Close()
	var chunks []*schema.Message
	for {
		chunk, err := stream.Recv()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read DeepAgent message stream: %w", err)
		}
		if chunk != nil {
			chunks = append(chunks, chunk)
		}
	}
	if len(chunks) == 0 {
		return schema.AssistantMessage("", nil), nil
	}
	message, err := schema.ConcatMessages(chunks)
	if err != nil {
		return nil, fmt.Errorf("concat DeepAgent message stream: %w", err)
	}
	return message, nil
}

// authFromInterrupt 从 Eino 中断数据提取安全认证请求；无法识别时退化为普通用户输入提示。
func authFromInterrupt(info *adk.InterruptInfo) *domain.AuthRequest {
	if info == nil {
		return nil
	}
	if request := authRequestFromValue(info.Data); request != nil {
		return request
	}
	for _, interruptContext := range info.InterruptContexts {
		if interruptContext == nil {
			continue
		}
		if request := authRequestFromValue(interruptContext.Info); request != nil {
			return request
		}
	}
	return &domain.AuthRequest{Kind: "user_input", Message: "The agent is waiting for structured user input."}
}

// authRequestFromValue 兼容值和指针两种中断载荷，并复制结果避免修改 Eino 内部状态。
func authRequestFromValue(value any) *domain.AuthRequest {
	switch request := value.(type) {
	case domain.AuthRequest:
		copyRequest := request
		return &copyRequest
	case *domain.AuthRequest:
		if request == nil {
			return nil
		}
		copyRequest := *request
		return &copyRequest
	default:
		return nil
	}
}

type MemoryCheckpointStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

// NewMemoryCheckpointStore 创建进程内 checkpoint；适合本地演示，重启后不会保留中断状态。
func NewMemoryCheckpointStore() *MemoryCheckpointStore {
	return &MemoryCheckpointStore{data: make(map[string][]byte)}
}

// Get 读取 checkpoint 的副本，避免调用方修改存储中的恢复数据。
func (s *MemoryCheckpointStore) Get(_ context.Context, checkpointID string) ([]byte, bool, error) {
	if s == nil {
		return nil, false, fmt.Errorf("checkpoint store is nil")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.data[checkpointID]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), data...), true, nil
}

// Set 保存 checkpoint 数据的副本；空 ID 会被拒绝以避免不同 Run 互相覆盖。
func (s *MemoryCheckpointStore) Set(_ context.Context, checkpointID string, data []byte) error {
	if s == nil {
		return fmt.Errorf("checkpoint store is nil")
	}
	if checkpointID == "" {
		return fmt.Errorf("checkpoint id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	s.data[checkpointID] = append([]byte(nil), data...)
	return nil
}
