# OpenCode Studio 0.11.0 — Go Agent 对照审查与内核优化

## 依据及范围
- 基线：用户提供 `Studio109_Source.zip`（SHA256 `99bab28ea1c1bd04fd422c58aa3980b328d7e8ac0fea0adf426f0df810a3d859`）。
- 主要参考：用户提供 `crush-main.zip`（SHA256 `5b6f3fc3bfe800ce5119aefdef1f4305adcf21b137965559cccfc1971049b463`），该快照 LICENSE 为 FSL-1.1-MIT。仅借鉴架构与设计思想，未引入其代码、依赖、运行时或受限实现。
- 补充在线审查：Eino ADK `adk/runner.go`（https://github.com/cloudwego/eino/blob/main/adk/runner.go），Google ADK Go `agent/agent.go`、`runner/runner.go`、`session/session.go`（https://github.com/google/adk-go）；只检查相关公开模块，不是完整仓库审计。Whip、PiG/pi-go 的 README/文档用于候选项目筛选，未取得其完整源码、未验证性能。

## Crush 源码对照
| 文件 | 关键机制 | Studio 0.10.9 差距 | 本轮处理 |
|---|---|---|---|
| internal/agent/loop_detection.go | 工具调用和实际结果组成步骤指纹，滑动窗口检测 | 只在结束回答时检查待办停滞；重复读文件可以耗尽64轮 | `run_guard.go`：限定本地确定性读取、归一化JSON、忽略调用ID、最近10轮；3次引导，5次停止。主/子Agent生效。 |
| internal/agent/request_guard.go | 首段、流静默、keepalive-only 等分离的请求级预算 | HTTP响应头90秒、全任务超时；读取正文可长期停滞 | 请求级取消原因及有效事件看门狗；三协议；默认300/120秒，可按模型配置；非流式首包总等待；部分流不重放。 |
| internal/db/connect.go、datadirlock.go | SQLite WAL、连接池、进程间锁 | 反复保存全量JSON、只有进程内互斥 | 先做启动主进程的独占文件锁；保留原存储，暂不迁移SQLite。 |
| internal/compaction/checkpoint.go、transcript.go、ledger.go | 确定性压缩元数据、被替换记录及记忆账本 | 原文保留，但模型无法主动回读早期对话 | `read_session_history`：原有记录分页回读；无需重复备份；摘要提示原始记录数。未移植记忆账本。 |
| internal/agent/settle.go | 结束时补齐未回应工具，明确结果状态 | 已保存调用/占位回复；Chat SSE仅DONE也可能执行工具 | 必须存在结束原因才可执行SSE工具，保留原有占位和审批。未完全重写settlement。 |
| internal/agent/hooked_tool.go | 工具前后生命周期钩子 | 仍有大量直接分支、旧工具以字符串前缀判断错误 | 待建立类型化工具接口和中间件，未添加可任意执行的Hooks。 |
| internal/agent/agent_background.go | 阻塞任务超阈值后台化、报告回传 | 后台执行已实现，但父任务不会自动续接 | 后续实现明确订阅与父任务安全恢复；本轮不自动唤醒或扩大权限。 |

## 其它 Go Agent 的架构取舍
- Eino ADK `TypedRunner.Resume/ResumeWithParams`：检查点加载、指定中断地址恢复、类型化异步事件；中断/取消可以保存检查点。Studio 目前仅保留历史、显式续接，不应自动重放未知结果的外部操作。计划将任务ID、步骤ID、审批点、结果状态从聊天文本剥离。无需引入完整图编排框架。
- Google ADK Go `agent/agent.go`：`Run(InvocationContext) iter.Seq2[*session.Event,error]`，前后回调，InvocationContext 的 Session、InvocationID、Branch、IsolationScope；这些适合明确运行边界和审计，而不是把 UI 和核心放在同一个状态对象里。暂不升级 Go 版本或直接引入 SDK。
- Whip、PiG、pi-go：值得后续核对纯 Go 工具循环、轻量 Provider 和扩展架构；只基于公开说明列入候选，不把声明的功能或性能当成已验证事实。完整源码可由用户上传后锁定版本。

## 新版实际行为与限制
- 循环检测只对完整、同序的确定性只读调用批次生效；包含写入、网络、等待、后台任务状态、媒体、拒绝等行为的批次不进入检测。连续或交替重复可被最近10轮窗口捕获，但不保证识别语义等价而参数不同的循环。用户引导重置。阈值固定，误判可能在确需重复读取时发生，用户可显式继续。
- 推理看门狗作用于所有走 completeWithTools 的请求（主/子Agent、摘要和验收）；父任务取消优先。超时不自动重试，以免浪费推理、重复显示部分流或丢失状态；原HTTP有限退避重试及上下文恢复不变。有效文本、思考、工具增量及关键终止事件推进；空心跳不能无限续期。默认300/120秒，模型独立配置0或10–1800秒。连接测试仍有外层90秒超时。对长期不输出有效增量的模型需适当提高等待时间。
- 新进程锁只保护遵守该锁的程序。启动旧版本（<=0.10.9）仍可能绕过；升级前关闭全部旧版。Windows LockFileEx 交叉编译，真实竞争测试在Linux。锁文件不删除，进程退出由OS释放。未把锁作为库级NewCore限制（测试可同时构造多个Core）；程序主进程入口生效。
- 历史工具只针对当前聊天已记录的内容，不提供别的聊天ID参数、模型内部推理、wire协议字段、媒体二进制。列表最多12条、单条最多1500 Unicode字符；返回JSON中包含准确原文片段、后续偏移。当前工具批次不进入结果；历史记录的用户与工具内容可能含敏感信息，切换云模型仍需原有确认。并非加密或自动脱敏方案。上下文窗口>=16K且存在历史时才开放，压缩后的工具定义按实际列表计入预算。没有让旧历史替代当前用户指令。
- 未修改原生浏览器和终端的实现，不宣称Windows CDP或ConPTY实测。原有Go源码仍为单package（当前84个生产Go文件、34个测试文件）。拆分应先引入小接口及契约测试，逐步迁移而不是一次重写。

## 优先级建议（未实施）
1. P0：类型化 ToolResult、统一 ToolExecutor（schema→policy→execute→observe），从工具字符串错误判断逐步迁移；避免破坏现有审批规则。
2. P0：RunID/StepID/ToolCallID 结构化持久化；独立事件记录、恢复点和显式用户续接；对未知副作用永不自动重试。前端断线后按事件序号补读。
3. P0：会话存储拆分、媒体去重、分页；再通过兼容迁移选择纯Go SQLite WAL 或小型日志存储，保留旧JSON备份；不得直接新增未审核第三方依赖。
4. P1：LSP/符号地图、读任务受控并行、后台子Agent结果交付；先验证资源限制和共享工作区冲突。
5. P1：同模型对照评测（真实完成率、工具调用数、总Token、耗时、错误率、提前结束率）；不以功能数量或测试数量代替能力测量。

## 自测
见 `test-0.11.0.log`、`js-0.11.0.log` 和源码 `run_guard_test.go`。使用真实HTTP SSE、Linux文件锁子进程、原有真实文件/Git/PTY及受控模型服务；无真实远端模型调用，未测Windows GUI。新测试曾有误插文本导致编译错误，修复后重新执行。原18轮测试的重复list_files夹具改为18轮真实不同分页请求，另新增重复循环测试，不降低长任务测试标准。
