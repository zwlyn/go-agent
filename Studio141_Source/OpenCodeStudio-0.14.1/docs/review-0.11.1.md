# Crush 完整源码组织研究与 Studio 0.11.1 架构重构第一阶段

## 范围与复现

- 参考用户上传 `crush-main.zip`，SHA-256 `5b6f3fc3bfe800ce5119aefdef1f4305adcf21b137965559cccfc1971049b463`，源码根 `crush-main/`。`go.mod` 声明 Go 1.27.4；上传归档没有 `.git`，不虚构提交 SHA。许可 `LICENSE.md` 为 FSL-1.1-MIT。仅学习结构与设计，不复制其实现，不引入 Crush、Fantasy 或其依赖。
- Studio 基线 `Studio110_Source.zip`，SHA-256 `16e55503f7761acf2d80613c36fbf2eedea86416ee8815804f89878d735da46b`（若复核以实际归档哈希为准）。
- 使用 Go `parser.ImportsOnly` 遍历整个 Crush 归档的生产 Go 源码，收集目录、文件数、行数和直接内部 import，排除 testdata/vendor；平台构建条件取并集，含生成的 SQL Go 文件。附录 `crush-package-map.csv` 是完整目录清单，`crush-package-map.go.txt` 是独立统计程序。不是逐行审查全部 15 万行，未编译或运行 Crush。

## 1. 真实代码组织，不只是目录

| 目录/模块 | 生产文件 | 生产行数 | 直接内部依赖数（平台并集） | 职责 |
|---|---:|---:|---:|---|
| main.go / internal/cmd | — | — | — | CLI 入口、启动与模式选择 |
| internal/server | 20 | 4391 | 19 | HTTP/SSE/socket 等协议入口 |
| internal/backend | 16 | 3715 | 28 | 工作区、会话、Agent 等与传输无关的操作 |
| internal/app | 6 | 1712 | 32 | 创建服务、组装依赖、生命周期、事件桥接 |
| internal/agent | 36 | 11753 | 35 | Coordinator、SessionAgent、模型/任务执行、压缩、Hooks 包装 |
| internal/agent/tools | 48 | 11399 | 22 | 各工具参数、实现、构造器、MCP 子包 |
| internal/session | 2 | 595 | 3 | 会话元数据、父子关系、待办 |
| internal/message | 4 | 1765 | 4 | 消息、内容块、增量写入及查询 |
| internal/permission | 1 | 562 | 2 | 请求、授权/拒绝、作用域 |
| internal/compaction | 6 | 1525 | 1 | 检查点、估算、裁剪、历史恢复 |
| internal/ledger | 1 | 282 | 2 | 会话记忆账本 |
| internal/pubsub | 2 | 486 | 0 | 泛型事件发布订阅 |
| internal/db | 17 | 3426 | 3 | SQLite、sqlc、迁移、连接及数据目录锁 |
| internal/config | 24 | 7668 | 21 | 配置存储、提供商/模型、权限、MCP/LSP 等配置 |
| internal/hooks | 5 | 917 | 2 | 生命周期事件和钩子执行 |
| internal/terminal | 1 | 274 | 2 | 终端会话 |

Crush 全量：96 个含生产 Go 文件的目录，628 个生产 Go 文件，155300 行（含注释、空白、生成代码），另有 656 个测试 Go 文件（含纯测试目录）。Studio 基线：84 个生产 Go 文件、17932 行、34 个测试文件，全部在根目录 package main。规模与技术需求不同，不能用目录数量评判质量。

### 1.1 关键调用链

`main.go` → `internal/cmd` → server/backend 或本地模式 → `app.New` → `app.initCoderAgent` → `agent.NewCoordinator(CoordinatorOptions)` → `NewSessionAgent(SessionAgentOptions)` → `Run` → 工具与模型调用。

证据：`internal/app/app.go` New（约136行）、initCoderAgent（约872行）；`internal/backend/agent.go` runAgent（约102行），通过 `coord.RunAccepted` 传入接受句柄；`internal/agent/coordinator.go` Coordinator、CoordinatorOptions、buildTools（约1172行）；`internal/agent/agent.go` SessionAgent、SessionAgentOptions、NewSessionAgent、Run（约827行）。不是声称所有入口都经过 server 或 backend。

`app.New` 创建 db.Queries、session.Service、message.Service、history.Service、permission.Service、terminal.Service、filetracker.Service、ledger.Service、LSPManager 等。`CoordinatorOptions` 明确列出依赖；SessionAgent 进一步接收更窄的职责。工具 `NewEditTool` 接收 LSP、permissions、history、filetracker 与 workingDir，而不是整个 App。`fantasy.NewAgentTool` 以参数结构体、调用回调、工具信息建立契约。

