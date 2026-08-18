package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/app"
	"github.com/ratt3n/Outis-Agent/src/control"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

func TestDemoModelRequestsProtectedFixtureThenFinishes(t *testing.T) {
	model := newDemoModel("http://127.0.0.1:12345/private")

	first, err := model.Generate(context.Background(), []*schema.Message{schema.UserMessage("demo")})
	if err != nil {
		t.Fatalf("first Generate: %v", err)
	}
	if len(first.ToolCalls) != 1 {
		t.Fatalf("first tool calls = %#v, want one call", first.ToolCalls)
	}
	call := first.ToolCalls[0]
	if call.Function.Name != "http_request" || call.Function.Arguments != `{"url":"http://127.0.0.1:12345/private"}` {
		t.Fatalf("first tool call = %#v", call)
	}

	second, err := model.Generate(context.Background(), []*schema.Message{schema.ToolMessage("ok", "demo-call-1")})
	if err != nil {
		t.Fatalf("second Generate: %v", err)
	}
	if second.Content == "" || len(second.ToolCalls) != 0 {
		t.Fatalf("second response = %#v, want final text without tool calls", second)
	}
}

func TestDemoRunPausesForAuthAndResumes(t *testing.T) {
	targetURL := "http://127.0.0.1:18080"
	reportDir := t.TempDir()
	store, err := credentials.NewFileStore(filepath.Join(t.TempDir(), "credentials.json"))
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	application, err := app.New(context.Background(), app.Config{
		Credentials: store,
		ChatModel:   newDemoModel(targetURL + "/private"),
		HTTPClient: &http.Client{Transport: demoRoundTripper(func(request *http.Request) (*http.Response, error) {
			status := http.StatusUnauthorized
			body := "authentication required"
			if request.Header.Get("Cookie") == "demo_session=ok" {
				status = http.StatusOK
				body = `{"fixture":"authorized-src-demo","authenticated":true}`
			}
			return &http.Response{
				StatusCode: status,
				Status:     http.StatusText(status),
				Body:       io.NopCloser(strings.NewReader(body)),
				Header:     make(http.Header),
				Request:    request,
			}, nil
		})},
		ReportDir: reportDir,
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	run, err := application.Controller.CreateRun("127.0.0.1", domain.IdentityAccountA)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := application.Controller.Start(run.ID, "read protected demo page"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !waitForDemoRun(t, application, run.ID, func(run domain.Run) bool {
		return run.Turn.State == domain.TurnWaitingAuth
	}) {
		t.Fatalf("run did not pause for authentication: %#v", mustGetDemoRun(t, application, run.ID))
	}
	if err := application.Controller.SubmitAuth(run.ID, control.AuthInput{CookieHeader: "demo_session=ok"}); err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	if !waitForDemoRun(t, application, run.ID, func(run domain.Run) bool {
		return run.State == domain.RunCompleted
	}) {
		t.Fatalf("run did not complete after authentication: %#v", mustGetDemoRun(t, application, run.ID))
	}
	for _, suffix := range []string{".json", ".md"} {
		if !waitForDemoFile(filepath.Join(reportDir, run.ID+suffix)) {
			t.Fatalf("report %s was not written", suffix)
		}
	}
}

type demoRoundTripper func(*http.Request) (*http.Response, error)

func (f demoRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func waitForDemoFile(path string) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

func waitForDemoRun(t *testing.T, application *app.App, runID string, predicate func(domain.Run) bool) bool {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		run, err := application.Controller.GetRun(runID)
		if err == nil && predicate(run) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func mustGetDemoRun(t *testing.T, application *app.App, runID string) domain.Run {
	t.Helper()
	run, err := application.Controller.GetRun(runID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	return run
}
