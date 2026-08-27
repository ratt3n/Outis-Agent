package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"

	einomcp "github.com/cloudwego/eino-ext/components/tool/mcp"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/client/transport"
	"github.com/mark3labs/mcp-go/mcp"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

// MCPProvider 将已启动或按身份懒加载的 MCP 客户端映射为 Eino 工具；Agent 只接收 allowlist 中的工具。
type MCPProvider struct {
	mu             sync.Mutex
	client         client.MCPClient
	clientIdentity domain.Identity
	clients        map[domain.Identity]client.MCPClient
	factory        func(context.Context) (client.MCPClient, error)
	allowlist      []string
}

// NewMCPProvider 创建使用调用方注入 MCP 客户端的 provider；跨身份复用会被拒绝。
func NewMCPProvider(mcpClient client.MCPClient, allowlist []string) *MCPProvider {
	return &MCPProvider{
		client:    mcpClient,
		clients:   make(map[domain.Identity]client.MCPClient),
		allowlist: append([]string(nil), allowlist...),
	}
}

type MCPConfig struct {
	SSEURL        string
	HTTPURL       string
	StdioCommand  string
	StdioArgs     []string
	StdioEnv      []string
	Headers       map[string]string
	Allowlist     []string
	ClientName    string
	ClientVersion string
}

// NewConfiguredMCPProvider 创建 SSE、Streamable HTTP 或 stdio 的懒加载 MCP 连接；UI 启动不依赖外部服务在线。
func NewConfiguredMCPProvider(config MCPConfig) (*MCPProvider, error) {
	config.SSEURL = strings.TrimSpace(config.SSEURL)
	config.HTTPURL = strings.TrimSpace(config.HTTPURL)
	config.StdioCommand = strings.TrimSpace(config.StdioCommand)
	transportCount := 0
	for _, configured := range []string{config.SSEURL, config.HTTPURL, config.StdioCommand} {
		if configured != "" {
			transportCount++
		}
	}
	if transportCount != 1 {
		return nil, fmt.Errorf("configure exactly one of SSEURL, HTTPURL, or StdioCommand")
	}
	if len(config.Allowlist) == 0 {
		return nil, fmt.Errorf("MCP tool allowlist is required")
	}
	if config.ClientName == "" {
		config.ClientName = "authorized-src-agent"
	}
	if config.ClientVersion == "" {
		config.ClientVersion = "0.1"
	}
	return &MCPProvider{
		clients: make(map[domain.Identity]client.MCPClient),
		factory: func(ctx context.Context) (client.MCPClient, error) {
			var mcpClient *client.Client
			var err error
			if config.SSEURL != "" {
				mcpClient, err = client.NewSSEMCPClient(config.SSEURL, client.WithHeaders(config.Headers))
				if err != nil {
					return nil, err
				}
				if err := mcpClient.Start(ctx); err != nil {
					return nil, fmt.Errorf("start MCP SSE client: %w", err)
				}
			} else if config.HTTPURL != "" {
				mcpClient, err = client.NewStreamableHttpClient(config.HTTPURL, transport.WithHTTPHeaders(config.Headers))
				if err != nil {
					return nil, err
				}
				if err := mcpClient.Start(ctx); err != nil {
					return nil, fmt.Errorf("start MCP HTTP client: %w", err)
				}
			} else {
				mcpClient, err = client.NewStdioMCPClient(config.StdioCommand, config.StdioEnv, config.StdioArgs...)
				if err != nil {
					return nil, fmt.Errorf("start MCP stdio client: %w", err)
				}
			}
			request := mcp.InitializeRequest{}
			request.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
			request.Params.ClientInfo = mcp.Implementation{Name: config.ClientName, Version: config.ClientVersion}
			if _, err := mcpClient.Initialize(ctx, request); err != nil {
				_ = mcpClient.Close()
				return nil, fmt.Errorf("initialize MCP client: %w", err)
			}
			return mcpClient, nil
		},
		allowlist: append([]string(nil), config.Allowlist...),
	}, nil
}

