package app

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/tool"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
	"github.com/ratt3n/Outis-Agent/src/tools"
)

func TestRuntimeBuilderPassesEventStoreToHTTPTools(t *testing.T) {
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	events := domain.NewMemoryEventStore()
	scope, err := domain.NewScope("app.example.com")
	if err != nil {
		t.Fatalf("NewScope: %v", err)
	}
	builder := &runtimeBuilder{
		cfg: Config{Credentials: store, EventStore: events},
		registry: tools.NewRegistry(tools.NewHTTPProvider(&http.Client{
			Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("ok")),
				}, nil
			}),
		})),
	}
	run := domain.Run{ID: "run-1", Scope: scope, Identity: domain.IdentityAnonymous}
	got, err := builder.tools(context.Background(), run)
	if err != nil {
		t.Fatalf("tools: %v", err)
	}
	if _, err := got[0].(interface {
		InvokableRun(context.Context, string, ...tool.Option) (string, error)
	}).InvokableRun(context.Background(), `{"url":"https://app.example.com/"}`); err != nil {
		t.Fatalf("invoke HTTP tool: %v", err)
	}
	if len(events.EventsForRun("run-1")) != 1 {
		t.Fatalf("event count = %d, want 1", len(events.EventsForRun("run-1")))
	}
}

func TestNewSharesConfiguredEventStoreWithController(t *testing.T) {
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	events := domain.NewMemoryEventStore()
	application, err := New(context.Background(), Config{
		Credentials: store,
		EventStore:  events,
		ChatModel:   nil,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if application.EventStore != events {
		t.Fatal("App did not retain configured event store")
	}
	run, err := application.Controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if got := events.EventsForRun(run.ID); len(got) != 1 || got[0].Kind != domain.EventRunCreated {
		t.Fatalf("shared event store = %#v, want run.created", got)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }
