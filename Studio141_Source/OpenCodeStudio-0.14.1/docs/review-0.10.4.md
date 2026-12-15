# 0.10.4 源码审查与交付边界

## 实际阅读的上游源码（用户上传归档）

| 文件 | 观察到的机制 | 本版应用及取舍 |
|---|---|---|
| OpenCode `packages/core/src/mcp/client.ts` | SDK StreamableHTTPClientTransport、生命周期和独立启动/目录/调用超时；保留认证错误类型 | Go JSON-RPC 客户端，stdio/Streamable HTTP POST、协商版本、初始化与目录、限时，非完整 SDK/OAuth |
| OpenCode `packages/core/src/mcp/stdio.ts` | 换行 JSON-RPC、有限帧、独立 stderr、关闭 scope 清理进程组 | Go scanner 有界帧、独立 stderr、持久 stdio 连接及进程清理；不复制源码 |
| OpenCode `packages/core/src/mcp/lifecycle.ts` | Starting/Idle/Disabled/NeedsAuth/Failed 区分 | 手动连接、断开、连接错误、已发现目录；不自动重试调用或自动启动项目服务器 |
| OpenCode `packages/schema/src/config/mcp.ts` | local/remote Server 配置，服务器映射 | 直接服务器名映射 JSON，非完整 opencode.json 导入 |
| OpenCode `packages/core/src/job.ts` | job ID、父会话、运行/结束/取消状态、恢复信息、notificationID | 按聊天隔离的原子 JSON job 记录；中断不重放。未移植 SQL outbox 和主动唤醒父模型 |
| OpenCode `packages/core/src/tool/plugin/subagent.ts` | 专用角色、权限检查、深度限制、独立子会话、背景结果 | 两个只读角色、当前模型独立上下文、显式权限、深度1、同步/后台选项。未实现可写子会话/后续调度 |
| OpenCode `packages/core/src/tool/plugin/shell.ts` | background 参数、运行中的 shell ID、完成通知、超时转后台 | background=true 显式启动、job ID、真实退出码/日志、界面通知；不自动转后台，保留硬超时 |
| Crush `internal/agent/agent_background.go` | 前台任务超时交给后台 registry、status/send/stop、子会话标识 | 借鉴状态注册和任务取消，不复制 FSL 源码、不引入框架依赖 |
| Codex `codex-rs/core/src/unified_exec/process_manager.rs` | process store、取消 token、输出处理、退出 watcher | 按聊天任务注册、取消上下文、日志捕获与结束通知；未移植 PTY/stdin/sandbox |

## 运行与权限

- MCP 配置需显式由用户保存并连接；不执行项目自带 MCP 配置。每次 MCP 调用无论全权还是逐次审批都需要审批；计划/只读不暴露外部工具。本地 MCP 进程与已审批 shell 均非沙箱，可访问当前账户资源。配置保存在 mcp.json；推荐 `${ENV_NAME}`，不会把解析后的变量值写回配置，但手填密钥明文保存。工具结果及命令日志未加密，可能被当前模型看到。MCP remote HTTP 仅环回地址，非环回必须 HTTPS；不关闭证书验证。外部 MCP 服务可能需要额外环境。
- MCP 工具直接注入12个以内及字节预算；mcp_list/mcp_call 可访问连接目录。MCP 请求ID匹配，支持 JSON/SSE POST、stdio 进程、分页 tools/list，未实现完整 JSON Schema、OAuth、旧独立 SSE、GET 事件流、resources/prompts/sampling/elicitation、动态 list_changed、远程会话 DELETE、原生图片输出。
- 只读子 Agent 独立上下文，当前模型，明确交接 prompt，读取实际项目文本。不会自动继承聊天历史或附件，不提供修改、命令、联网、外部工具、递归子 Agent。最大12轮、10分钟。默认后台；background=false 等待实际结果。只读限制为本地工具白名单，非文件系统沙箱，不代表不会读取工作区敏感文件；如果当前是云端模型，读取的内容会发送至该模型。
- 后台 Shell 显式 background=true，不自动前台转后台。保留硬超时和命令审批，实际日志持续写入、结果保留。Windows Job Object 是进程启动后分配，不能保证任意程序没有逃逸或启动前竞态，Windows 需实机测试。Linux 进程组取消；无 PTY/stdin。禁止在严格验收模式启动后台 Shell。全局并发4、每聊天128个历史任务。前台完成后可继续运行；失败、取消、关闭程序会取消；崩溃重启记录中断不重放。完成事件在 UI 提示，活跃父模型下一轮可见状态、用 job_status 读取；闲置父模型不自动重启。命令日志配额依旧8 MiB/64 MiB，加入并发预留。

## 实机验收与限制

Linux 测试进程、真实 Shell、文件系统、受控模型及 MCP HTTP 服务用于功能测试。Windows x64 交叉编译，尚未运行 Windows 原生窗口、PowerShell Job Object、真实第三方 MCP 服务、真实模型。前端采用绑定及 JS 语法检查，不等同 Windows GUI 验收。完整结果见 `test-0.10.4.log`。
