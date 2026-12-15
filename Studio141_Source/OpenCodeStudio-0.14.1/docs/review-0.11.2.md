# OpenCode Studio 0.11.2 — Tool Engine 架构重构审查

## 结论

本轮仅针对工具执行架构进行第二阶段重构，以 0.11.1 源码为基线，不增加任何用户工具、不迁移数据库、不修改 HTTP/SSE 接口或会话 JSON 格式。保留既有 Go 1.23 标准库 + WebView2 Loader 单文件交付方式。

最重要的变化是：`internal/toolengine` 从一个参数校验包升级为独立的泛型工具注册、选择、快照、分发与结果规范化引擎。主 Agent 和只读子 Agent 共用该引擎。文件、命令及领域适配器通过消费端窄接口访问服务，不再获得 `*Core`。Core 仍然是这些接口的现有实现，尚未拆成独立领域服务；不把文件拆分或接口封装冒充全部解耦。

## 1. 本次实际检查的源码及取舍

以下均来自用户提供的 ZIP 归档，直接读取关键源码，而非根据项目 README 猜测实现。不宣称逐行审查了这五个仓库。源码中各自不同的框架、授权与工具语义不能直接等同于 Studio。

| 项目 | 实际阅读的路径 | 可借鉴的设计 | 本轮取舍 |
|---|---|---|---|
| Crush | `internal/agent/hooked_tool.go`、`internal/agent/capped_tool.go`、`internal/agent/tools/edit.go` | 装饰工具以组合通用行为；按工具定义类型化参数，构造时注入权限及历史等依赖 | 建立 Go 中间件与窄端口；保留原输出预算及日志；不复制可修改输入、自动批准或执行外部 Hooks 的机制，不复制 FSL 源码 |
| PiG | `agent/tool_execution.go`、`agent/run_tool_call.go`、`agent/agent_loop.go`、`internal/codingagent/tools/tools.go`、`internal/codingagent/settings_default_tools.go` | 准备/执行/结算分离、已执行与未执行区分、工具选择、工具级执行策略、文件变更队列 | 主/子 Agent 共享入口，明确不开放工具和取消结果；暂不启用并行工具，保留原串行检查点和审批；不自动安装外部工具 |
| Whip | `internal/tools/tools.go`、`internal/tools/permission.go`、`internal/daemon/tool_runner.go` | `Tool` 绑定 Def/Run，`hostToolSpec` 记录工具类别及权限信息；工具宿主不依赖模型轮次，权限通过独立 Gate | 将 Schema、权限类别、可用性和 handler 绑定在同一条目，独立执行器无需模型与 Core；不直接移植 daemon、权限持久化或整套 capability 子系统 |
| Eino | `components/tool/interface.go`、`compose/tool_node.go`、`adk/middlewares/filesystem/large_tool_result.go` | 小能力接口、工具节点、中间件组合、结果卸载 | 引入独立泛型 handler/result 及 middleware；保持现有工具输出限制，不另建重复日志存储；不引入图编排框架、流式工具接口或庞大依赖 |
| ADK Go | `tool/tool.go`、`tool/functiontool/function.go`、`internal/llminternal/tools_processor.go` | Toolset、按 invocation 状态筛选、逐轮重新计算集合、泛型函数工具、确认包装 | 固化每轮实际公布的工具 Schema，MCP 动态绑定连接；不引入 genai SDK、不根据反射重建旧 Schema、不照搬确认协议 |

许可证：Crush 上传版为 FSL-1.1-MIT；PiG 为 MIT；Whip、Eino（LICENSE-APACHE）、ADK Go 为 Apache 2.0 系列。此次只学习设计并独立实现，未将这些项目的源码或运行依赖并入 Studio。既有 OpenCode、Microsoft Loader 许可说明保持不变。

### 源码归档 SHA-256（本次实际输入）

- crush-main.zip: `5b6f3fc3bfe800ce5119aefdef1f4305adcf21b137965559cccfc1971049b463`
- PiG-main.zip: `4351987341891b1b26a8e9642313e3bb42755698e1406a8ec985d8458eb00b03`
- whip-main.zip: `c27641ebd139eb066edc3dacb69f22fdc262dfde80e135b6bc2880510032efe7`
- eino-main.zip: `d6f17f74bcfaca4d18e8e54944b5be5deff4197aa455ba6a46f2993a58f8c149`
- adk-go-main.zip: `f2d50cb1fab4557a48293e9071df1e97073237859d5e619fc3073d0ebff879af`

