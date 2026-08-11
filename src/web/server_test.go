package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ratt3n/Outis-Agent/src/control"
	"github.com/ratt3n/Outis-Agent/src/domain"
	"github.com/ratt3n/Outis-Agent/src/runtime"
)

type fakeEngine struct{}

func (fakeEngine) Start(context.Context, domain.Run, string, string) (runtime.Stream, error) {
	return &sliceStream{}, nil
}

func (fakeEngine) Resume(context.Context, domain.Run, string, string, any) (runtime.Stream, error) {
	return &sliceStream{}, nil
}

type fakeFactory struct{}

func (fakeFactory) New(context.Context, domain.Run) (control.Engine, error) { return fakeEngine{}, nil }

type sliceStream struct{}

func (*sliceStream) Next() (runtime.Event, bool) { return runtime.Event{}, false }

func newTestServer(t *testing.T) (*Server, *control.Controller) {
	t.Helper()
	controller, err := control.New(control.Config{EngineFactory: fakeFactory{}})
	if err != nil {
		t.Fatalf("New controller: %v", err)
	}
	return NewServer(controller), controller
}

func TestServerHealthAndRunCreation(t *testing.T) {
	server, _ := newTestServer(t)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("health status = %d", response.Code)
	}

	body := `{"target_host":"app.example.com","identity":"anonymous"}`
	response = httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(body)))
	if response.Code != http.StatusCreated {
		t.Fatalf("create status = %d", response.Code)
	}
	var run domain.Run
	if err := json.NewDecoder(response.Result().Body).Decode(&run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if run.ID == "" || run.Scope.TargetHost != "app.example.com" {
		t.Fatalf("created run = %#v", run)
	}
	if strings.Contains(runJSON(t, run), "password") {
		t.Fatalf("run response unexpectedly contains credential fields")
	}
}

func TestServerSSEReplaysOrderedEvents(t *testing.T) {
	server, controller := newTestServer(t)
	run, err := controller.CreateRun("app.example.com", domain.IdentityAnonymous)
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	request := httptest.NewRequest(http.MethodGet, "/api/runs/"+run.ID+"/events", nil)
	requestContext, cancel := context.WithCancel(context.Background())
	cancel()
	request = request.WithContext(requestContext)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if !strings.Contains(recorder.Body.String(), "id: 1") {
		t.Fatalf("SSE body = %q", recorder.Body.String())
	}
}

func TestServerRejectsUnknownAuthAndStopRuns(t *testing.T) {
	server, _ := newTestServer(t)
	for _, suffix := range []string{"auth", "input", "stop"} {
		response := httptest.NewRecorder()
		body := `{"password":"secret"}`
		if suffix == "input" {
			body = `{"input":"secret"}`
		}
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs/missing/"+suffix, strings.NewReader(body)))
		data, _ := io.ReadAll(response.Result().Body)
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d", suffix, response.Code)
		}
		if strings.Contains(string(data), "secret") {
			t.Fatalf("%s error echoed secret: %s", suffix, data)
		}
	}
}

func runJSON(t *testing.T, run domain.Run) string {
	t.Helper()
	data, err := json.Marshal(run)
	if err != nil {
		t.Fatalf("marshal run: %v", err)
	}
	return string(data)
}
