package tools

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

type RunContext struct {
	RunID         string
	Identity      domain.Identity
	Scope         domain.Scope
	Credentials   credentials.Store
	CredentialRef credentials.CredentialRef
	// CredentialRefProvider lets a long-lived runtime observe a credential
	// saved while the same Run is paused and resumed.
	CredentialRefProvider func() credentials.CredentialRef
	Events                domain.EventSink
}

func (r RunContext) currentCredentialRef() credentials.CredentialRef {
	if r.CredentialRefProvider != nil {
		if ref := r.CredentialRefProvider(); ref != "" {
			return ref
		}
	}
	return r.CredentialRef
}

func (r RunContext) validate() error {
	if r.RunID == "" {
		return fmt.Errorf("run_id is required")
	}
	if !r.Identity.Valid() {
		return fmt.Errorf("invalid identity %q", r.Identity)
	}
	if r.Scope.TargetHost == "" {
		return fmt.Errorf("scope target host is required")
	}
	return nil
}

type Provider interface {
	Tools(context.Context, RunContext) ([]tool.BaseTool, error)
}

type Registry struct {
	providers []Provider
}

func NewRegistry(providers ...Provider) *Registry {
	return &Registry{providers: append([]Provider(nil), providers...)}
}

func (r *Registry) Tools(ctx context.Context, run RunContext) ([]tool.BaseTool, error) {
	if r == nil {
		return nil, fmt.Errorf("tool registry is nil")
	}
	if err := run.validate(); err != nil {
		return nil, err
	}
	tools := make([]tool.BaseTool, 0)
	names := make(map[string]struct{})
	for _, provider := range r.providers {
		if provider == nil {
			continue
		}
		provided, err := provider.Tools(ctx, run)
		if err != nil {
			return nil, fmt.Errorf("load provider tools: %w", err)
		}
		for _, candidate := range provided {
			if candidate == nil {
				continue
			}
			info, err := candidate.Info(ctx)
			if err != nil {
				return nil, fmt.Errorf("inspect tool: %w", err)
			}
			if info == nil || info.Name == "" {
				return nil, fmt.Errorf("tool provider returned a tool without a name")
			}
			if _, exists := names[info.Name]; exists {
				return nil, fmt.Errorf("duplicate tool name %q", info.Name)
			}
			names[info.Name] = struct{}{}
			tools = append(tools, candidate)
		}
	}
	return tools, nil
}