## 2. 0.11.1 的实际架构问题

1. 工具定义在 `tool_catalog.go` 及各功能文件，选择规则在 `workflow.go`，权限类别另在 `readTool`/`writeTool`/`networkTool`，执行分发在 `tool_dispatch.go`。新增工具要同时维护多份名单。
2. `executeRecorded` 自行做校验、状态推断与耗时统计，再进入另一个大的分发函数；子 Agent 又维护单独的工具白名单及文件读取逻辑。
3. 大型 dispatch 混合命令创建、参数解码、文件 IO、网络、表格及其他业务。处理函数可以直接接触 Core 的全部状态。
4. 对每次调用重新遍历工具定义/序列化 Schema。虽然模型已按轮接收工具列表，但未封装不可变、可直接验证的快照；MCP 直接工具在执行时重新按名找连接。
5. 大部分旧工具通过字符串前缀表示状态，普通文本也可能触发误判。

## 3. 0.11.2 实现后的结构

```
internal/toolengine/
  registry.go          Registry / Entry / Policy / Selection / Snapshot
                       Handler / Result / Middleware / Resolver
  schema.go            既有 JSON Schema 子集校验
  registry_test.go     重复注册、权限、快照、中间件、并发等
  schema_test.go       既有校验测试

tool_registry.go       组合各功能的注册条目、统一目录投影
  tool_catalog.go      兼容基础 Schema 与绑定
  basic_tools.go       基础扩展条目
  background.go        Job / Subagent 条目
  basic_worktree.go    Worktree 条目
  network_tools.go     网络工具条目
  terminal_agent.go    PTY 工具条目
  mcp.go               动态目录投影与绑定解析

tool_dispatch.go       运行 scope 组装、可信内部适配、类型转换
 tool_ports.go         11 个窄服务端口，Core 当前提供实现
 tool_files_adapter.go
 tool_command_adapter.go
 tool_feature_adapters.go
tool_execution.go      证据适配、中间件、消息状态格式兼容
agent.go               每轮工具投影及快照，保留检查点/Agent Loop
background.go          子 Agent 复用同一 Registry + Snapshot
```

主要依赖方向：Agent/应用适配器 → `internal/toolengine`；Registry 不导入 Core、HTTP、数据库、WebView2 或其他内部模块。领域适配器消费窄接口，Core 在边界组装服务。具体文件 IO、安全路径、审批、命令日志、表格及浏览器处理仍由原实现负责。新增 AST 约束测试禁止三个适配器文件直接引用 Core，并检查 `toolScope` 不包含 Core 类型；既有独立包导入限制继续有效。

### 3.1 单一注册与投影

注册项包含定义、Policy、Run。34 个既有静态工具全部绑定，MCP 另提供运行时投影。Policy 表示旧版的模式可用性、工作区写入自动审批类别、命令全权自动批准类别、最小上下文、附件/历史/浏览器条件、子 Agent 白名单。启动时拒绝重复工具、缺少执行器、矛盾的只读/写入权限及危险子 Agent 类别。`toolsForMode`、`toolsForSession`、`runtimeTools` 和只读子 Agent 复用相同注册条目；不维护第二套业务白名单。

`ReadOnly` 是兼容旧版的粗粒度可用性分类，不等于无副作用或操作系统沙箱（例如旧版允许只读模式进行结构化提问及会话重命名）。网络工具、文件审批后哈希复核、浏览器元素校验、MCP、PTY 等具体授权仍在对应服务中，未削弱。中间件不是授权决策器。

### 3.2 模型工具执行路径

```
按当前会话/模型构建工具集合
→ 保存当轮 Schema Snapshot + MCP 动态绑定
→ 调用模型
→ 已有 ToolCall 检查点先保存
→ 校验取消状态、公布名单、Schema
→ 解析已注册/动态工具
→ 检查当前执行模式
→ 可信 Go 中间件包裹 handler
→ 工具自身资源级审批/实际操作
→ Result[T] 状态、耗时 + 原有 ToolEvidence
→ 现有 History / DisplayMessage / Diff / 附件持久化
```

