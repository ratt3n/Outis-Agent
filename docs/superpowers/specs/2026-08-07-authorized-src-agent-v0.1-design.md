# 授权 SRC Agent v0.1 设计草稿

## 1. 目标与范围

v0.1 的目标是先跑通一个可重复运行的授权 SRC 单站点闭环：Agent 能够在一个明确的精确域名上进行探索，遇到认证时暂停等待用户，通过匿名或两个隔离账号继续运行，展示对话和实时日志，并产出最简候选结果/报告。

本阶段优先建设通用运行骨架，不实现完整的漏洞类型覆盖、复杂扫描策略或生产级隔离。后续细化功能应尽量通过已有接口和工具注册层增加，而不改动 Agent 主循环、Run/Turn 状态和凭据语义。

## 2. 已冻结的架构决定

### 2.1 Agent Runtime

- 使用 Eino DeepAgent。
- 只使用一个 DeepAgent 循环，v0.1 不引入 Planner/Executor 层级、DAG 或多 Agent 协作。
- 正式控制面入口预留为 `src/main.go`。
- Agent 由控制面创建和运行；Web UI 不直接驱动模型或工具进程。

### 2.2 Run、Turn 与中断

- 一个 Run 可以包含多个 Turn。
- Turn 的基本状态为 `idle`、`running`、`waiting_auth`、`waiting_user`、`completed`、`failed`、`canceled`。
- 工具发现目标需要认证时，工具通过 Eino 的 interrupt/stateful interrupt 机制暂停；控制面把待处理事项展示给 UI，用户提交密码、原始 Cookie 或选择手动登录后恢复同一个 Run。
- 暂停和恢复不通过新建一个独立 Agent 会话实现，避免丢失当前上下文和工具调用位置。

### 2.3 工具调用方式

Agent 侧直接使用 Eino 工具绑定，不建立第二套模型调用协议。

DeepAgent 的 `ToolsConfig` 注册自定义工具，Eino 负责把工具 schema 绑定到 ChatModel，并在模型产生 tool call 后调用 `InvokableTool`/`StreamableTool`。DeepAgent 自带的文件工具和 `execute` 工具仍可由 `Backend`、`StreamingShell` 提供。

在 Eino 工具外只保留一个薄的 `ToolRegistry` 注册层，职责是：

- 从配置加载当前 Run 可用的内置工具和外部工具；
- 优先连接 MCP 服务，并把 MCP 工具转换成 Eino 的 `tool.BaseTool`；
- 没有合适 MCP 服务时，才为 HTTP/SaaS API 写薄的 Eino wrapper；
- CLI 工具继续通过 DeepAgent 的 `execute` 使用，不为每个命令重复造工具；
- 在 `context.Context` 中提供 `run_id`、当前身份、scope 和事件记录器；
- 在调用前后统一记录工具事件，并将大输出交给 RunStore；
- 将凭据解析限制在工具执行层，Agent 只接触不透明的凭据引用或认证状态；
- 让工具实现可以在本地函数、MCP、sidecar 或 container 之间替换，而不改变 Agent 主循环。

因此，“工具调用合同”指的是工具注册、运行上下文和结果/事件语义，不是替换 Eino 的工具绑定。Eino 仍然负责把工具 schema 绑定到 ChatModel，并分发模型的 tool call。

### 2.4 身份与凭据

v0.1 提供三个身份槽位：`anonymous`、`account_a`、`account_b`。

- 每个身份使用独立的浏览器 profile/context、Cookie jar 和运行证据命名空间。
- 密码和 Cookie 跨 Run 持久化保存。
- Cookie 的输入契约保留原始 `Cookie` header；HTTP 工具可以原样注入，浏览器适配器按需要转换为浏览器状态。
- 模型上下文、普通工具返回值、实时日志和 SSE 事件中不出现密码或 Cookie 原文；工具只通过凭据存储接口读取对应身份的秘密。

### 2.5 Scope

v0.1 默认只允许一个精确域名。HTTP 和浏览器工具调用前经过统一 scope policy；子域名、通配符和复杂认证辅助域先不实现，但策略接口保留扩展位置。

Shell 保留运行时安装软件的能力。Shell 的执行后端与目标 HTTP/browser scope 是两个可替换的关注点，初版不把容器、capabilities 或完整网络沙箱策略作为前置工作。

## 3. 初始工具集合

- `execute`：沿用 DeepAgent 的 streaming shell 能力，支持运行时安装和验证工具。
- `http_request`：执行普通 HTTP 发包，使用当前 Run 的身份和凭据引用。
- 浏览器工具：优先通过 MCP 接入；只有没有合适 MCP 服务时，才通过 `BrowserProvider` 接入 Playwright 等本地实现。模型看到的始终是 Eino 工具列表。
- 最简结果记录能力：由控制面或一个后续可替换的 Eino 工具写入候选状态和报告数据。

外部工具按三种来源接入：MCP 服务直接发现并转换为 Eino tools；CLI 通过 `execute` 使用；普通 HTTP/SaaS API 在没有 MCP 时才加薄 wrapper。初版不冻结具体 MCP 服务、浏览器供应商、Playwright 封装方式、容器生命周期或工具参数命名；这些属于实现选择，只要遵守 `ToolRegistry` 和上下文/事件接口即可替换。

## 4. 控制面与 Web UI

`src/main.go` 启动本地 Web 服务。控制面负责创建 Run、注入运行上下文、转发结构化用户输入、保存状态并把事件推送给 UI。

UI v0.1 只需要：

- 对话区：显示用户消息、Agent 消息和认证等待卡片；
- 实时日志区：显示工具调用、耗时、错误、截断提示和简短结果；
- Run 状态和身份选择；
- 认证输入：密码、原始 Cookie 或手动登录完成确认；
- 停止当前 Run。

事件先写入 RunStore，再通过 SSE 推送，避免 UI 连接断开导致运行记录丢失。更复杂的断点续传、历史压缩和完整证据索引后置。

## 5. 可后置的内容

- 通配符和子域名资产流程；
- 完整的 SSO/auth host 建模；
- 多 Agent、规划执行图和任务队列；
- 严格的 tools/browser container 隔离；
- DNS rebinding、复杂重定向、iframe/WebSocket 等边界规则；
- 输出压缩、长输出文件治理和高级报告模板；
- 漏洞类型 prompt、POC 生成器和主动验证策略。

这些内容只要不破坏 DeepAgent 单循环、Run/Turn 中断恢复、ToolRegistry、CredentialStore 和 ScopePolicy 接口，就不需要现在对齐。

## 6. v0.1 验收闭环

1. 启动本地 UI，创建一个精确域名 Run。
2. Agent 使用匿名身份调用 shell、HTTP 和浏览器工具。
3. 页面要求认证时，Run 进入等待状态，UI 能提交密码、原始 Cookie 或手动登录结果。
4. 切换到 `account_a` 或 `account_b` 时使用独立 profile，并能在后续 Run 中复用已保存凭据。
5. UI 实时显示对话和工具日志。
6. Run 结束后生成一个包含目标、身份、观察结果、证据引用和候选状态的最简报告。

## 7. 当前代码状态

现有 DeepAgent demo 已经验证了 Eino 模型—工具—事件循环，并通过 `Backend` 和 `StreamingShell` 注册内置文件/shell 能力；它还没有 HTTP、浏览器、凭据持久化、Web UI 或 SRC 候选模型。v0.1 实现应从这个闭环抽取，而不是继续把功能堆回 demo 单文件。
