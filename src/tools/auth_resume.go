package tools

import (
	"context"

	"github.com/cloudwego/eino/components/tool"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

// authResumeFromContext 读取认证工具暂停后的结构化控制面响应，并兼容旧 checkpoint 的不透明字符串引用。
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
