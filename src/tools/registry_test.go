package tools

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

type fakeProvider struct {
	name string
}

func (p fakeProvider) Tools(context.Context, RunContext) ([]tool.BaseTool, error) {
	fake, err := utils.InferTool[struct{}, string](
		p.name,
		"test tool",
		func(context.Context, struct{}) (string, error) { return "ok", nil },
	)
	if err != nil {
		return nil, err
	}
	return []tool.BaseTool{fake}, nil
}

func testRunContext(t *testing.T) RunContext {
	t.Helper()
	scope, err := domain.NewScope("example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	return RunContext{RunID: "run-1", Identity: domain.IdentityAnonymous, Scope: scope}
}

func TestRegistryReturnsEinoToolsFromProviders(t *testing.T) {
	registry := NewRegistry(fakeProvider{name: "fake_tool"})
	got, err := registry.Tools(context.Background(), testRunContext(t))
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("Tools length = %d, want 1", len(got))
	}
	info, err := got[0].Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.Name != "fake_tool" {
		t.Fatalf("tool name = %q, want fake_tool", info.Name)
	}
}

func TestRegistryRejectsDuplicateToolNames(t *testing.T) {
	registry := NewRegistry(fakeProvider{name: "duplicate"}, fakeProvider{name: "duplicate"})
	if _, err := registry.Tools(context.Background(), testRunContext(t)); err == nil {
		t.Fatal("Tools with duplicate names unexpectedly succeeded")
	}
}
