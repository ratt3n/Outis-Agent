package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

// scopedInvokableTool keeps URL-shaped arguments from an external tool inside
// the Run's exact-host scope. The remote MCP service remains responsible for
// any network activity that is not represented as a URL argument.
type scopedInvokableTool struct {
	inner tool.InvokableTool
	scope domain.Scope
}

func (t *scopedInvokableTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.inner.Info(ctx)
}

func (t *scopedInvokableTool) InvokableRun(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
	if err := validateScopedJSON(t.scope, argumentsInJSON); err != nil {
		return "", fmt.Errorf("MCP tool argument is outside exact target host: %w", err)
	}
	return t.inner.InvokableRun(ctx, argumentsInJSON, opts...)
}

func validateScopedJSON(scope domain.Scope, raw string) error {
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return fmt.Errorf("parse tool arguments: %w", err)
	}
	return validateScopedValue(scope, value)
}

func validateScopedValue(scope domain.Scope, value any) error {
	switch typed := value.(type) {
	case string:
		candidate := strings.TrimSpace(typed)
		if strings.HasPrefix(strings.ToLower(candidate), "http://") || strings.HasPrefix(strings.ToLower(candidate), "https://") {
			return scope.AllowsURL(candidate)
		}
	case []any:
		for _, item := range typed {
			if err := validateScopedValue(scope, item); err != nil {
				return err
			}
		}
	case map[string]any:
		for _, item := range typed {
			if err := validateScopedValue(scope, item); err != nil {
				return err
			}
		}
	}
	return nil
}
