package control

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
	"github.com/ratt3n/Outis-Agent/src/runtime"
)

type fakeEngine struct {
	mu      sync.Mutex
	starts  []string
	resumes []any
	start   runtime.Stream
	resume  runtime.Stream
	secrets []string
}

func (e *fakeEngine) Start(_ context.Context, _ domain.Run, _, input string) (runtime.Stream, error) {
	e.mu.Lock()
	e.starts = append(e.starts, input)
	stream := e.start
	e.mu.Unlock()
	return stream, nil
}

func (e *fakeEngine) Resume(_ context.Context, _ domain.Run, _, _ string, data any) (runtime.Stream, error) {
	e.mu.Lock()
	e.resumes = append(e.resumes, data)
	stream := e.resume
	e.mu.Unlock()
	return stream, nil
}

func (e *fakeEngine) EventSecrets() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.secrets...)
}

type fakeFactory struct{ engine *fakeEngine }

func (f fakeFactory) New(context.Context, domain.Run) (Engine, error) { return f.engine, nil }

type sliceStream struct {
	mu     sync.Mutex
	events []runtime.Event
	index  int
}

func (s *sliceStream) Next() (runtime.Event, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index >= len(s.events) {
		return runtime.Event{}, false
	}
	event := s.events[s.index]
	s.index++
	return event, true
}

func newControllerForTest(t *testing.T, engine *fakeEngine) (*Controller, *credentials.FileStore) {
	t.Helper()
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	controller, err := New(Config{
		CredentialStore: store,
		EngineFactory:   fakeFactory{engine: engine},
	})
	if err != nil {
		t.Fatalf("New controller: %v", err)
	}
	return controller, store
}

