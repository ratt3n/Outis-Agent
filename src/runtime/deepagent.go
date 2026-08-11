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

func (r *Runtime) Start(ctx context.Context, checkpointID, input string) (Stream, error) {
	if r == nil || r.runner == nil {
		return nil, fmt.Errorf("runtime is not configured")
	}
	if checkpointID == "" {
		return nil, fmt.Errorf("checkpoint id is required")
	}
	return &agentStream{iter: r.runner.Run(ctx, []*schema.Message{schema.UserMessage(input)}, adk.WithCheckPointID(checkpointID))}, nil
}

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

func authFromInterrupt(info *adk.InterruptInfo) *domain.AuthRequest {
	if info == nil {
		return nil
	}
	if request, ok := info.Data.(domain.AuthRequest); ok {
		copyRequest := request
		return &copyRequest
	}
	if request, ok := info.Data.(*domain.AuthRequest); ok && request != nil {
		copyRequest := *request
		return &copyRequest
	}
	if request := authRequestFromContexts(info.InterruptContexts); request != nil {
		return request
	}
	if wrapped, ok := info.Data.(*adk.ChatModelAgentInterruptInfo); ok && wrapped != nil && wrapped.Info != nil {
		if request := authRequestFromContexts(wrapped.Info.InterruptContexts); request != nil {
			return request
		}
	}
	return &domain.AuthRequest{Kind: "user_input", Message: "The agent is waiting for structured user input."}
}

func authRequestFromContexts(contexts []*adk.InterruptCtx) *domain.AuthRequest {
	for _, interruptContext := range contexts {
		if interruptContext == nil {
			continue
		}
		if request, ok := interruptContext.Info.(domain.AuthRequest); ok {
			copyRequest := request
			return &copyRequest
		}
		if request, ok := interruptContext.Info.(*domain.AuthRequest); ok && request != nil {
			copyRequest := *request
			return &copyRequest
		}
	}
	return nil
}

type MemoryCheckpointStore struct {
	mu   sync.Mutex
	data map[string][]byte
}

func NewMemoryCheckpointStore() *MemoryCheckpointStore {
	return &MemoryCheckpointStore{data: make(map[string][]byte)}
}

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
