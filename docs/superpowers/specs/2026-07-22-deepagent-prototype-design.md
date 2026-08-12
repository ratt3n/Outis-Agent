# Eino DeepAgent 原生效果验证原型

日期：2026-07-22

> 状态（2026-07-23）：本设计的 CLI/config 细节已由当前实现替代：使用 Kingpin 直接解析参数，`cmd/deepAgent/config.yaml` 通过 `go:embed` 作为默认配置，原始事件以 JSON Lines 输出。以 `cmd/deepAgent/main.go` 为准。

## 目标

实现一个最小 CLI，向 Eino ADK DeepAgent 输入一段任务文本，并实时观察未经美化的原生执行事件。这个原型只用于验证 DeepAgent 的提示词、推理循环和工具使用效果，不承担正式项目架构职责。

成功标准：运行一条命令后，DeepAgent 能完成模型—工具—模型循环，并在终端中完整显示模型消息、流式 chunk、工具调用、工具结果和错误。

## 范围

本次只修改 `cmd/deepAgent/main.go`、模型配置示例及 Go 依赖。所有逻辑暂时放在一个 `main` 包中，方便阅读和单步调试。

本次不实现 Graph、AgentNode、业务层、编排层、RunEvent Bus、pi 风格 Renderer、`verbose/debug`、JSON Artifact、上下文压缩、记忆、MCP、Skill 或子 Agent。

## 命令行与配置

调用形式：

```bash
go run ./cmd/deepAgent [--config config/deep-agent.yaml] "任务文本"
```

- 任务由位置参数提供；多个位置参数用空格拼接。
- 配置文件默认是 `config/deep-agent.yaml`，`--config` 可覆盖。
- 不提供任务、配置不可读或配置非法时，打印明确错误并以非零状态退出。

YAML 结构：

```yaml
model:
  api_key_env: OPENAI_API_KEY
  base_url: https://api.openai.com/v1
  name: gpt-5
  reasoning_effort: medium

agent:
  max_iterations: 20

workspace: .
```

真实 API Key 不写入 YAML。程序读取 `api_key_env` 指定的环境变量，并在变量不存在时立即报错。`reasoning_effort` 仅接受空值、`low`、`medium` 或 `high`。

`model.api_key_env` 和 `model.name` 必填；`model.base_url` 可为空。`agent.max_iterations` 为零时使用 20，负数非法；`workspace` 为空时使用 `.`，相对路径以启动 CLI 时的当前目录为基准。

## 运行时组成

依赖版本固定为：

- `github.com/cloudwego/eino v0.9.6`
- `github.com/cloudwego/eino-ext/components/model/openai v0.1.13`
- `github.com/cloudwego/eino-ext/adk/backend/local v0.2.6`
- `gopkg.in/yaml.v3 v3.0.1`

程序依次完成：

1. 解析 CLI 和 YAML，校验模型配置并解析 workspace 的绝对路径。
2. 切换进程当前目录到 workspace。
3. 创建 OpenAI-compatible ChatModel。
4. 创建官方 local backend，并把同一个对象分别注入 `deep.Config.Backend` 和 `deep.Config.StreamingShell`。
5. 调用 `deep.New` 创建 Agent：`Instruction` 留空以使用 Eino 内置提示词；保留 `write_todos`；设置 `WithoutGeneralSubAgent: true`。
6. 用开启 streaming 的 `adk.NewRunner` 执行一条 `schema.UserMessage`。
7. 顺序消费 iterator，直到结束、错误或上下文取消。

DeepAgent 可见的工具共八个：`ls`、`read_file`、`write_file`、`edit_file`、`glob`、`grep`、`execute` 和 `write_todos`。

## 原始事件输出

每个 `AgentEvent` 先打印边界和 `AgentName`、`RunPath`。随后：

- `event.Err`：完整打印并终止运行。
- 流式 `MessageOutput`：逐个接收并打印每个完整 `schema.Message` chunk，最后关闭 stream。
- 非流式 `MessageOutput`：打印完整 `schema.Message`。
- `Action` 或 `CustomizedOutput`：存在时完整打印。

消息使用缩进 JSON 输出，使 role、content、tool calls、tool name、tool call ID 和 tool result 等字段可直接观察。原型不截断内容，也不实现三行摘要。

## 错误与取消

- 配置、模型、backend 或 Agent 初始化失败时直接退出。
- iterator event 或 MessageStream 接收失败时返回错误；MessageStream 无论成功或失败都关闭一次。
- `Ctrl-C` 取消根 context，让模型调用和工具执行尽快停止。
- 所有面向用户的错误写入 stderr；正常事件写入 stdout。

## 安全边界

这是本机调试原型，不是沙箱。workspace 只决定初始当前目录：官方 local backend 接受宿主机绝对路径，Shell 也能通过绝对路径或 `cd ..` 访问 workspace 外部。命令以启动 CLI 的当前用户权限执行，且本原型不设置命令白名单。只应在可信任务和可接受的本机环境中运行。

## 验证

实现后进行三类检查：

1. `go test ./...`，确认全部包能够编译。
2. 用缺少任务、缺少环境变量及非法 `reasoning_effort` 验证失败路径。
3. 配置有效 API 后运行一个会读取文件并执行简单命令的任务，确认终端依次出现模型 chunk、tool call、tool result 和最终模型消息。
