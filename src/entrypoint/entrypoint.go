// Package entrypoint contains the shared Web server bootstrap used by the
// production command and the compatibility command under cmd/src.
package entrypoint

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
	"github.com/ratt3n/Outis-Agent/src/settings"
	srctools "github.com/ratt3n/Outis-Agent/src/tools"
)

// Options are the command-line options for the local Web server.
type Options struct {
	Address   string
	DataDir   string
	APIKeyEnv string
	BaseURL   string
	ModelName string
	MCP       []srctools.MCPConfig
}

// Parse parses the shared Web server command-line options.
func Parse(args []string) (Options, error) {
	set := flag.NewFlagSet("outis-agent", flag.ContinueOnError)
	set.SetOutput(os.Stderr)
	address := set.String("addr", "127.0.0.1:8080", "本地 Web 服务监听地址")
	dataDir := set.String("data-dir", DefaultDataDir(), "凭据与运行数据目录")
	apiKeyEnv := set.String("api-key-env", "OPENAI_API_KEY", "模型 API key 所在环境变量名")
	baseURL := set.String("base-url", "https://openrouter.ai/api/v1", "OpenAI-compatible API base URL")
	modelName := set.String("model", "openai/gpt-4o-mini", "模型名称")
	mcpSSE := set.String("mcp-sse", "", "可选 MCP SSE URL")
	mcpHTTP := set.String("mcp-http", "", "可选 MCP Streamable HTTP URL")
	mcpStdio := set.String("mcp-stdio", "", "可选 MCP stdio 命令")
	mcpStdioArgs := set.String("mcp-stdio-args", "", "MCP stdio 命令参数，以空格分隔")
	mcpTools := set.String("mcp-tools", "", "MCP 工具 allowlist，以逗号分隔；配置 MCP 时必填")
	if err := set.Parse(args); err != nil {
		return Options{}, err
	}
	if err := ValidateListenAddress(*address); err != nil {
		return Options{}, err
	}
	return Options{
		Address:   *address,
		DataDir:   *dataDir,
		APIKeyEnv: strings.TrimSpace(*apiKeyEnv),
		BaseURL:   strings.TrimSpace(*baseURL),
		ModelName: strings.TrimSpace(*modelName),
		MCP:       configuredMCP(*mcpSSE, *mcpHTTP, *mcpStdio, *mcpStdioArgs, *mcpTools),
	}, nil
}

// Run starts the local Web server and blocks until its context is cancelled
// or the server encounters an error.
func Run(ctx context.Context, args []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	options, err := Parse(args)
	if err != nil {
		return err
	}

	credentialPath := filepath.Join(options.DataDir, "credentials.json")
	store, err := credentials.NewFileStore(credentialPath)
	if err != nil {
		return fmt.Errorf("create credential store: %w", err)
	}
	modelSettings, err := settings.NewFileStore(filepath.Join(options.DataDir, "settings.json"), ModelSettingsOptions(options.APIKeyEnv, options.BaseURL, options.ModelName))
	if err != nil {
		return fmt.Errorf("create model settings store: %w", err)
	}
	application, err := app.New(ctx, app.Config{
		Credentials:   store,
		ReportDir:     filepath.Join(options.DataDir, "reports"),
		ModelSettings: modelSettings,
		Model: app.ModelConfig{
			APIKeyEnv: options.APIKeyEnv,
			BaseURL:   options.BaseURL,
			ModelName: options.ModelName,
		},
		Instruction: "你是授权 SRC 单站点调研 agent。严格只在用户提供的精确域名内工作；使用 shell、HTTP 和浏览器工具记录可复核观察。遇到认证时暂停并等待控制面输入，不要索要或复述密码/Cookie 原文。",
		MCP:         options.MCP,
	})
	if err != nil {
		return fmt.Errorf("create application: %w", err)
	}

	server := &http.Server{
		Addr:              options.Address,
		Handler:           application.Server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	listener, err := net.Listen("tcp", options.Address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", options.Address, err)
	}
	defer listener.Close()

	signalContext, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-signalContext.Done()
		shutdownContext, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownContext)
	}()

	log.Printf("authorized SRC agent UI listening on http://%s", listener.Addr().String())
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		return fmt.Errorf("serve UI: %w", err)
	}
	return nil
}

// ModelSettingsOptions converts startup defaults into the settings store
// options used by a new process.
func ModelSettingsOptions(apiKeyEnv, baseURL, modelName string) settings.Options {
	return settings.Options{
		APIKeyEnv: strings.TrimSpace(apiKeyEnv),
		Defaults: settings.ModelSettings{
			BaseURL:   strings.TrimSpace(baseURL),
			ModelName: strings.TrimSpace(modelName),
		},
	}
}

// DefaultDataDir returns the platform-specific local data directory.
func DefaultDataDir() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "authorized-src-agent")
	}
	return filepath.Join(".", ".authorized-src-agent")
}

// ValidateListenAddress prevents the local control plane from being exposed
// on a non-loopback interface without an authentication layer.
func ValidateListenAddress(address string) error {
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
