package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

type BrowserSnapshot struct {
	URL        string `json:"url,omitempty"`
	Title      string `json:"title,omitempty"`
	Text       string `json:"text,omitempty"`
	Screenshot string `json:"screenshot,omitempty"`
}

const maxBrowserText = 64 * 1024

// BrowserSession 是 Playwright、Browser MCP 或其他浏览器实现的最小适配接口；会话按身份选择以保持 profile 隔离。
type BrowserSession interface {
	Navigate(context.Context, string) (BrowserSnapshot, error)
	Snapshot(context.Context) (BrowserSnapshot, error)
	Click(context.Context, string) error
	Fill(context.Context, string, string) error
	Wait(context.Context, int) error
	Screenshot(context.Context) (BrowserSnapshot, error)
	Login(context.Context, credentials.Credential) error
}

type BrowserProvider struct {
	sessions map[domain.Identity]BrowserSession
}

// NewBrowserProvider 创建按身份注入会话的浏览器 provider；注入会话的生命周期由调用方负责。
func NewBrowserProvider(sessions map[domain.Identity]BrowserSession) *BrowserProvider {
	copySessions := make(map[domain.Identity]BrowserSession, len(sessions))
	for identity, session := range sessions {
		copySessions[identity] = session
	}
	return &BrowserProvider{sessions: copySessions}
}

