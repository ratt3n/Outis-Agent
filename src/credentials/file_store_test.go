package credentials

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ratt3n/Outis-Agent/src/domain"
)

func TestFileStorePersistsCredentialsAndKeepsIdentityIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}

	want := Credential{
		Username:     "alice",
		Password:     "correct horse battery staple",
		CookieHeader: "session=opaque-value; theme=dark",
	}
	ref, err := store.Save(domain.IdentityAccountA, want)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if ref == "" {
		t.Fatal("Save returned an empty credential reference")
	}

	reloaded, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reload FileStore: %v", err)
	}
	got, err := reloaded.Resolve(domain.IdentityAccountA, ref)
	if err != nil {
		t.Fatalf("Resolve(account_a): %v", err)
	}
	if got != want {
		t.Fatalf("Resolve(account_a) = %#v, want %#v", got, want)
	}

	if _, err := reloaded.Resolve(domain.IdentityAccountB, ref); err == nil {
		t.Fatal("Resolve(account_b) unexpectedly accessed account_a credential")
	}
	if _, err := reloaded.Resolve(domain.IdentityAccountA, CredentialRef("missing")); err == nil {
		t.Fatal("Resolve(missing) unexpectedly succeeded")
	}
}

func TestFileStoreRejectsEmptyCredentialsAndUsesPrivateFileMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	if _, err := store.Save(domain.IdentityAccountA, Credential{}); err == nil {
		t.Fatal("Save(empty) unexpectedly succeeded")
	}
	if _, err := store.Save(domain.IdentityAccountA, Credential{Username: "alice"}); err == nil {
		t.Fatal("Save(username-only) unexpectedly succeeded")
	}
	if _, err := store.Save(domain.IdentityAccountA, Credential{CookieHeader: "session=value\r\nX-Injected: yes"}); err == nil {
		t.Fatal("Save(CookieHeader with CRLF) unexpectedly succeeded")
	}

	if _, err := store.Save(domain.IdentityAccountA, Credential{CookieHeader: "session=value"}); err != nil {
		t.Fatalf("Save(cookie): %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("credential file mode = %o, want 600", got)
	}
}

func TestFileStoreReturnsLatestReferencePerIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	first, err := store.Save(domain.IdentityAccountA, Credential{CookieHeader: "first=value"})
	if err != nil {
		t.Fatalf("Save(first): %v", err)
	}
	second, err := store.Save(domain.IdentityAccountA, Credential{CookieHeader: "second=value"})
	if err != nil {
		t.Fatalf("Save(second): %v", err)
	}
	latest, ok, err := store.Latest(domain.IdentityAccountA)
	if err != nil {
		t.Fatalf("Latest: %v", err)
	}
	if !ok || latest != second || latest == first {
		t.Fatalf("Latest = %q, %v; want %q, true", latest, ok, second)
	}

	reloaded, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("reload FileStore: %v", err)
	}
	latest, ok, err = reloaded.Latest(domain.IdentityAccountA)
	if err != nil || !ok || latest != second {
		t.Fatalf("reloaded Latest = %q, %v, %v; want %q, true, nil", latest, ok, err, second)
	}
}

func TestFileStoreRejectsExistingInsecurePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.json")
	store, err := NewFileStore(path)
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	if _, err := store.Save(domain.IdentityAccountA, Credential{CookieHeader: "session=value"}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if _, err := NewFileStore(path); err == nil {
		t.Fatal("NewFileStore(insecure permissions) unexpectedly succeeded")
	}
}

func TestRedactTextRemovesStoredPasswordAndCookie(t *testing.T) {
	credential := Credential{Username: "alice", Password: "pass-value", CookieHeader: "session=cookie-value"}
	got := RedactText("password=pass-value Cookie: session=cookie-value", credential)
	if strings.Contains(got, credential.Password) || strings.Contains(got, credential.CookieHeader) {
		t.Fatalf("RedactText leaked secret: %q", got)
	}
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("RedactText = %q, want redaction marker", got)
	}
}
