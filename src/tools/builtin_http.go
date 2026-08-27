package tools

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

const defaultHTTPBodyLimit = 64 * 1024

type HTTPProvider struct {
	client    *http.Client
	bodyLimit int
}

// NewHTTPProvider 创建 HTTP 发包 provider；未注入客户端时使用带超时的默认客户端。
func NewHTTPProvider(client *http.Client) *HTTPProvider {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return &HTTPProvider{client: client, bodyLimit: defaultHTTPBodyLimit}
}

// Tools 为当前 Run 暴露单个有界 http_request 工具，并把请求交给精确范围和凭据校验。
func (p *HTTPProvider) Tools(ctx context.Context, run RunContext) ([]tool.BaseTool, error) {
	if p == nil || p.client == nil {
		return nil, fmt.Errorf("HTTP provider is not configured")
	}
	if err := run.validate(); err != nil {
		return nil, err
	}
	httpTool, err := utils.InferTool[httpRequestArgs, httpRequestResult](
		"http_request",
		"Send an HTTP request to the configured exact target host and return a bounded response preview.",
		func(ctx context.Context, args httpRequestArgs) (httpRequestResult, error) {
			return p.execute(ctx, run, args)
		},
	)
	if err != nil {
		return nil, fmt.Errorf("create http_request tool: %w", err)
	}
	return []tool.BaseTool{httpTool}, nil
}

type httpRequestArgs struct {
	URL     string            `json:"url" jsonschema_description:"Absolute http or https URL on the configured target host."`
	Method  string            `json:"method,omitempty" jsonschema_description:"HTTP method; defaults to GET."`
	Headers map[string]string `json:"headers,omitempty" jsonschema_description:"Additional non-secret request headers."`
	Body    string            `json:"body,omitempty" jsonschema_description:"Optional request body."`
}

type httpRequestResult struct {
	StatusCode  int    `json:"status_code"`
	Status      string `json:"status"`
	URL         string `json:"url"`
	BodyPreview string `json:"body_preview"`
	Truncated   bool   `json:"truncated"`
}

type httpInterruptState struct {
	Args httpRequestArgs
}

// execute 执行目标主机内的 HTTP 请求；认证失败通过可恢复中断交给用户，不把秘密放进工具参数或事件。
func (p *HTTPProvider) execute(ctx context.Context, run RunContext, args httpRequestArgs) (httpRequestResult, error) {
	wasInterrupted, hasState, state := tool.GetInterruptState[httpInterruptState](ctx)
	credentialRef := run.credentialReference()
	if wasInterrupted {
		if !hasState {
			return httpRequestResult{}, tool.StatefulInterrupt(ctx, domain.AuthRequest{
				Kind:     "http_authentication",
				Identity: run.Identity,
				Message:  "The target requires authentication. Provide a password, raw Cookie header, or finish a manual browser login.",
				Methods:  []domain.AuthMethod{domain.AuthMethodPassword, domain.AuthMethodCookie, domain.AuthMethodManual},
			}, httpInterruptState{Args: args})
		}
		isTarget, hasResumeData, resume := authResumeFromContext(ctx)
		if !isTarget {
			return httpRequestResult{}, tool.StatefulInterrupt(ctx, domain.AuthRequest{
				Kind:     "http_authentication",
				Identity: run.Identity,
				Message:  "Another authentication step is pending for this run.",
				Methods:  []domain.AuthMethod{domain.AuthMethodPassword, domain.AuthMethodCookie, domain.AuthMethodManual},
			}, state)
		}
		args = state.Args
		if hasResumeData {
			credentialRef = credentials.CredentialRef(resume.CredentialRef)
		}
	}
	if err := run.Scope.AllowsURL(args.URL); err != nil {
		return httpRequestResult{}, err
	}
	method := strings.ToUpper(strings.TrimSpace(args.Method))
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, args.URL, strings.NewReader(args.Body))
	if err != nil {
		return httpRequestResult{}, fmt.Errorf("build HTTP request: %w", err)
	}
	for key, value := range args.Headers {
		if strings.EqualFold(key, "cookie") || strings.EqualFold(key, "authorization") {
			continue
		}
		req.Header.Set(key, value)
	}
	if run.Credentials != nil && credentialRef != "" {
		credential, err := run.Credentials.Resolve(run.Identity, credentialRef)
		if err != nil {
			return httpRequestResult{}, fmt.Errorf("resolve HTTP credential: %w", err)
		}
		if credential.Username != "" && credential.Password != "" {
			req.SetBasicAuth(credential.Username, credential.Password)
		}
		if credential.CookieHeader != "" {
			req.Header.Set("Cookie", credential.CookieHeader)
		}
	}
	client := *p.client
	configuredRedirect := client.CheckRedirect
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		if err := run.Scope.AllowsURL(next.URL.String()); err != nil {
			return err
		}
		if configuredRedirect != nil {
			return configuredRedirect(next, via)
		}
		return nil
	}
	response, err := client.Do(req)
	if err != nil {
		return httpRequestResult{}, fmt.Errorf("execute HTTP request: %w", err)
	}
	defer response.Body.Close()
	if response.Request != nil {
		if err := run.Scope.AllowsURL(response.Request.URL.String()); err != nil {
			return httpRequestResult{}, fmt.Errorf("HTTP response is outside scope: %w", err)
		}
	}

	limit := p.bodyLimit
	if limit <= 0 {
		limit = defaultHTTPBodyLimit
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil {
		return httpRequestResult{}, fmt.Errorf("read HTTP response: %w", err)
	}
	truncated := len(body) > limit
	if truncated {
		body = body[:limit]
	}
	result := httpRequestResult{
		StatusCode:  response.StatusCode,
		Status:      response.Status,
		URL:         args.URL,
		BodyPreview: string(body),
		Truncated:   truncated,
	}
	if run.Events != nil {
		if _, err := run.Events.Append(domain.Event{
			RunID:    run.RunID,
			Identity: run.Identity,
			Kind:     domain.EventToolCall,
			Message:  "http_request",
			Data: map[string]any{
				"status_code": result.StatusCode,
				"url":         result.URL,
				"truncated":   result.Truncated,
			},
		}); err != nil {
			return httpRequestResult{}, fmt.Errorf("record HTTP event: %w", err)
		}
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return httpRequestResult{}, tool.StatefulInterrupt(ctx, domain.AuthRequest{
			Kind:     "http_authentication",
			URL:      args.URL,
			Identity: run.Identity,
			Message:  "The target requires authentication. Provide a password, raw Cookie header, or finish a manual browser login.",
			Methods:  []domain.AuthMethod{domain.AuthMethodPassword, domain.AuthMethodCookie, domain.AuthMethodManual},
		}, httpInterruptState{Args: args})
	}
	return result, nil
}
