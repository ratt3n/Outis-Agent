package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ratt3n/Outis-Agent/src/control"
	"github.com/ratt3n/Outis-Agent/src/domain"
	"github.com/ratt3n/Outis-Agent/src/runtime"
	"github.com/ratt3n/Outis-Agent/src/settings"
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
	for _, suffix := range []string{"auth", "stop"} {
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/runs/missing/"+suffix, strings.NewReader(`{"password":"secret"}`)))
		data, _ := io.ReadAll(response.Result().Body)
		if response.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d", suffix, response.Code)
		}
		if strings.Contains(string(data), "secret") {
			t.Fatalf("%s error echoed secret: %s", suffix, data)
		}
	}
}

func TestServerModelSettingsAPIStoresButNeverReturnsAPIKey(t *testing.T) {
	store, err := settings.NewFileStore(filepath.Join(t.TempDir(), "settings.json"), settings.Options{})
	if err != nil {
		t.Fatal(err)
	}
	server, _ := newTestServerWithSettings(t, store)

	get := httptest.NewRecorder()
	server.Handler().ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/settings", nil))
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), "api_key_configured") {
		t.Fatalf("GET settings = %d %s", get.Code, get.Body.String())
	}

	put := httptest.NewRecorder()
	server.Handler().ServeHTTP(put, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"api_key":"sk-never-return","base_url":"https://api.example/v1","model":"model-a"}`)))
	if put.Code != http.StatusOK || strings.Contains(put.Body.String(), "sk-never-return") {
		t.Fatalf("PUT leaked key: %d %s", put.Code, put.Body.String())
	}

	unknown := httptest.NewRecorder()
	server.Handler().ServeHTTP(unknown, httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(`{"unknown":"field"}`)))
	if unknown.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d", unknown.Code)
	}
}

func TestIndexContainsModelSettingsControls(t *testing.T) {
	server, _ := newTestServer(t)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.String()
	for _, marker := range []string{"模型设置", "apiKey", "baseUrl", "modelName", "/api/settings"} {
		if !strings.Contains(body, marker) {
			t.Fatalf("index missing %q", marker)
		}
	}
}

func TestIndexUsesVoidGateVectorMark(t *testing.T) {
	server, _ := newTestServer(t)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	body := recorder.Body.String()
	for _, marker := range []string{
		`data-logo="void-gate"`,
		`viewBox="70 50 145 145"`,
		`aria-label="Void Gate 标志"`,
		`fill="#4094FF"`,
		`fill="#FAAB47"`,
		`x="78" y="58" width="6" height="122"`,
		"οὔτις",
	} {
		if !strings.Contains(body, marker) {
			t.Fatalf("index missing Void Gate mark %q", marker)
		}
	}
	if strings.Contains(body, "logo-orbit") || strings.Contains(body, "logo-gate") {
		t.Fatal("index still contains the hand-drawn approximation instead of the Figma geometry")
	}
}

func newTestServerWithSettings(t *testing.T, store settings.Store) (*Server, *control.Controller) {
	t.Helper()
	controller, err := control.New(control.Config{EngineFactory: fakeFactory{}})
	if err != nil {
		t.Fatalf("New controller: %v", err)
	}
	return NewServer(controller, store), controller
}

func runJSON(t *testing.T, run domain.Run) string {
	t.Helper()
	data, err := json.Marshal(run)
	if err != nil {
		t.Fatalf("marshal run: %v", err)
	}
	return string(data)
}
