package tools

import (
	"context"

	"github.com/cloudwego/eino/components/tool"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

// authResumeFromContext reads the structured control-plane response used by
// paused authentication tools. The string fallback keeps older checkpoints
// resumable when they contain only an opaque credential reference.
func authResumeFromContext(ctx context.Context) (isTarget, hasData bool, resume domain.AuthResume) {
	isTarget, hasData, resume = tool.GetResumeContext[domain.AuthResume](ctx)
	if isTarget {
		return isTarget, hasData, resume
	}
	isTarget, hasData, ref := tool.GetResumeContext[string](ctx)
	if isTarget {
		return isTarget, hasData, domain.AuthResume{CredentialRef: ref}
	}
	return false, false, domain.AuthResume{}
}