### 1.2 工具是独立能力，不是巨大 switch

- `internal/agent/tools/edit.go` 定义 EditParams、EditResponseMetadata、构造器和编辑逻辑；`view.go`、`grep.go`、`bash.go` 各自实现。
- `coordinator.go` buildTools/readTools 组装不同 Agent/能力所需的工具；`hooked_tool.go` 装饰器负责前后 Hooks，`capped_tool.go` 包装工具结果限制与外部存储。通用逻辑可独立测试，不需把所有工具逐一改一遍。
- 不照搬 Hook 预批准行为；Studio 的 MCP/浏览器及 PTY 等特殊审批必须继续显式执行，动态工具不能从包装器绕过权限。

### 1.3 状态与事件是两条链路

`session.Service` 与 `message.Service` 分离；`db/sql/messages.sql` 支持按会话查询和摘要起点，`db/migrations` 负责演进，`db/connect.go` 配置 WAL、busy_timeout、foreign_keys，连接引用计数及可选独占锁。`message/message.go` 的普通流式更新约33ms合并，结构性工具/结束更新同步刷盘，读最新数据需要 Flush/FlushAll。不是所有更新都立即持久化。

`pubsub/broker.go` 有 best-effort、中间状态合并、限时 must-deliver 和 overflow 通知，仍可能丢失事件；不把它当数据库。`app` 的 RunComplete 是确定性结束通知，不能靠 UI 看到一条最终文字推断任务完成。

`permission/permission.go` 的 Service 使用 Request/Grant/Deny、SessionScope、子会话继承及事件，不等于 OS 沙箱。`compaction` 独立处理上下文投影，`session` 持有摘要起始位置及上一次检查点，原始消息仍在。`ledger` 是单独的记忆能力。

### 1.4 不照搬的地方

Crush 也并非完美解耦：agent.go 3474 行，coordinator.go 2619 行，app.go 1078 行，backend.go 1562 行；app 还直接引用 Bubble Tea/UI 样式等；session/message 直接依赖 db，工具也依赖具体 LSP Manager，config 有 21 个内部直接依赖。不是纯六边形架构或每层只有接口。Fantasy、模型目录、MCP SDK、SQLite 驱动、TUI 等为其生态所需；本项目仍需 Go 1.23、单 EXE、WebView2、无新增外部运行时。不要为模仿96个目录引入无用抽象或重写业务。

## 2. Studio 当前耦合根因

基线 `agent.go` 同时含 Provider 数据结构、协议请求/SSE、定义、Agent Loop、审批、路径、工具 dispatch、文件写入。`core.go` 是状态聚合（会话、模型、密钥、MCP、PTY、浏览器、jobs、审批、事件、全局锁）+ JSON 初始化/保存 + HTTP 路由。当前 85 个显式 `func (c *Core)` 方法；新增功能容易获取任何状态。工具 schema (`definitions`/`runtimeTools`) 与 `readTool/writeTool` 权限列表和 `executeWithEvidence` 路由独立维护，漏加任何一处都会出错。实际执行结果仍有字符串前缀分类。主与子 Agent 分别有执行循环。保存全量 JSON 多处位于 `c.mu` 持有期间，随着历史和附件增大，会让审批、并发任务及 UI 同步竞争同一锁；未进行性能基准，风险不是测得的延迟。

## 3. 本轮实际重构：从依赖叶子开始

| 包 | 内容 | 依赖边界 |
|---|---|---|
| internal/spreadsheet | 解析 CSV/XLS/XLSX、GBK 字典、精确十进制、格式、查询、分组/JOIN/核对、表头及 CSV/XLSX 输出 | 只依赖 Go 标准库；Analyze 接受加载回调，工作簿授权在 Core；输出写入权限在 Core，包仅写入调用者提供的 io.Writer |
| internal/eventbus | 泛型 Broker、订阅、退订、并发安全、溢出断开、关闭 | 只依赖 sync；不持有 Core/HTTP；原 SSE 外层事件格式不变 |
| internal/storage | JSON 临时文件写入、fsync、rename | 只依赖标准库；不持有会话或模型；尚非事务数据库，不声称 Windows rename 具有跨崩溃强原子保证 |
| internal/toolengine | 现有 Schema 子集检查 | 只依赖标准库；主/子 Agent 与 MCP 共用检查，未实现完整 Registry/Middleware |
| internal/runcontrol | 重复结果滑动窗口、请求首包/流式等待及取消 | 只依赖标准库；工具白名单、模型配置仍由应用层决定 |