快照复制并预编译 Schema，避免每条调用重新构造全部 Schema。模型路径缺快照即失败。`ExecuteTrusted` 仅供现有内部静态适配（例如 shell 转换为 run_command）和历史测试，仍检查取消、模式、实际审批；不能解析动态外部工具。中间件仅在授权的 handler 之后链式包裹，不可由模型注册，不增加用户 Hook、自动批准、隐式重试。当前实际使用 `withExecutionEvidence` 将执行器真实状态带入类型化结果，保留退出码、日志 ID、证据 ID 和媒体。统一 `LegacyStatus` 兼容剩余旧工具的文本错误语义；对已迁移的读文件、目录、搜索、网络及表格查询等正常结果采用明确状态，避免普通文件名/结果内容被当作拒绝或失败。导出等既有文本拒绝接口仍走兼容适配。

### 3.3 子 Agent 与 MCP

子 Agent 的实际注册集合保持 glob_files、grep_text、list_files、read_file 四项。child scope 不注入父任务任何服务端口；文件读取保持只读文本/目录，不转发原生媒体。没有增加子 Agent 权限、并行修改能力或额外模型请求。

每轮 MCP 直接工具随 Schema 投影绑定实际连接身份。若连接断开后重连，旧快照的直接调用被拒绝，要求重新发现，不转发给新服务。`mcp_list`/`mcp_call` 是按设计查询当前服务的目录式通用工具，仍校验当前服务 Schema 并逐次审批；没有把它们绑定到特定服务。既有动态工具数量及预算保持不变。

## 4. 兼容性和实际测试

- 基准：用未经修改的 Studio111_Source.zip 中 0.11.1 源码，临时加入导出测试并实际运行，记录完整工具数组 JSON（包含 Schema、描述、顺序）的 SHA-256。文件 `tests/fixtures/tool-catalog-0.11.1-sha256.json`；复现测试文本 `tests/fixtures/generate-tool-catalog-0.11.1.go.txt`，在旧版源码中临时作为 `_test.go` 运行。覆盖基础工具目录、5种权限模式、是否附表、9种窗口（含阈值前后）、联网开关，共196个场景。0.11.2 全部相同。另检查 Browser/历史可用性与子 Agent 目录。
- `go test -race -count=1 -v ./...` 成功：164个顶层测试通过，其中主包150、独立包14；0失败、0跳过（不把 Windows 专用未编译测试计算在内）。日志 `docs/test-0.11.2.log`。
- 新增8项顶层测试：Registry 3项（重复/缺失/矛盾注册、不可变、授权/中间件/动态解析及取消、并发）、主包5项（196组基准、子 Agent/可选工具、独立只读 adapter 与文本结果状态、MCP 旧连接、架构约束）。保留全部旧测试。
- `go vet ./...` 成功；5个既有 JS 测试脚本及所有 web JS 的 `node --check` 成功，日志 `docs/test-0.11.2-js.log`。
- Windows x64 `CGO_ENABLED=0` 主程序和 Go 测试程序交叉编译成功；发布包内嵌资源核对见发布校验日志。
- 未运行 Windows GUI、实际 Strata 或云端模型、真实第三方 MCP 服务器。原 Linux/受控 HTTP/真实子进程回归测试继续运行。未进行真实任务完成率或性能基准，不能以工具目录测试推断模型推理性能提升。

## 5. 尚未解决及下一阶段

当前内部 Registry 已独立，但 `Entry.Definition` 继续使用旧的 function/parameters map 作为兼容表示；Provider 各协议仍从该表示转换。具体工具服务尚未真正拥有独立状态及锁，Core 仍实现所有窄端口。部分工具使用领域内的二级分支（例如 browser actions、worktree 等），合理的领域分发不需要全部拆成独立顶层工具。具体审批还保留在各领域执行器；JSON Schema 仍是已实现的子集，不是完整 JSON Schema 规范。未改变会话存储方式，不引入可执行 Hooks、统一增量事件、工具并行执行或新 GUI。

下一阶段应拆 Session/Message/Permission/Job 的状态所有权与持久化接口；先建立状态迁移、锁及恢复测试，再移动 Core 业务。避免把所有原 Core 依赖重新封装进万能 `Services` 接口。待服务解耦后，再将具体 handler 逐个迁移到独立领域包，最后拆 Agent Runtime 与 Provider。暂不增加功能，暂不迁移 SQLite。真正的优化目标是独立可测试、最小权限、明确状态所有权，而不是目录数量。
