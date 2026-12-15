# OpenCode Studio 0.11.3 — 状态所有权重构审查

## 目标与基线

以用户上传的 `Studio112_Source.zip` 为实际基线，延续 0.11.2 Tool Engine 重构。不新增工具、界面、第三方依赖，不改变模型协议、API 路由或既有 JSON 字段，不迁移数据库。重点拆分审批、后台任务、会话存储与消息模型，而不是把大 Core 改名。

## 阅读的原始源码与取舍

- `crush-main.zip` / `internal/permission/permission.go`：独立 Service、请求/决策区分、一次性批准的返回值、取消语义。只学习结构；不引入 Crush 的持久批准、Yolo、Sysadmin 或 Hook 自动授权。
- `internal/session/session.go`：会话 CRUD 服务及持久化边界；`internal/message/message.go`：消息服务、延迟合并及终止状态同步提交。保留 Studio 当前会话 JSON 快照和同步关键写入，不引入 Crush 的 33ms 消息合并机制，直到建立独立消息事务。
- `internal/agent/agent_background.go`：前台子任务与后台 dispatch 的生命周期；独立任务标识与归属。未移植自动后台化或父会话自动续接。
- `adk-go-main.zip` / `session/service.go`：面向服务的会话存储接口与兼容性契约；`eino-main.zip` / `adk/runner.go`：中断与检查点恢复边界。仅用于确定后续接口方向，不新增断点自动执行恢复。
- 实现均独立编写；未复制 Crush FSL-1.1-MIT 受限源码，也未依赖这些框架运行时。

## 实际修改

| 独立包 | 所有权及接口 | 原 Core 保留的职责 |
|---|---|---|
| `internal/permission` | `Service.Register/Resolve/List/Pending/CancelSession/Close`、`Ticket.Wait`；独立锁、请求及问答快照、一次性回复和取消 | 检查实际权限模式、联网开关、工作区安全条件，发布原 SSE 事件 |
| `internal/jobs` | `Manager.Launch/Get/List/Cancel/CancelOwner/CountActive/DeleteOwner/Stop/Wait`、`Handle.SetLog`；持久记录、运行配额、独立锁和 WaitGroup、超时与取消、未知状态重启恢复 | 检查聊天存在/归档/移动，选择模型、Shell/子Agent执行函数，管理真实进程、日志与应用事件 |
| `internal/message` | 兼容的显示、模型消息、工具调用、附件及媒体 DTO；`SelectHistory`/`Render` 投影、`InterruptPending` | 主/子 Agent 负责写入历史；当前仍以 Session 为事务边界 |
| `internal/session` | Session、执行策略/队列/检查点 DTO；`Recover`、`DiskCopy`、`Store.Load/Save/Delete`；Core 消费窄 `sessionRepository` 接口 | 内存会话 map、active map、跨服务事务与启动调度 |

依赖方向：`session -> message, storage`；`jobs -> storage`；`permission` 与 `message` 仅标准库。之前的 5 个叶子模块保留原架构约束。所有新包禁止依赖 Core、HTTP 与外部框架。根包兼容别名仅用于逐步迁移，不是新的并行数据类型。

审批等待服务不暴露内部 map/channel，答复校验和消费在同一把锁中完成；取消之后的批准拒绝，答案和请求都是副本。Core 与审批服务锁顺序单向，服务不调用 Core。后台任务取消与完成在 Manager 锁内串行，`Stop` 阻止新任务，`Wait` 在 Core 锁外执行，执行回调与通知在 Manager 锁外。后台工作仍有全局4个并行、每聊天128条记录上限。历史投影仅保留需要的内容、工具参数和媒体数量，不携带推理、签名、媒体二进制或正在执行的工具批次。分页仍遵循原有规则。统一处理运行期 map[string]string 与落盘后 map[string]any 的未完成工具状态。

## 兼容性验证

使用未修改的 0.11.2 源树执行 `TestGenerate113Fixture`（生成代码 `tests/fixtures/generate-session-0.11.2.go.txt`），产生合成 `session-0.11.2.json` 与 `job-0.11.2.json`。新版本测试验证反序列化后原始 JSON 逐字节重序列化一致，并从旧样本启动 Core，保留媒体、签名、队列、摘要；全权模式降级为逐次审批、运行中任务变为 interrupted、不重放。仍运行原 196 组工具目录兼容性基准。原测试访问内部 map/channel 的部分改为消费真实公开服务方法，模拟运行任务的测试改为启动真实受控 Job，不跳过原行为断言。

## 验证与限制

- `go test -race -v ./...`：175 个顶层 Go 测试通过（主包152，独立包23），包括原有164个和新增11个。详见 `test-0.11.3.log`。
- `go vet ./...`：通过。最初发现迁移至其他包后的无字段名结构体字面量警告，已显式添加字段名并重跑。
- 5个 JS 测试脚本及 web JS 语法检查通过。
- Windows amd64 无 CGO 主程序和测试程序交叉编译成功，20项嵌入资源逐字节校验。一次并行构建/测试调用触发工具超时，已验证两份实际 PE 产物并顺序重跑 Race 与 Vet。
- Windows 原生 GUI、Windows ConPTY、WebView2 实际浏览器、实际 Strata 和第三方 MCP 尚未实机验收。不声称性能或任务完成率得到量化改善。
- Session 的活跃内存状态及跨领域事务仍由 Core.mu 协调；消息尚未独立数据库化；审批的具体资源级授权与 Tool Engine 策略仍在应用层；PTY/MCP/Browser 等服务状态尚未全部迁出。JSON 保存仍是全量快照。Job Store 磁盘 IO 在其 Manager 锁内，因此不会完全消除并发等待。现有进程取消依赖平台层实现，不是系统沙箱。

## 下一阶段建议

继续保持无新增功能。先将 Provider 三种协议及请求生命周期迁为独立包，提取 Context 预算/压缩接口，再以消费端窄端口构建统一主/子 Agent Runtime；随后建立 Session 活跃状态事务与 Message Store，逐步替换 Core 全局锁。迁移 SQLite、增量消息和断点续跑前先定义原子提交、未知结果及跨版本恢复契约。不要只为了目录数量移动文件，也不应放松资源审批或重复执行保护。