`agent.go` 的剩余职责拆成 `provider_chat.go`、`tool_catalog.go`、`tool_dispatch.go`、`permission_adapter.go`、`workspace_agent.go` 以及主循环。它们仍属于 package main，因此这是为下一阶段迁移做准备，不算已实现独立 Runtime、Provider、Permission 或 Workspace 包。没有通过全局 singleton、无类型 map 或反向 callback 来伪装解耦。

`Core` → 5个叶子包；叶子包不互相 import、不依赖 Core 或 HTTP。表格引擎传入经过授权的工作表加载回调；加载仍按原先左右表顺序发生。会话权限、附加表格归属、导出路径和批准逻辑未移动，原有表格缓存/JSON 字段不变。GBK 字典转移到解析器自己的 go:embed，原始字节一致。事件订阅器拥有自己的锁；关闭 Core 后关闭 broker 订阅，不再要求订阅和退订持有 Core.mu。保留原慢订阅者断开重同步策略，未移植 Crush 的阻塞交付/合并语义。

## 4. 目标迁移路线（未完成部分）

### 阶段2 Tool Engine（最优先）

采用单个 Tool 描述 + Handler 的小接口；注册时绑定工具定义、权限类别、能力可用性和执行器；每轮根据模型、任务、审批模式筛选同一个注册表，用实际暴露的 schema 验证，不从模型输入推断权限。外部动态 MCP 单独作用域，子 Agent 使用显式白名单。统一装饰器次序：取消→参数/工具可用性检查→审批→执行→证据/限长→事件/持久化。对于要求审批后重新验证文件或浏览器状态的工具必须保留二次检查。先迁移无副作用读取，再工作区写入、Shell、MCP/Browser/PTY。采用双轨差分测试，保证旧工具名/JSON/错误消息不变。避免 toolengine 依赖具体 Core 或把全部服务接口塞进一个 Request。

### 阶段3 Session / Message / Permission / Job

先提取领域数据（无 HTTP DTO、无具体平台依赖），定义最小持久化接口、运行时权限请求接口与任务状态机。在 JSON adapter 上验证等价，再评估 SQLite（纯 Go 驱动、Windows x64、自包含约束）；分离会话元数据、消息内容和附件 blob。数据库迁移应可回滚、原始 JSON 只读备份、验证条数/哈希、迁移失败不切换。不要一上来全量迁移持久化。使用 per-session 锁、不可变快照和单写入器；明确消息更新的 flush barrier 和事件顺序，工具副作用检查点必须同步落盘。后台命令和外部工具结果未知时不得自动重放。

### 阶段4 Agent Runtime / Provider / Context

Runtime 依赖自己定义的小接口 ModelClient、ToolExecutor、SessionRepository、PermissionRequester、EventPublisher；不 import WebView2、HTTP、MCP 具体实现。统一主/子 Agent 的执行核心，子 Agent 只改变能力/资源策略；调用方决定并发和模型，保持取消、任务预算、严格验收。Provider 实现负责协议和媒体/推理状态隔离，不操作会话存储。Context 仅接受消息视图、附件引用和预算，不持有整套 Core。不要复制 Crush 的 Fantasy 类型链。

### 阶段5 Application / Transport

把 Core 缩减为 composition root（app），由其构造依赖、生命周期和启动/退出。HTTP/SSE/GUI 适配调用 backend 服务，不能直接触碰存储 map。工作区、Git、浏览器、PTY、MCP、模型目录各由领域包拥有状态及生命周期。以当前 API 回归为契约，必要时新版本号；禁止随意更换已有数据目录。

## 5. 验收与不可夸大的边界

- `go test -race -v ./...` 保留原149个顶层测试（部分移入独立包）并新增7个顶层测试：总156个通过，无 Linux 测试跳过；5个 JS 契约脚本通过。修复移动测试缺失/多余 import 与跨包未键名结构体字面量的 vet 提示，不跳过测试。
- `go vet ./...`、Windows x64 构建、Windows 根测试可执行文件交叉编译、资源校验、源码/发布 ZIP 完整性见 `test-0.11.1.log` 及打包结果。
- 新架构测试检查指定叶子包的生产 Go import，禁止回依赖项目、外部第三方、net/http。真实 Go import cycle 由编译器阻止；这不是对所有未来模块的完备架构检查。
- 尚未运行 Windows 原生 GUI、Strata、真实外部 MCP/浏览器。没有吞吐/内存/实际任务完成率基准，不能声称性能提高。没有迁移 SQLite，没有完整 Runtime/Session/Tool Registry 拆分。旧会话格式保留并运行原回归，未在用户真实历史目录实测。

最终发布校验：20 项内嵌资源（含 GBK 字典和 Loader DLL）逐字节匹配，Windows PE AMD64 头验证通过。
