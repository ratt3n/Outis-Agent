// Command demo starts a local, deterministic demonstration of the authorized
// SRC control loop. It never contacts a public target or a model provider.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
	"github.com/ratt3n/Outis-Agent/src/app"
	"github.com/ratt3n/Outis-Agent/src/credentials"
)

func main() {
	address := flag.String("addr", "127.0.0.1:8080", "本地演示 UI 监听地址")
	dataDir := flag.String("data-dir", ".authorized-src-demo", "演示凭据与报告目录")
	flag.Parse()

	target := newProtectedTarget()
	defer target.Close()

	store, err := credentials.NewFileStore(filepath.Join(*dataDir, "credentials.json"))
	if err != nil {
		log.Fatalf("create demo credential store: %v", err)
	}
	application, err := app.New(context.Background(), app.Config{
		Credentials: store,
		ChatModel:   newDemoModel(target.URL() + "/private"),
		ReportDir:   filepath.Join(*dataDir, "reports"),
		Instruction: "这是本地演示。只观察演示目标，并在认证中断后等待用户输入；不要声称这是公网漏洞验证。",
	})
	if err != nil {
		log.Fatalf("create demo application: %v", err)
	}

	listener, err := net.Listen("tcp", *address)
	if err != nil {
		log.Fatalf("listen on %s: %v", *address, err)
	}
	server := &http.Server{
		Handler:           application.Server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownContext)
	}()

	uiURL := "http://" + listener.Addr().String()
	fmt.Printf("演示 UI: %s/\n", uiURL)
	fmt.Printf("演示目标: %s/private\n", target.URL())
	fmt.Printf("目标主机: %s\n", target.Host())
	fmt.Println("操作：选择 account_a，任务填“读取受保护演示页面”，运行后在认证卡片填入 Cookie: demo_session=ok。")
	fmt.Printf("报告目录: %s\n", filepath.Join(*dataDir, "reports"))
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		log.Fatalf("serve demo UI: %v", err)
	}
}

type protectedTarget struct {
	server *httptest.Server
}

func newProtectedTarget() *protectedTarget {
	return &protectedTarget{server: httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/private" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Cookie") != "demo_session=ok" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="authorized-src-demo"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"fixture":"authorized-src-demo","authenticated":true}`))
	}))}
}

func (t *protectedTarget) URL() string { return t.server.URL }

func (t *protectedTarget) Host() string {
	return t.server.Listener.Addr().(*net.TCPAddr).IP.String()
}

func (t *protectedTarget) Close() { t.server.Close() }

type demoChatModel struct {
	mu        sync.Mutex
	targetURL string
	calls     int
	tools     []*schema.ToolInfo
}

func newDemoModel(targetURL string) *demoChatModel {
	return &demoChatModel{targetURL: targetURL}
}

func (m *demoChatModel) BindTools(tools []*schema.ToolInfo) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tools = append([]*schema.ToolInfo(nil), tools...)
	return nil
}

func (m *demoChatModel) Generate(context.Context, []*schema.Message, ...model.Option) (*schema.Message, error) {
	return m.nextResponse(), nil
}

func (m *demoChatModel) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{m.nextResponse()}), nil
}

func (m *demoChatModel) nextResponse() *schema.Message {
	m.mu.Lock()
	m.calls++
	callNumber := m.calls
	targetURL := m.targetURL
	m.mu.Unlock()
	if callNumber == 1 {
		return schema.AssistantMessage("我先读取受保护演示页面。", []schema.ToolCall{{
			ID:   "demo-call-1",
			Type: "function",
			Function: schema.FunctionCall{
				Name:      "http_request",
				Arguments: fmt.Sprintf(`{"url":%q}`, targetURL),
			},
		}})
	}
	return schema.AssistantMessage("演示完成：认证恢复后已成功读取受保护页面，事件和最简报告已记录。", nil)
}
