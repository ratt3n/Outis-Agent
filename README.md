# Authorized SRC Agent v0.1

这是一个单一精确域名的授权 SRC 调研骨架：一个 Eino DeepAgent、`anonymous`/`account_a`/`account_b` 三个身份槽位、shell/HTTP/浏览器工具接口、本地对话框和 SSE 实时日志。

## 启动

```bash
go run ./src \
  --addr 127.0.0.1:8080 \
  --api-key-env OPENAI_API_KEY \
  --base-url https://openrouter.ai/api/v1 \
  --model openai/gpt-4o-mini
```

打开 `http://127.0.0.1:8080/`，填写一个精确域名后创建 Run。服务只接受 loopback 监听地址；默认数据目录由系统配置目录决定，也可以用 `--data-dir` 指定；凭据保存在该目录下的 `credentials.json`（权限 0600，文件后端当前不加密），报告保存在 `reports/<run-id>.json` 和 `reports/<run-id>.md`。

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

`--mcp-tools` 必须显式填写 allowlist；这样模型不会自行发现服务列出的其他工具。支持 SSE、Streamable HTTP 和 stdio 三种 MCP 传输。MCP 请求会附带当前 `run_id`、`identity` 和精确 `target_host` metadata，并在 URL-shaped 参数进入远端服务前做 exact-host 校验。具体浏览器供应商和 profile 生命周期仍由所接入的 MCP 服务负责；本仓库保留了 `BrowserSession` 接口，后续也可以直接注入 Playwright 等实现。远端 MCP 服务仍需遵守该 metadata/profile 合同；v0.1 不把不受信任的公网 MCP 当作强隔离边界。

## 验证

```bash
go test ./... -count=1
go vet ./...
```

当前 v0.1 有意未实现子域名资产发现、复杂 SSO、严格容器隔离、多 Agent、完整漏洞类型 prompt 和 POC 生成策略；这些都可以在既有 `ToolRegistry`、Run/Turn、CredentialStore 和报告接口上增量扩展。
