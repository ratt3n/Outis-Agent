package runtime

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

type fakeChatModel struct {
	bound []*schema.ToolInfo
}

func (m *fakeChatModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return schema.AssistantMessage("ok", nil), nil
}

func (m *fakeChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("ok", nil)}), nil
}

func (m *fakeChatModel) BindTools(tools []*schema.ToolInfo) error {
	m.bound = append([]*schema.ToolInfo(nil), tools...)
	return nil
}

func TestNewCreatesSingleDeepAgentRuntimeWithTools(t *testing.T) {
	search, err := utils.InferTool[struct{}, string]("search", "test search", func(context.Context, struct{}) (string, error) {
		return "ok", nil
	})
	if err != nil {
		t.Fatalf("InferTool: %v", err)
	}
	model := &fakeChatModel{}
	runtime, err := New(context.Background(), Config{
		ChatModel:     model,
		Tools:         []tool.BaseTool{search},
		MaxIterations: 3,
		Instruction:   "test instruction",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if runtime == nil || runtime.runner == nil || runtime.agent == nil {
		t.Fatal("New returned an incomplete runtime")
	}
	if runtime.checkpoints == nil {
		t.Fatal("New did not configure a checkpoint store")
	}
}

func TestMemoryCheckpointStoreCopiesBytes(t *testing.T) {
	store := NewMemoryCheckpointStore()
	data := []byte("checkpoint")
	if err := store.Set(context.Background(), "run-1", data); err != nil {
		t.Fatalf("Set: %v", err)
	}
	data[0] = 'X'
	got, ok, err := store.Get(context.Background(), "run-1")
	if err != nil || !ok || string(got) != "checkpoint" {
		t.Fatalf("Get = %q, %v, %v", got, ok, err)
	}
}

func TestAuthFromInterruptReadsSafeUserFacingContext(t *testing.T) {
	want := domain.AuthRequest{
		Kind:     "http_authentication",
		Identity: domain.IdentityAccountA,
		Message:  "login required",
	}
	info := &adk.InterruptInfo{
		Data: &adk.ChatModelAgentInterruptInfo{
			Info: &compose.InterruptInfo{
				InterruptContexts: []*compose.InterruptCtx{{
					ID:   "interrupt-1",
					Info: want,
				}},
			},
			Data: []byte("checkpoint may contain secret tool output"),
		},
	}
	got := authFromInterrupt(info)
	if got == nil || got.Kind != want.Kind || got.Identity != want.Identity || got.Message != want.Message {
		t.Fatalf("authFromInterrupt = %#v, want %#v", got, want)
	}
}

func TestAuthFromInterruptNeverStringifiesCheckpointData(t *testing.T) {
	info := &adk.InterruptInfo{Data: &adk.ChatModelAgentInterruptInfo{Data: []byte("secret-checkpoint")}}
	got := authFromInterrupt(info)
	if got == nil || got.Message == "" {
		t.Fatalf("authFromInterrupt = %#v, want safe fallback", got)
	}
	if got.Message == "secret-checkpoint" {
		t.Fatalf("authFromInterrupt leaked checkpoint data: %#v", got)
	}
}
