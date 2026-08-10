package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/app"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	"github.com/ratt3n/Outis-Agent/src/domain"
)

type fakeChatModel struct{}

func (fakeChatModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return schema.AssistantMessage("smoke complete", nil), nil
}

func (fakeChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{schema.AssistantMessage("smoke complete", nil)}), nil
}

func (fakeChatModel) BindTools([]*schema.ToolInfo) error { return nil }

func TestAppSmokeCreatesRunServesUIAndCompletesWithFakeModel(t *testing.T) {
	store, err := credentials.NewFileStore(t.TempDir() + "/credentials.json")
	if err != nil {
		t.Fatalf("NewFileStore: %v", err)
	}
	application, err := app.New(context.Background(), app.Config{
		Credentials: store,
		ChatModel:   fakeChatModel{},
		Instruction: "smoke test",
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	handler := application.Server.Handler()
	page := httptest.NewRecorder()
	handler.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/", nil))
	pageData, _ := io.ReadAll(page.Result().Body)
	if page.Code != http.StatusOK || !strings.Contains(string(pageData), "Authorized SRC Agent") {
		t.Fatalf("index response = %d %q", page.Code, pageData)
	}

	createResponse := httptest.NewRecorder()
	handler.ServeHTTP(createResponse, httptest.NewRequest(http.MethodPost, "/api/runs", strings.NewReader(`{"target_host":"app.example.com","identity":"anonymous"}`)))
	var run domain.Run
	if err := json.NewDecoder(createResponse.Result().Body).Decode(&run); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("create status = %d", createResponse.Code)
	}
	startResponse := httptest.NewRecorder()
	handler.ServeHTTP(startResponse, httptest.NewRequest(http.MethodPost, "/api/runs/"+run.ID+"/start", strings.NewReader(`{"input":"observe target"}`)))
	if startResponse.Code != http.StatusAccepted {
		t.Fatalf("start status = %d", startResponse.Code)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		current, err := application.Controller.GetRun(run.ID)
		if err == nil && current.State == domain.RunCompleted {
			return
		}
		time.Sleep(time.Millisecond)
	}
	current, _ := application.Controller.GetRun(run.ID)
	t.Fatalf("run did not complete: %#v", current)
}