func TestControllerStartsRunAndCompletesWithOrderedEvents(t *testing.T) {
	engine := &fakeEngine{start: &sliceStream{events: []runtime.Event{{Role: "assistant", Content: "done"}}}}
	controller, _ := newControllerForTest(t, engine)
	run, err := controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := controller.Start(run.ID, "inspect the target"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !waitForRun(t, controller, run.ID, func(run domain.Run) bool { return run.State == domain.RunCompleted }) {
		t.Fatal("run did not complete")
	}
	events := controller.Events(run.ID)
	if len(events) < 4 {
		t.Fatalf("events = %#v, want creation/start/message/completion", events)
	}
	foundInput := false
	for _, event := range events {
		if event.Kind == domain.EventMessage && event.Message == "inspect the target" && event.Data["role"] == "user" {
			foundInput = true
		}
	}
	if !foundInput {
		t.Fatalf("events did not record the user input: %#v", events)
	}
	for i := 1; i < len(events); i++ {
		if events[i-1].Sequence >= events[i].Sequence {
			t.Fatalf("event sequences not increasing: %d then %d", events[i-1].Sequence, events[i].Sequence)
		}
	}
}

func TestControllerWaitsForAuthAndResumesWithoutEmittingSecrets(t *testing.T) {
	engine := &fakeEngine{
		start: &sliceStream{events: []runtime.Event{{
			Interrupted: true,
			InterruptID: "interrupt-1",
			Auth: &domain.AuthRequest{
				Kind:     "http_authentication",
				Identity: domain.IdentityAccountA,
				Message:  "login required",
				Methods:  []domain.AuthMethod{domain.AuthMethodPassword, domain.AuthMethodCookie, domain.AuthMethodManual},
			},
		}}},
		resume: &sliceStream{events: []runtime.Event{{Role: "assistant", Content: "authenticated"}}},
	}
	controller, store := newControllerForTest(t, engine)
	run, err := controller.CreateRun("app.example.com", domain.IdentityAccountA)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := controller.Start(run.ID, "open the dashboard"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !waitForRun(t, controller, run.ID, func(run domain.Run) bool { return run.Turn.State == domain.TurnWaitingAuth }) {
		t.Fatal("run did not enter waiting_auth")
	}

	secretPassword := "password-that-must-not-leak"
	secretCookie := "session=must-not-leak"
	if err := controller.SubmitAuth(run.ID, AuthInput{
		Username:     "alice",
		Password:     secretPassword,
		CookieHeader: secretCookie,
	}); err != nil {
		t.Fatalf("SubmitAuth: %v", err)
	}
	if !waitForRun(t, controller, run.ID, func(run domain.Run) bool { return run.State == domain.RunCompleted }) {
		t.Fatal("resumed run did not complete")
	}

	latest, ok, err := store.Latest(domain.IdentityAccountA)
	if err != nil || !ok {
		t.Fatalf("Latest = %q, %v, %v", latest, ok, err)
	}
	credential, err := store.Resolve(domain.IdentityAccountA, latest)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if credential.Password != secretPassword || credential.CookieHeader != secretCookie {
		t.Fatalf("stored credential = %#v", credential)
	}
	if err := controller.record(domain.Event{
		RunID:    run.ID,
		Identity: run.Identity,
		Kind:     domain.EventMessage,
		Message:  secretPassword + " " + secretCookie,
		Data:     map[string]any{"password": secretPassword, "cookie": secretCookie},
	}); err != nil {
		t.Fatalf("record secret-bearing event: %v", err)
	}

	data, err := json.Marshal(controller.Events(run.ID))
	if err != nil {
		t.Fatalf("marshal events: %v", err)
	}
	if strings.Contains(string(data), secretPassword) || strings.Contains(string(data), secretCookie) {
		t.Fatalf("event stream leaked credential: %s", data)
	}
	if len(engine.resumes) != 1 || engine.resumes[0] == nil {
		t.Fatalf("resume data = %#v, want opaque reference", engine.resumes)
	}
	resume, ok := engine.resumes[0].(domain.AuthResume)
	if !ok || resume.CredentialRef == "" || resume.ManualLogin {
		t.Fatalf("resume data = %#v, want structured opaque credential reference", engine.resumes[0])
	}
}

func TestControllerResumesManualLoginWithExplicitSignal(t *testing.T) {
	engine := &fakeEngine{
		start:  &sliceStream{events: []runtime.Event{{Interrupted: true, InterruptID: "interrupt-manual", Auth: &domain.AuthRequest{Kind: "browser_authentication"}}}},
		resume: &sliceStream{events: []runtime.Event{}},
	}
	controller, _ := newControllerForTest(t, engine)
	run, err := controller.CreateRun("app.example.com", domain.IdentityAccountA)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := controller.Start(run.ID, "open the dashboard"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !waitForRun(t, controller, run.ID, func(run domain.Run) bool { return run.Turn.State == domain.TurnWaitingAuth }) {
		t.Fatal("run did not enter waiting_auth")
	}
	if err := controller.SubmitAuth(run.ID, AuthInput{ManualLogin: true}); err != nil {
		t.Fatalf("SubmitAuth(manual): %v", err)
	}
	if len(engine.resumes) != 1 {
		t.Fatalf("resume calls = %#v, want one call", engine.resumes)
	}
	resume, ok := engine.resumes[0].(domain.AuthResume)
	if !ok || !resume.ManualLogin || resume.CredentialRef != "" {
		t.Fatalf("resume data = %#v, want manual-login signal", engine.resumes[0])
	}
}

func TestControllerResumesWaitingUserWithStructuredInput(t *testing.T) {
	engine := &fakeEngine{
		start:  &sliceStream{events: []runtime.Event{{Interrupted: true, InterruptID: "interrupt-input"}}},
		resume: &sliceStream{events: []runtime.Event{}},
	}
	controller, _ := newControllerForTest(t, engine)
	run, err := controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := controller.Start(run.ID, "choose a path"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !waitForRun(t, controller, run.ID, func(run domain.Run) bool { return run.Turn.State == domain.TurnWaitingUser }) {
		t.Fatal("run did not enter waiting_user")
	}
	if err := controller.SubmitUserInput(run.ID, "continue with the read-only path"); err != nil {
		t.Fatalf("SubmitUserInput: %v", err)
	}
	if len(engine.resumes) != 1 || engine.resumes[0] != "continue with the read-only path" {
		t.Fatalf("resume data = %#v, want structured input", engine.resumes)
	}
}

func TestControllerStopCancelsActiveRun(t *testing.T) {
	engine := &fakeEngine{start: &sliceStream{events: []runtime.Event{}}}
	controller, _ := newControllerForTest(t, engine)
	run, err := controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := controller.Start(run.ID, "long task"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := controller.Stop(run.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	got, err := controller.GetRun(run.ID)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.State != domain.RunCanceled || got.Turn.State != domain.TurnCanceled {
		t.Fatalf("run after Stop = %#v", got)
	}
}

func TestControllerEventSinkBroadcastsToolEvents(t *testing.T) {
	controller, _ := newControllerForTest(t, &fakeEngine{})
	run, err := controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	stream, cancel, err := controller.Subscribe(run.ID)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer cancel()
	if _, err := controller.EventSink().Append(domain.Event{
		RunID: run.ID, Identity: run.Identity, Kind: domain.EventToolResult, Message: "tool result",
	}); err != nil {
		t.Fatalf("EventSink.Append: %v", err)
	}
	select {
	case event := <-stream:
		if event.Kind != domain.EventToolResult || event.Message != "tool result" {
			t.Fatalf("event = %#v", event)
		}
	case <-time.After(time.Second):
		t.Fatal("tool event was not broadcast")
	}
}

func TestControllerRedactsEngineSecretsFromErrorsAndEvents(t *testing.T) {
	secret := "sk-engine-secret"
	engine := &fakeEngine{
		secrets: secretSlice(secret),
		start:   &sliceStream{events: []runtime.Event{{Err: fmt.Errorf("upstream rejected Authorization: %s", secret)}}},
	}
	controller, _ := newControllerForTest(t, engine)
	run, err := controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatal(err)
	}
	if err := controller.Start(run.ID, "start"); err != nil && strings.Contains(err.Error(), secret) {
		t.Fatalf("Start returned engine secret: %v", err)
	}
	if !waitForRun(t, controller, run.ID, func(run domain.Run) bool { return run.State == domain.RunFailed }) {
		t.Fatal("run did not fail")
	}
	if _, err := controller.EventSink().Append(domain.Event{RunID: run.ID, Kind: domain.EventMessage, Message: "model echoed " + secret, Data: map[string]any{"content": secret}}); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(controller.Events(run.ID))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("event stream leaked engine secret: %s", data)
	}
}

func secretSlice(value string) []string { return []string{value} }

func TestControllerWritesMinimalReportsWhenRunCompletes(t *testing.T) {
	engine := &fakeEngine{start: &sliceStream{events: []runtime.Event{{Role: "assistant", Content: "observed"}}}}
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	reportDir := t.TempDir()
	controller, err := New(Config{
		CredentialStore: store,
		EngineFactory:   fakeFactory{engine: engine},
		ReportDir:       reportDir,
	})
	if err != nil {
		t.Fatalf("New controller: %v", err)
	}
	run, err := controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if err := controller.Start(run.ID, "observe"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !waitForRun(t, controller, run.ID, func(run domain.Run) bool { return run.State == domain.RunCompleted }) {
		t.Fatal("run did not complete")
	}
	for _, suffix := range []string{".json", ".md"} {
		path := filepath.Join(reportDir, run.ID+suffix)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(path); err == nil {
				break
			}
			time.Sleep(time.Millisecond)
		}
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("report %s missing: %v", suffix, err)
		}
	}
}

func waitForRun(t *testing.T, controller *Controller, runID string, predicate func(domain.Run) bool) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		run, err := controller.GetRun(runID)
		if err == nil && predicate(run) {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}
