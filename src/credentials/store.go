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

// LatestStore is an optional extension used to reuse the most recently saved
// credentials for an identity across runs.
type LatestStore interface {
	Store
	Latest(identity domain.Identity) (CredentialRef, bool, error)
}

// RedactText removes secret material before a value is placed in an event,
// report, or other user-visible channel. Empty values are intentionally
// ignored so that redaction never changes unrelated text.
func RedactText(value string, credential Credential) string {
	return RedactSecrets(value, credential.Password, credential.CookieHeader)
}

// RedactSecrets replaces each non-empty secret with a stable marker before a
// value is exposed through an event, report, error, or other user-visible path.
func RedactSecrets(value string, secrets ...string) string {
	for _, secret := range secrets {
		if strings.TrimSpace(secret) != "" {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
	}
	return value
}
