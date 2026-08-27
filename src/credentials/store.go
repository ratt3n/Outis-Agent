package credentials

import (
	"strings"

	"github.com/ratt3n/Outis-Agent/src/domain"
)

type CredentialRef string

type Credential struct {
	Username     string `json:"username,omitempty"`
	Password     string `json:"password,omitempty"`
	CookieHeader string `json:"cookie_header,omitempty"`
}

type Store interface {
	Save(identity domain.Identity, credential Credential) (CredentialRef, error)
	Resolve(identity domain.Identity, ref CredentialRef) (Credential, error)
}

// LatestStore 是可选扩展，用于跨 Run 复用某个隔离身份最近保存的凭据引用。
type LatestStore interface {
	Store
	Latest(identity domain.Identity) (CredentialRef, bool, error)
}

// RedactText 在事件、报告等用户可见通道前移除密码和 Cookie；空秘密会被忽略以避免误伤普通文本。
func RedactText(value string, credential Credential) string {
	return RedactSecrets(value, credential.Password, credential.CookieHeader)
}

// RedactSecrets 在值离开受控边界前用稳定标记替换每个非空秘密，避免日志和错误消息泄露原文。
func RedactSecrets(value string, secrets ...string) string {
	for _, secret := range secrets {
		if strings.TrimSpace(secret) != "" {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
	}
	return value
}