// Tools 为当前 Run 暴露导航、快照、点击、普通填写、等待、截图和受控登录工具。
// 普通填写拒绝疑似秘密选择器，所有页面结果都先经过精确 host 校验和文本截断。
func (p *BrowserProvider) Tools(ctx context.Context, run RunContext) ([]tool.BaseTool, error) {
	if p == nil {
		return nil, fmt.Errorf("browser provider is not configured")
	}
	if err := run.validate(); err != nil {
		return nil, err
	}
	session := p.sessions[run.Identity]
	if session == nil {
		return nil, fmt.Errorf("browser session for identity %q is not configured", run.Identity)
	}
	navigate, err := inferBrowserTool("browser_navigate", "Navigate the current identity's isolated browser to an exact-scope URL.", func(ctx context.Context, args browserNavigateArgs) (BrowserSnapshot, error) {
		if err := run.Scope.AllowsURL(args.URL); err != nil {
			return BrowserSnapshot{}, err
		}
		snapshot, err := session.Navigate(ctx, args.URL)
		snapshot, err = validateBrowserSnapshot(run.Scope, snapshot, err)
		if err == nil {
			err = appendBrowserToolEvent(run, "browser_navigate", map[string]any{
				"url":   snapshot.URL,
				"title": snapshot.Title,
			})
		}
		return snapshot, err
	})
	if err != nil {
		return nil, fmt.Errorf("create browser_navigate tool: %w", err)
	}
	snapshot, err := inferBrowserTool("browser_snapshot", "Return a bounded snapshot of the current browser page.", func(ctx context.Context, _ struct{}) (BrowserSnapshot, error) {
		snapshot, err := session.Snapshot(ctx)
		snapshot, err = validateBrowserSnapshot(run.Scope, snapshot, err)
		if err == nil {
			err = appendBrowserToolEvent(run, "browser_snapshot", map[string]any{
				"url":        snapshot.URL,
				"title":      snapshot.Title,
				"text_bytes": len(snapshot.Text),
			})
		}
		return snapshot, err
	})
	if err != nil {
		return nil, fmt.Errorf("create browser_snapshot tool: %w", err)
	}
	click, err := inferBrowserTool("browser_click", "Click a selector in the current browser page.", func(ctx context.Context, args browserSelectorArgs) (string, error) {
		if strings.TrimSpace(args.Selector) == "" {
			return "", fmt.Errorf("selector is required")
		}
		if err := session.Click(ctx, args.Selector); err != nil {
			return "", err
		}
		if err := validateCurrentBrowserScope(ctx, session, run.Scope); err != nil {
			return "", err
		}
		if err := appendBrowserToolEvent(run, "browser_click", map[string]any{"selector": args.Selector}); err != nil {
			return "", err
		}
		return "clicked", nil
	})
	if err != nil {
		return nil, fmt.Errorf("create browser_click tool: %w", err)
	}
	fill, err := inferBrowserTool("browser_fill", "Fill a non-secret form field in the current browser page.", func(ctx context.Context, args browserFillArgs) (string, error) {
		if strings.TrimSpace(args.Selector) == "" {
			return "", fmt.Errorf("selector is required")
		}
		if looksSecretSelector(args.Selector) {
			return "", fmt.Errorf("secret fields must use browser_login")
		}
		if err := session.Fill(ctx, args.Selector, args.Value); err != nil {
			return "", err
		}
		if err := validateCurrentBrowserScope(ctx, session, run.Scope); err != nil {
			return "", err
		}
		if err := appendBrowserToolEvent(run, "browser_fill", map[string]any{"selector": args.Selector}); err != nil {
			return "", err
		}
		return "filled", nil
	})
	if err != nil {
		return nil, fmt.Errorf("create browser_fill tool: %w", err)
	}
	wait, err := inferBrowserTool("browser_wait", "Wait for the current browser page to settle.", func(ctx context.Context, args browserWaitArgs) (string, error) {
		if args.Seconds < 0 || args.Seconds > 120 {
			return "", fmt.Errorf("seconds must be between 0 and 120")
		}
		if err := session.Wait(ctx, args.Seconds); err != nil {
			return "", err
		}
		if err := validateCurrentBrowserScope(ctx, session, run.Scope); err != nil {
			return "", err
		}
		if err := appendBrowserToolEvent(run, "browser_wait", map[string]any{"seconds": args.Seconds}); err != nil {
			return "", err
		}
		return "waited", nil
	})
	if err != nil {
		return nil, fmt.Errorf("create browser_wait tool: %w", err)
	}
	screenshot, err := inferBrowserTool("browser_screenshot", "Capture the current browser viewport as an artifact reference.", func(ctx context.Context, _ struct{}) (BrowserSnapshot, error) {
		snapshot, err := session.Screenshot(ctx)
		snapshot, err = validateBrowserSnapshot(run.Scope, snapshot, err)
		if err == nil {
			err = appendBrowserToolEvent(run, "browser_screenshot", map[string]any{
				"url":        snapshot.URL,
				"screenshot": snapshot.Screenshot,
			})
		}
		return snapshot, err
	})
	if err != nil {
		return nil, fmt.Errorf("create browser_screenshot tool: %w", err)
	}
	login, err := inferBrowserTool("browser_login", "Use the saved credential for the current identity to log in; never put a password or Cookie header in tool arguments.", func(ctx context.Context, _ struct{}) (map[string]any, error) {
		wasInterrupted, _, _ := tool.GetInterruptState[browserLoginState](ctx)
		isTarget, hasResumeData, resume := authResumeFromContext(ctx)
		credentialRef := run.credentialReference()
		manualLogin := false
		if wasInterrupted {
			if !isTarget {
				return nil, tool.StatefulInterrupt(ctx, browserAuthRequest(run.Identity), browserLoginState{})
			}
			if hasResumeData {
				credentialRef = credentials.CredentialRef(resume.CredentialRef)
				manualLogin = resume.ManualLogin
			}
		}
		if credentialRef == "" && !manualLogin && !wasInterrupted {
			return nil, tool.StatefulInterrupt(ctx, browserAuthRequest(run.Identity), browserLoginState{})
		}
		if manualLogin && credentialRef == "" {
			if err := appendBrowserToolEvent(run, "browser_login", map[string]any{"identity": run.Identity, "method": "manual_login"}); err != nil {
				return nil, err
			}
			return map[string]any{"identity": run.Identity, "logged_in": true, "method": "manual_login"}, nil
		}
		credential := credentials.Credential{}
		if credentialRef != "" {
			if run.Credentials == nil {
				return nil, fmt.Errorf("credential store is not configured")
			}
			resolved, err := run.Credentials.Resolve(run.Identity, credentialRef)
			if err != nil {
				return nil, fmt.Errorf("resolve browser credential: %w", err)
			}
			credential = resolved
		}
		if err := session.Login(ctx, credential); err != nil {
			return nil, err
		}
		if err := appendBrowserToolEvent(run, "browser_login", map[string]any{"identity": run.Identity}); err != nil {
			return nil, err
		}
		return map[string]any{"identity": run.Identity, "logged_in": true}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("create browser_login tool: %w", err)
	}
	return []tool.BaseTool{navigate, snapshot, click, fill, wait, screenshot, login}, nil
}

// inferBrowserTool 将带类型参数的处理函数转换成 Eino 工具并自动生成参数 schema。
func inferBrowserTool[I any, O any](name, description string, fn func(context.Context, I) (O, error)) (tool.BaseTool, error) {
	return utils.InferTool[I, O](name, description, fn)
}

type browserNavigateArgs struct {
	URL string `json:"url" jsonschema_description:"Absolute http or https URL on the exact configured host."`
}

type browserSelectorArgs struct {
	Selector string `json:"selector" jsonschema_description:"CSS or text selector."`
}

type browserFillArgs struct {
	Selector string `json:"selector" jsonschema_description:"Non-secret form field selector."`
	Value    string `json:"value" jsonschema_description:"Non-secret field value."`
}

type browserWaitArgs struct {
	Seconds int `json:"seconds" jsonschema_description:"Whole seconds to wait, from 0 to 120."`
}

type browserLoginState struct{}

// browserAuthRequest 构造不携带秘密的认证中断请求，明确密码、原始 Cookie 和手动登录三种方式。
func browserAuthRequest(identity domain.Identity) domain.AuthRequest {
	return domain.AuthRequest{
		Kind:     "browser_authentication",
		Identity: identity,
		Message:  "The browser target requires authentication. Provide a password, raw Cookie header, or finish a manual login in this identity's browser profile.",
		Methods:  []domain.AuthMethod{domain.AuthMethodPassword, domain.AuthMethodCookie, domain.AuthMethodManual},
	}
}

// looksSecretSelector 判断选择器是否可能指向密码、令牌或 Cookie 字段，命中时强制走 browser_login。
func looksSecretSelector(selector string) bool {
	value := strings.ToLower(selector)
	for _, word := range []string{"password", "passwd", "secret", "token", "cookie"} {
		if strings.Contains(value, word) {
			return true
		}
	}
	return false
}

// validateBrowserSnapshot 校验页面 URL 仍在精确目标内，并截断进入 Agent 上下文的页面文本。
func validateBrowserSnapshot(scope domain.Scope, snapshot BrowserSnapshot, err error) (BrowserSnapshot, error) {
	if err != nil {
		return BrowserSnapshot{}, err
	}
	if snapshot.URL != "" {
		if err := scope.AllowsURL(snapshot.URL); err != nil {
			return BrowserSnapshot{}, fmt.Errorf("browser page is outside scope: %w", err)
		}
	}
	if len(snapshot.Text) > maxBrowserText {
		snapshot.Text = snapshot.Text[:maxBrowserText] + "...[truncated]"
	}
	return snapshot, nil
}

// validateCurrentBrowserScope 在点击、填写或等待后重新抓取快照，防止页面导航越出授权主机。
func validateCurrentBrowserScope(ctx context.Context, session BrowserSession, scope domain.Scope) error {
	snapshot, err := session.Snapshot(ctx)
	_, err = validateBrowserSnapshot(scope, snapshot, err)
	return err
}

// appendBrowserToolEvent 记录不含秘密的浏览器工具事件，供实时日志和最简报告复用。
func appendBrowserToolEvent(run RunContext, name string, data map[string]any) error {
	if run.Events == nil {
		return nil
	}
	if data == nil {
		data = make(map[string]any)
	}
	data["tool_name"] = name
	_, err := run.Events.Append(domain.Event{
		RunID:    run.RunID,
		Identity: run.Identity,
		Kind:     domain.EventToolResult,
		Message:  name,
		Data:     data,
	})
	return err
}
