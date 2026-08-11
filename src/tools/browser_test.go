package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

type fakeBrowserSession struct {
	credential       credentials.Credential
	loggedIn         bool
	navigateSnapshot BrowserSnapshot
	snapshotResult   BrowserSnapshot
}

func (s *fakeBrowserSession) Navigate(context.Context, string) (BrowserSnapshot, error) {
	if s.navigateSnapshot.URL != "" {
		return s.navigateSnapshot, nil
	}
	return BrowserSnapshot{URL: "https://app.example.com/"}, nil
}

func (s *fakeBrowserSession) Snapshot(context.Context) (BrowserSnapshot, error) {
	if s.snapshotResult.URL != "" {
		return s.snapshotResult, nil
	}
	return BrowserSnapshot{URL: "https://app.example.com/", Text: "dashboard"}, nil
}

func (s *fakeBrowserSession) Click(context.Context, string) error { return nil }

func (s *fakeBrowserSession) Fill(context.Context, string, string) error { return nil }

func (s *fakeBrowserSession) Wait(context.Context, int) error { return nil }

func (s *fakeBrowserSession) Screenshot(context.Context) (BrowserSnapshot, error) {
	return BrowserSnapshot{URL: "https://app.example.com/", Screenshot: "captured"}, nil
}

func (s *fakeBrowserSession) Login(_ context.Context, credential credentials.Credential) error {
	s.credential = credential
	s.loggedIn = true
	return nil
}

func TestBrowserProviderUsesStoredCredentialForAutomaticLogin(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ref, err := store.Save(domain.IdentityAccountA, credentials.Credential{
		Username: "alice",
		Password: "password-value",
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	session := &fakeBrowserSession{}
	provider := NewBrowserProvider(map[domain.Identity]BrowserSession{
		domain.IdentityAccountA: session,
	})
	got, err := provider.Tools(context.Background(), RunContext{
		RunID:         "run-1",
		Identity:      domain.IdentityAccountA,
		Scope:         scope,
		Credentials:   store,
		CredentialRef: ref,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	login := findTool(t, got, "browser_login")
	result, err := login.(tool.InvokableTool).InvokableRun(context.Background(), `{}`)
	if err != nil {
		t.Fatalf("browser_login: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(result), &decoded); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if decoded["logged_in"] != true || !session.loggedIn {
		t.Fatalf("login result/session = %#v/%v", decoded, session.loggedIn)
	}
	if session.credential.Password != "password-value" {
		t.Fatalf("session password = %q, want stored password", session.credential.Password)
	}
}

func TestBrowserProviderRejectsOutOfScopeNavigationRedirect(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	session := &fakeBrowserSession{navigateSnapshot: BrowserSnapshot{URL: "https://api.app.example.com/redirect"}}
	provider := NewBrowserProvider(map[domain.Identity]BrowserSession{
		domain.IdentityAnonymous: session,
	})
	got, err := provider.Tools(context.Background(), RunContext{
		RunID:    "run-1",
		Identity: domain.IdentityAnonymous,
		Scope:    scope,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	_, err = findTool(t, got, "browser_navigate").(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://app.example.com/start"}`)
	if err == nil || !strings.Contains(err.Error(), "outside exact target host") {
		t.Fatalf("navigate error = %v", err)
	}
}

func TestBrowserProviderRechecksScopeAfterClickNavigation(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	provider := NewBrowserProvider(map[domain.Identity]BrowserSession{
		domain.IdentityAnonymous: &fakeBrowserSession{snapshotResult: BrowserSnapshot{URL: "https://evil.example/"}},
	})
	got, err := provider.Tools(context.Background(), RunContext{
		RunID: "run-1", Identity: domain.IdentityAnonymous, Scope: scope,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	_, err = findTool(t, got, "browser_click").(tool.InvokableTool).InvokableRun(context.Background(), `{"selector":"#next"}`)
	if err == nil || !strings.Contains(err.Error(), "outside exact target host") {
		t.Fatalf("click scope error = %v", err)
	}
}

func TestBrowserProviderRecordsToolResultWithoutFieldValues(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	events := domain.NewMemoryEventStore()
	provider := NewBrowserProvider(map[domain.Identity]BrowserSession{
		domain.IdentityAnonymous: &fakeBrowserSession{},
	})
	got, err := provider.Tools(context.Background(), RunContext{
		RunID: "run-1", Identity: domain.IdentityAnonymous, Scope: scope, Events: events,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if _, err := findTool(t, got, "browser_fill").(tool.InvokableTool).InvokableRun(context.Background(), `{"selector":"#q","value":"marker"}`); err != nil {
		t.Fatalf("browser_fill: %v", err)
	}
	logged := events.EventsForRun("run-1")
	if len(logged) != 1 || logged[0].Kind != domain.EventToolResult {
		t.Fatalf("browser events = %#v, want one tool result", logged)
	}
	if strings.Contains(string(mustJSON(t, logged[0])), "marker") {
		t.Fatalf("browser event logged field value: %#v", logged[0])
	}
}

func findTool(t *testing.T, tools []tool.BaseTool, name string) tool.BaseTool {
	t.Helper()
	for _, candidate := range tools {
		info, err := candidate.Info(context.Background())
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if info.Name == name {
			return candidate
		}
	}
	t.Fatalf("tool %q not found", name)
	return nil
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	return data
}
