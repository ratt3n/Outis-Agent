package tools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

func TestHTTPProviderReturnsBoundedEinoToolAndInjectsStoredCookie(t *testing.T) {
	var requests atomic.Int32
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ref, err := store.Save(domain.IdentityAccountA, credentials.Credential{CookieHeader: "session=from-store; theme=dark"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	provider := NewHTTPProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		if got := r.Header.Get("Cookie"); got != "session=from-store; theme=dark" {
			t.Errorf("Cookie header = %q, want stored raw header", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(strings.NewReader("hello from target")),
			Header:     make(http.Header),
			Request:    r,
		}, nil
	})})
	tools, err := provider.Tools(context.Background(), RunContext{
		RunID:         "run-1",
		Identity:      domain.IdentityAccountA,
		Scope:         scope,
		Credentials:   store,
		CredentialRef: ref,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if len(tools) != 1 {
		t.Fatalf("Tools length = %d, want 1", len(tools))
	}
	info, err := tools[0].Info(context.Background())
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if info.Name != "http_request" {
		t.Fatalf("tool name = %q, want http_request", info.Name)
	}

	result, err := tools[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://app.example.com/path"}`)
	if err != nil {
		t.Fatalf("InvokableRun: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(result), &decoded); err != nil {
		t.Fatalf("decode result %q: %v", result, err)
	}
	if decoded["status_code"] != float64(http.StatusOK) {
		t.Fatalf("status_code = %v, want 200", decoded["status_code"])
	}
	if decoded["body_preview"] != "hello from target" {
		t.Fatalf("body_preview = %v, want target body", decoded["body_preview"])
	}
}

func TestHTTPProviderUsesStoredBasicAuth(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ref, err := store.Save(domain.IdentityAccountA, credentials.Credential{Username: "alice", Password: "password-value"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	provider := NewHTTPProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		username, password, ok := r.BasicAuth()
		if !ok || username != "alice" || password != "password-value" {
			t.Errorf("BasicAuth = %q/%q/%v, want alice/password-value/true", username, password, ok)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    r,
		}, nil
	})})
	provided, err := provider.Tools(context.Background(), RunContext{
		RunID:         "run-basic-auth",
		Identity:      domain.IdentityAccountA,
		Scope:         scope,
		Credentials:   store,
		CredentialRef: ref,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if _, err := provided[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://app.example.com/private"}`); err != nil {
		t.Fatalf("InvokableRun: %v", err)
	}
}

func TestHTTPProviderReadsCredentialRefAfterRunResume(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	oldRef, err := store.Save(domain.IdentityAccountA, credentials.Credential{CookieHeader: "session=old"})
	if err != nil {
		t.Fatalf("Save old credential: %v", err)
	}
	newRef, err := store.Save(domain.IdentityAccountA, credentials.Credential{CookieHeader: "session=new"})
	if err != nil {
		t.Fatalf("Save new credential: %v", err)
	}
	provider := NewHTTPProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("Cookie"); got != "session=new" {
			t.Errorf("Cookie = %q, want resumed credential", got)
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
	})})
	provided, err := provider.Tools(context.Background(), RunContext{
		RunID:         "run-resume-credential",
		Identity:      domain.IdentityAccountA,
		Scope:         scope,
		Credentials:   store,
		CredentialRef: oldRef,
		CredentialRefProvider: func() credentials.CredentialRef {
			return newRef
		},
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	if _, err := provided[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://app.example.com/private"}`); err != nil {
		t.Fatalf("InvokableRun: %v", err)
	}
}

func TestHTTPProviderRejectsOutOfScopeHostBeforeNetwork(t *testing.T) {
	var requests atomic.Int32
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Body:       io.NopCloser(strings.NewReader("unexpected")),
			Header:     make(http.Header),
			Request:    r,
		}, nil
	})}

	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	provider := NewHTTPProvider(client)
	tools, err := provider.Tools(context.Background(), RunContext{
		RunID:    "run-1",
		Identity: domain.IdentityAnonymous,
		Scope:    scope,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}

	_, err = tools[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://api.app.example.com/should-not-connect"}`)
	if err == nil {
		t.Fatal("InvokableRun(out-of-scope) unexpectedly succeeded")
	}
	if requests.Load() != 0 {
		t.Fatalf("out-of-scope request reached server %d times", requests.Load())
	}
}

func TestHTTPProviderInterruptsWhenTargetRequiresAuthentication(t *testing.T) {
	var requests atomic.Int32
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	provider := NewHTTPProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{
			StatusCode: http.StatusUnauthorized,
			Status:     "401 Unauthorized",
			Body:       io.NopCloser(strings.NewReader("login required")),
			Header:     make(http.Header),
			Request:    r,
		}, nil
	})})
	tools, err := provider.Tools(context.Background(), RunContext{
		RunID:    "run-1",
		Identity: domain.IdentityAnonymous,
		Scope:    scope,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	_, err = tools[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://app.example.com/login"}`)
	if err == nil {
		t.Fatal("InvokableRun(auth target) unexpectedly succeeded")
	}
	if requests.Load() != 1 {
		t.Fatalf("requests = %d, want 1", requests.Load())
	}
	if !strings.Contains(err.Error(), "password") || !strings.Contains(err.Error(), "cookie") {
		t.Fatalf("interrupt error = %v, want safe auth methods", err)
	}
}

func TestHTTPProviderRejectsOutOfScopeRedirect(t *testing.T) {
	var requests atomic.Int32
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	provider := NewHTTPProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return &http.Response{
			StatusCode: http.StatusFound,
			Status:     "302 Found",
			Header:     http.Header{"Location": []string{"https://api.app.example.com/private"}},
			Body:       io.NopCloser(strings.NewReader("redirect")),
			Request:    r,
		}, nil
	})})
	tools, err := provider.Tools(context.Background(), RunContext{
		RunID:    "run-1",
		Identity: domain.IdentityAnonymous,
		Scope:    scope,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	_, err = tools[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://app.example.com/start"}`)
	if err == nil {
		t.Fatal("InvokableRun(out-of-scope redirect) unexpectedly succeeded")
	}
	if !strings.Contains(err.Error(), "outside exact target host") {
		t.Fatalf("redirect error = %v", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("round trips = %d, want only the initial request", requests.Load())
	}
}

func TestHTTPProviderRechecksAuthenticationWhenStoredCredentialIsRejected(t *testing.T) {
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	ref, err := store.Save(domain.IdentityAccountA, credentials.Credential{CookieHeader: "session=stale"})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	provider := NewHTTPProvider(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Status: "403 Forbidden", Header: make(http.Header), Body: io.NopCloser(strings.NewReader("denied")), Request: r}, nil
	})})
	tools, err := provider.Tools(context.Background(), RunContext{
		RunID: "run-1", Identity: domain.IdentityAccountA, Scope: scope, Credentials: store, CredentialRef: ref,
	})
	if err != nil {
		t.Fatalf("Tools: %v", err)
	}
	_, err = tools[0].(tool.InvokableTool).InvokableRun(context.Background(), `{"url":"https://app.example.com/private"}`)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "authentication") {
		t.Fatalf("stale credential error = %v, want an authentication interrupt", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }
