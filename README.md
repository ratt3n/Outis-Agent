# Outis Agent v0.1

这是一个单一精确域名的授权 SRC 调研骨架：一个 Eino DeepAgent、`anonymous`/`account_a`/`account_b` 三个身份槽位、shell/HTTP/浏览器工具接口、本地对话框和 SSE 实时日志。

## 启动

先运行本地确定性演示（不需要 API key，也不会访问公网）：

```bash
go run ./cmd/demo
```

打开终端输出的 UI 地址，选择 `account_a`，提交 `demo_session=ok`，可以看到认证暂停、恢复、实时事件和报告生成的完整闭环。这个演示目标是进程内 fixture，不代表真实漏洞验证。

再运行真实模型模式（只对你明确授权的精确域名使用）：

```bash
go run ./src
```

`go run ./cmd/src` 也保留为同一个 Web 入口的兼容别名；两者都会持续监听本地地址，不会再静默退出。

打开 `http://127.0.0.1:8080/`，先在左侧“模型设置”填写 API Key、Base URL 和 Model，再填写精确域名并创建 Run。服务启动时不要求 API Key 已存在，因此可以只运行这一条命令打开 Web。也可以用 `--addr`、`--data-dir`、`--api-key-env`、`--base-url` 和 `--model` 覆盖监听地址、数据目录、环境变量名和初始默认值。

模型设置保存在 `settings.json`（权限 0600）；Web 保存的 API Key 优先于 `--api-key-env` 指定的环境变量。API Key 不会进入 Agent 对话、SSE 日志、错误信息或报告。凭据保存在同一数据目录下的 `credentials.json`（权限 0600），报告保存在 `reports/<run-id>.json` 和 `reports/<run-id>.md`。

## 认证

目标返回认证要求时，Run 会进入 `waiting_auth`。UI 可以提交账号/密码、原始 `Cookie` header，或勾选“已手动登录”。密码和 Cookie 只进入 credential store，Agent 消息、SSE 事件和报告只看到认证方式与 opaque reference。后续同一身份的新 Run 会复用最近一次保存的凭据。

## 接入公网 MCP 工具

不需要为每个公网工具重新写 Eino wrapper。直接配置一个明确的 SSE 或 stdio MCP 服务：

```bash
# SSE MCP
go run ./src --mcp-sse https://mcp.example.com/sse \
  --mcp-tools browser_navigate,browser_snapshot

# Streamable HTTP MCP
go run ./src --mcp-http https://mcp.example.com/mcp \
  --mcp-tools browser_navigate,browser_snapshot

# stdio MCP
go run ./src --mcp-stdio browser-mcp \
  --mcp-stdio-args "--headless" \
  --mcp-tools browser_navigate,browser_snapshot
```

配置 MCP 时必须显式填写 `--mcp-tools` allowlist；不传 MCP 参数时不会连接任何外部服务。支持 SSE、Streamable HTTP 和 stdio 三种 MCP 传输。MCP 请求会附带当前 `run_id`、`identity` 和精确 `target_host` metadata，浏览器服务可据此选择独立 profile；URL 形状的工具参数仍会在本地做精确 host 检查。具体浏览器供应商和 profile 生命周期仍由所接入的 MCP 服务负责；本仓库保留了 `BrowserSession` 接口，后续也可以直接注入 Playwright 等实现。

## 验证

```bash
go test ./... -count=1
go vet ./...
```

当前 v0.1 有意未实现子域名资产发现、复杂 SSO、严格容器隔离、多 Agent、完整漏洞类型 prompt 和 POC 生成策略；这些都可以在既有 `ToolRegistry`、Run/Turn、CredentialStore 和报告接口上增量扩展。