// Tools 在 allowlist 范围内加载 MCP 工具，并为每次调用递归检查 URL 是否仍属于精确目标主机。
func (p *MCPProvider) Tools(ctx context.Context, run RunContext) ([]tool.BaseTool, error) {
	if p == nil {
		return nil, fmt.Errorf("MCP provider is not configured")
	}
	if err := run.validate(); err != nil {
		return nil, err
	}
	mcpClient, err := p.ensureClient(ctx, run.Identity)
	if err != nil {
		return nil, err
	}
	result, err := einomcp.GetTools(ctx, &einomcp.Config{
		Cli:          mcpClient,
		ToolNameList: append([]string(nil), p.allowlist...),
		ToolCallResultHandler: func(_ context.Context, name string, result *mcp.CallToolResult) (*mcp.CallToolResult, error) {
			if run.Events != nil {
				if _, appendErr := run.Events.Append(domain.Event{
					RunID:    run.RunID,
					Identity: run.Identity,
					Kind:     domain.EventToolResult,
					Message:  name,
					Data: map[string]any{
						"tool_name":     name,
						"is_error":      result != nil && result.IsError,
						"content_items": contentCount(result),
					},
				}); appendErr != nil {
					return nil, appendErr
				}
			}
			return result, nil
		},
		Meta: &mcp.Meta{AdditionalFields: map[string]any{
			"run_id":      run.RunID,
			"identity":    string(run.Identity),
			"target_host": run.Scope.TargetHost,
		}},
	})
	if err != nil {
		return nil, fmt.Errorf("load MCP tools: %w", err)
	}
	scoped := make([]tool.BaseTool, 0, len(result))
	for _, candidate := range result {
		invokable, ok := candidate.(tool.InvokableTool)
		if !ok {
			return nil, fmt.Errorf("MCP tool %q is not invokable", toolName(candidate))
		}
		scoped = append(scoped, &scopedInvokableTool{inner: invokable, scope: run.Scope})
	}
	return scoped, nil
}

type scopedInvokableTool struct {
	inner tool.InvokableTool
	scope domain.Scope
}

// Info 转发底层 MCP 工具描述，不改变其名称和参数 schema。
func (t *scopedInvokableTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.inner.Info(ctx)
}

// InvokableRun 在调用底层 MCP 工具前校验所有嵌套 URL，阻止工具参数绕过目标范围。
func (t *scopedInvokableTool) InvokableRun(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
	if err := validateMCPArguments(t.scope, argumentsInJSON); err != nil {
		return "", err
	}
	return t.inner.InvokableRun(ctx, argumentsInJSON, opts...)
}

// validateMCPArguments 解析 MCP JSON 参数并递归检查其中可能出现的 URL 字符串。
func validateMCPArguments(scope domain.Scope, raw string) error {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return fmt.Errorf("parse tool arguments: %w", err)
	}
	if err := validateMCPArgumentValue(scope, value); err != nil {
		return fmt.Errorf("MCP tool argument is outside exact target host: %w", err)
	}
	return nil
}

// validateMCPArgumentValue 遍历对象和数组，只对形如 HTTP(S) URL 的字符串执行精确主机校验。
func validateMCPArgumentValue(scope domain.Scope, value any) error {
	switch typed := value.(type) {
	case map[string]any:
		for _, nested := range typed {
			if err := validateMCPArgumentValue(scope, nested); err != nil {
				return err
			}
		}
	case []any:
		for _, nested := range typed {
			if err := validateMCPArgumentValue(scope, nested); err != nil {
				return err
			}
		}
	case string:
		candidate := strings.TrimSpace(typed)
		parsed, err := url.Parse(candidate)
		if err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Hostname() != "" {
			return scope.AllowsURL(candidate)
		}
	}
	return nil
}

// toolName 尽力读取工具名称，用于错误消息；工具描述异常时返回稳定占位符。
func toolName(candidate tool.BaseTool) string {
	if candidate == nil {
		return "<nil>"
	}
	info, err := candidate.Info(context.Background())
	if err != nil || info == nil {
		return "<unknown>"
	}
	return info.Name
}

// contentCount 返回 MCP 结果内容项数量，供不含响应正文的事件摘要使用。
func contentCount(result *mcp.CallToolResult) int {
	if result == nil {
		return 0
	}
	return len(result.Content)
}

// ensureClient 获取指定身份的 MCP 客户端；工厂模式为不同 profile 建立独立连接。
func (p *MCPProvider) ensureClient(ctx context.Context, identity domain.Identity) (client.MCPClient, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.client != nil {
		if p.clientIdentity != "" && p.clientIdentity != identity {
			return nil, fmt.Errorf("injected MCP client cannot be reused across identities; configure a client factory")
		}
		p.clientIdentity = identity
		return p.client, nil
	}
	if p.clients == nil {
		p.clients = make(map[domain.Identity]client.MCPClient)
	}
	if existing, ok := p.clients[identity]; ok {
		return existing, nil
	}
	if p.factory == nil {
		return nil, fmt.Errorf("MCP provider is not configured")
	}
	mcpClient, err := p.factory(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect MCP service: %w", err)
	}
	p.clients[identity] = mcpClient
	return mcpClient, nil
}

// Close 关闭注入或按身份创建的 MCP 客户端，供应用和 Run 终态释放外部进程与连接。
func (p *MCPProvider) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if closer, ok := p.client.(interface{ Close() error }); ok {
		if err := closer.Close(); err != nil {
			return err
		}
	}
	for identity, mcpClient := range p.clients {
		if closer, ok := mcpClient.(interface{ Close() error }); ok {
			if err := closer.Close(); err != nil {
				return fmt.Errorf("close MCP client for %s: %w", identity, err)
			}
		}
	}
	return nil
}
