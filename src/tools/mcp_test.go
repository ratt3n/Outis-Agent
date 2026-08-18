package tools

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

type fakeMCPClient struct {
	client.MCPClient
	lastCall mcp.CallToolRequest
	calls    int
}

func (f *fakeMCPClient) ListTools(context.Context, mcp.ListToolsRequest) (*mcp.ListToolsResult, error) {
	return &mcp.ListToolsResult{Tools: []mcp.Tool{
		{Name: "allowed_tool", Description: "allowed"},
		{Name: "hidden_tool", Description: "hidden"},
	}}, nil
}

func (f *fakeMCPClient) CallTool(_ context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	f.lastCall = request
	f.calls++
	return mcp.NewToolResultText("ok"), nil
}

func TestMCPProviderConvertsAllowlistedToolsToEinoTools(t *testing.T) {
	provider := NewMCPProvider(&fakeMCPClient{}, []string{"allowed_tool"})
	got, err := provider.Tools(context.Background(), testRunContext(t))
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
	if info.Name != "allowed_tool" {
		t.Fatalf("tool name = %q, want allowed_tool", info.Name)
	}
}

func TestNewConfiguredMCPProviderRequiresOneTransport(t *testing.T) {
	for name, config := range map[string]MCPConfig{
		"empty": {},
		"both":  {SSEURL: "https://mcp.example.com/sse", HTTPURL: "https://mcp.example.com/mcp", StdioCommand: "browser-mcp"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewConfiguredMCPProvider(config); err == nil {
				t.Fatalf("NewConfiguredMCPProvider(%s) unexpectedly succeeded", name)
			}
		})
	}
}

func TestNewConfiguredMCPProviderAcceptsStreamableHTTP(t *testing.T) {
	provider, err := NewConfiguredMCPProvider(MCPConfig{HTTPURL: "https://mcp.example.com/mcp", Allowlist: []string{"browser_navigate"}})
	if err != nil || provider == nil {
		t.Fatalf("NewConfiguredMCPProvider(HTTP) = %v, %v", provider, err)
	}
}

func TestNewConfiguredMCPProviderRequiresToolAllowlist(t *testing.T) {
	if _, err := NewConfiguredMCPProvider(MCPConfig{HTTPURL: "https://mcp.example.com/mcp"}); err == nil {
		t.Fatal("configured MCP provider without a tool allowlist unexpectedly succeeded")
	}
}

func TestMCPProviderPassesRunIdentityAsRequestMetadata(t *testing.T) {
	mcpClient := &fakeMCPClient{}
	provider := NewMCPProvider(mcpClient, []string{"allowed_tool"})
	run := testRunContext(t)
	run.Events = domain.NewMemoryEventStore()
	got, err := provider.Tools(context.Background(), run)
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if _, err := got[0].(interface {
		InvokableRun(context.Context, string, ...tool.Option) (string, error)
	}).InvokableRun(context.Background(), `{}`); err != nil {
		t.Fatalf("InvokableRun: %v", err)
	}
	if got := mcpClient.lastCall.Params.Meta.AdditionalFields["identity"]; got != string(domain.IdentityAnonymous) {
		t.Fatalf("identity metadata = %v, want anonymous", got)
	}
	if got := mcpClient.lastCall.Params.Meta.AdditionalFields["target_host"]; got != "example.com" {
		t.Fatalf("target_host metadata = %v, want example.com", got)
	}
	if events := run.Events.(*domain.MemoryEventStore).EventsForRun(run.RunID); len(events) != 1 || events[0].Kind != domain.EventToolResult {
		t.Fatalf("MCP events = %#v, want one tool result", events)
	}
}

func TestMCPProviderRejectsOutOfScopeURLArgumentsBeforeCall(t *testing.T) {
	mcpClient := &fakeMCPClient{}
	provider := NewMCPProvider(mcpClient, []string{"allowed_tool"})
	got, err := provider.Tools(context.Background(), testRunContext(t))
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	_, err = got[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://evil.example/"}`)
	if err == nil {
		t.Fatal("out-of-scope MCP URL unexpectedly succeeded")
	}
	if mcpClient.calls != 0 {
		t.Fatalf("MCP calls = %d, want zero", mcpClient.calls)
	}
}

func TestMCPProviderRejectsMalformedArgumentsBeforeCall(t *testing.T) {
	mcpClient := &fakeMCPClient{}
	provider := NewMCPProvider(mcpClient, []string{"allowed_tool"})
	got, err := provider.Tools(context.Background(), testRunContext(t))
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	_, err = got[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":`)
	if err == nil {
		t.Fatal("malformed MCP arguments unexpectedly succeeded")
	}
	if mcpClient.calls != 0 {
		t.Fatalf("MCP calls = %d, want zero", mcpClient.calls)
	}
}

func TestConfiguredMCPProviderAllocatesClientPerIdentity(t *testing.T) {
	var created atomic.Int32
	provider := &MCPProvider{
		allowlist: []string{"allowed_tool"},
		factory: func(context.Context) (client.MCPClient, error) {
			created.Add(1)
			return &fakeMCPClient{}, nil
		},
	}
	first := testRunContext(t)
	second := first
	second.Identity = domain.IdentityAccountA
	if _, err := provider.Tools(context.Background(), first); err != nil {
		t.Fatalf("Tools(anonymous): %v", err)
	}
	if _, err := provider.Tools(context.Background(), second); err != nil {
		t.Fatalf("Tools(account_a): %v", err)
	}
	if got := created.Load(); got != 2 {
		t.Fatalf("MCP clients created = %d, want one per identity", got)
	}
}
