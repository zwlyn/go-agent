# OpenCode Studio 0.11.4 — 稳定性回归修复

## 基线与范围
从 Library 实际取回 Studio113_Source.zip（0.11.3），未修改基线 `go test ./...` 全部通过。本轮不新增功能、不引入依赖、不更改原工具 Schema、HTTP/SSE、权限策略、会话/后台任务 JSON 字段或数据库。重点审查近期 Tool Engine、Job、Permission、MCP、Browser、PTY 和前端状态更新。

## 已确认的缺陷与修改

|问题|修改|验证|
|---|---|---|
|后台 Work panic 逃逸 goroutine，进程崩溃|在 Work 边界隔离 panic，持久化 interrupted 和未知结果提示，释放配额、关闭 done；不泄露 panic 原文、不重放|TestWorkerPanicIsIsolated114：旧版 panic 退出，新版任务记录可重新读取|
|工具 handler 或中间件 panic 逃逸执行器|执行器返回 Interrupted 和未知结果提示；主 Agent 保存配对工具结果后结束批次，子 Agent 停止；不自动重试|TestHandlerPanicIsUnknown114：旧版 panic，新版仅调用一次|
|审批上下文取消但 Ticket 未 Wait 时仍保留记录|context.AfterFunc 主动回收；完成时停止回调；以 pending 指针核对，旧 ticket 不能移除复用 ID 的新请求|TestUnawaitedCancellationReleasesRequest114：旧版超时失败，新版通过|
|MCP HTTP 错误 ID 等协议响应异常仍保留连接|HTTP/SSE 无法确认响应则断开；明确 JSON-RPC error 保留连接；获取 gate 后再次检查 ctx，避免已取消等待发送请求|TestMCPMalformedHTTPResponseInvalidatesConnection114 旧版失败新版通过；TestMCPExplicitRemoteErrorKeepsConnection114 新增通过|
|Browser 打开与会话删除/关闭的检查与执行之间有竞态|启动动作在 Core 锁内重查会话存在、归档、移动及关闭状态；Agent 额外检查联网与取消状态；保持原浏览器管理锁顺序|代码审查，原浏览器 IPC、授权、地址、诊断测试通过；Windows 实际开窗竞争未运行|
|后台任务多个异步请求可能逆序返回并覆盖新状态，旧聊天错误可能污染新聊天|请求序号+聊天 ID 检查；最新成功请求清除旧错误|jobs-regression.test.js 测试逆序成功/失败、重试、跨聊天错误|
|PTY 已退出但等待尾部输出期间仍接受 stdin|Wait 返回后立即设置 inputClosed，继续保留尾部输出 drain|代码审查；现有真实 Linux PTY 与 VT 相关回归通过；未单独强制复现该短窗口|

## 本轮实际执行
- 基线 go test ./... 通过；新增四项针对性 Go 回归先在旧实现运行，分别出现两次 panic、审批记录未释放、MCP 异常后连接未断开；详见 regression-red-0.11.4.log。
- 最终 go test -race -count=1 -v ./...：180 个顶层 Go 测试 PASS，包含原有175个及新增5个（不含子测试计数）。9 个内部包和主包全部通过，无竞态报告。原196组工具目录与 JSON 兼容性测试保留。
- go vet ./...：通过。
- 6 个 Node 测试脚本通过，全部 web/*.js 语法检查通过。
- GOOS=windows GOARCH=amd64 CGO_ENABLED=0 主程序与主包测试程序交叉编译通过，确认 PE32+ x86-64，主程序 GUI 子系统。

## 仍需注意
本轮在 Linux 环境测试。Windows GUI、ConPTY 和原生 WebView2 未实机运行；真实 Strata/Qwen 以及第三方 MCP 未连接，不能据此保证真实任务完成率或 Windows 兼容性。MCP 测试为本地 HTTP fixture 和原 stdio 测试子进程。panic 防护不等于进程沙箱，不保证恢复任意内部锁错误；未知结果必须人工核实，不能自动重新执行。HTTP/SSE 响应无效时采用保守断开，用户需要显式重连。Browser 启动短时间占用 Core 锁，保持与终端启动一致；尚未独立抽取 Browser、MCP、PTY 服务。前端测试使用 DOM 合约模拟，而非实际 WebView2 渲染测试。没有改变原用户权限，也没有强制迁移数据。

后续重点：Windows 原生端到端回归；MCP/PTY/Browser 生命周期进一步解耦；跨会话状态事务、持久化故障恢复；真实本地模型任务完成率基准。保持无新增工具的原则，直到这些风险有实际测试证据。
