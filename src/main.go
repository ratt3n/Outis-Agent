package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ratt3n/Outis-Agent/src/app"
	"github.com/ratt3n/Outis-Agent/src/credentials"
	srctools "github.com/ratt3n/Outis-Agent/src/tools"
)

func main() {
	address := flag.String("addr", "127.0.0.1:8080", "本地 Web 服务监听地址")
	dataDir := flag.String("data-dir", defaultDataDir(), "凭据与运行数据目录")
	apiKeyEnv := flag.String("api-key-env", "OPENAI_API_KEY", "模型 API key 所在环境变量名")
	baseURL := flag.String("base-url", "https://openrouter.ai/api/v1", "OpenAI-compatible API base URL")
	modelName := flag.String("model", "openai/gpt-4o-mini", "模型名称")
	mcpSSE := flag.String("mcp-sse", "", "可选 MCP SSE URL")
	mcpHTTP := flag.String("mcp-http", "", "可选 MCP Streamable HTTP URL")
	mcpStdio := flag.String("mcp-stdio", "", "可选 MCP stdio 命令")
	mcpStdioArgs := flag.String("mcp-stdio-args", "", "MCP stdio 命令参数，以空格分隔")
	mcpTools := flag.String("mcp-tools", "", "MCP 工具 allowlist，以逗号分隔；为空表示服务提供的全部工具")
	flag.Parse()
	if err := validateListenAddress(*address); err != nil {
		log.Fatal(err)
	}

	credentialPath := filepath.Join(*dataDir, "credentials.json")
	store, err := credentials.NewFileStore(credentialPath)
	if err != nil {
		log.Fatalf("create credential store: %v", err)
	}
	application, err := app.New(context.Background(), app.Config{
		Credentials: store,
		ReportDir:   filepath.Join(*dataDir, "reports"),
		Model: app.ModelConfig{
			APIKeyEnv: *apiKeyEnv,
			BaseURL:   *baseURL,
			ModelName: *modelName,
		},
		Instruction: "你是授权 SRC 单站点调研 agent。严格只在用户提供的精确域名内工作；使用 shell、HTTP 和浏览器工具记录可复核观察。遇到认证时暂停并等待控制面输入，不要索要或复述密码/Cookie 原文。",
		MCP:         configuredMCP(*mcpSSE, *mcpHTTP, *mcpStdio, *mcpStdioArgs, *mcpTools),
	})
	if err != nil {
		log.Fatalf("create application: %v", err)
	}
	server := &http.Server{
		Addr:              *address,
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

	log.Printf("authorized SRC agent UI listening on http://%s", *address)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(fmt.Errorf("serve UI: %w", err))
	}
}

func configuredMCP(sseURL, httpURL, stdioCommand, stdioArgs, toolList string) []srctools.MCPConfig {
	if strings.TrimSpace(sseURL) == "" && strings.TrimSpace(httpURL) == "" && strings.TrimSpace(stdioCommand) == "" {
		return nil
	}
	var allowlist []string
	for _, value := range strings.Split(toolList, ",") {
		if value = strings.TrimSpace(value); value != "" {
			allowlist = append(allowlist, value)
		}
	}
	return []srctools.MCPConfig{{
		SSEURL:       sseURL,
		HTTPURL:      httpURL,
		StdioCommand: stdioCommand,
		StdioArgs:    strings.Fields(stdioArgs),
		Allowlist:    allowlist,
	}}
}

func defaultDataDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "authorized-src-agent")
	}
	return filepath.Join(".", ".authorized-src-agent")
}

func validateListenAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", address, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("listen address %q is not loopback; refusing to expose the local UI without authentication", address)
}
