# OpenCode Studio 0.13.7 — Adaptive Context Budget + Durable Execution

## 实现范围
- Pi `packages/coding-agent/src/core/compaction/compaction.ts`：实际 usage 与后续估算；Go 原生保守校准，按会话和模型配置隔离，保留物理窗口与输出预算，不自动扩大窗口。Responses 缓存用量与 Anthropic 缓存读取/创建用量纳入统计。子 Agent 继承父级校准，独立学习，不污染其他分支。
- Codex `codex-rs/core/src/session/rollout_reconstruction.rs`、`codex-rs/app-server/src/request_processors/thread_processor/resume_permit.rs`；Eino `compose/checkpoint.go`；ADK-Go `workflow/resume.go`：参考状态重建、恢复许可和检查点边界，适配现有 Go Runtime，不新增 SDK 或外部运行时依赖。
- `durable_resume.go`：用户明确触发 POST `/api/session/{id}/resume-task`，保存原任务 ID、历史、待办、失败账本和已知执行证据；验证模型配置、工作区、任务绑定和调用/结果骨架。只支持新版普通/目标模式的安全检查点。重启后仍执行当前权限规则，不继承审批。最多三次显式续接，保留已记录轮次预算，显式续接重新计时。
- 已成功的文件变更按规范化参数检测重复提议，在执行前拒绝整个重复批次。不是通用语义去重、操作系统事务或 exactly-once 保证。未知结果、失败/拒绝变更、既往外部命令/后台任务、契约、规划或严格验收模式、旧版未绑定检查点等暂不支持恢复。契约不可在恢复时重建基线。

## 实测
三次同任务重复对照均通过：旧版主请求5、摘要3、超限拒绝1，总9；新版主请求5、摘要2、超限0，总7。输入计量由本地 HTTP 测试服务模拟高估算比1.5，非真实 Qwen 测量。
真实 Runtime 中断重启：首个文件写入后取消下一次请求；重新加载会话后，重复写入在执行前被拒绝，首文件 mtime 未变，第二文件正确写入，原任务 ID 保留。总模型请求5（含取消和重复提议）。实际杀死子进程测试：恢复为 unknown 与 not_started，拒绝续接，没有新增请求和文件。
最终源码分组回归：273顶层、512含父子测试节点、15包通过，36项原故障注入通过。首次兼容性回归发现空校准字段影响旧 JSON，改为可省略指针后重新执行全部分组。专项 race、Go vet、6组 Node 测试、Windows x64 GUI/console 交叉编译通过。

## 未完成验证与取舍
未执行全量 race、真实 Windows GUI/真实 Qwen、官方 SWE-bench/Terminal-Bench。GPU 自适应路由尚未实现，继续默认串行、可选双并发。任务契约及外部命令安全续接暂不开放；校准高水位可能过于保守。新专项测试通过 Go 测试执行，独立 Windows Benchmark 程序保留现有 CLI，不等于新增完整评测套件。无新增第三方运行时依赖。

## 复现
在源码根目录执行 `go test -count=1 -run '^Test137' -v .`；完整回归 `go test -count=1 ./...`；专项 race `go test -race -count=1 -run '^(Test137|Test136|TestBackgroundSubagentIsolatedAndReadOnly|TestActual0112SessionAndJobFixture)' .`。旧版对照将 `docs/verification-0.13.7/budget137_baseline_test.go.txt` 复制到未修改的0.13.6源码根目录作为 `budget137_baseline_test.go` 后运行 `go test -count=3 -run '^Test137MeasuredBudgetRuntime$' -v .`。原始日志、分组正则、退出码及重复测试见 `docs/verification-0.13.7/`。

## 发布校验
- OpenCodeStudio_0.13.7.exe: 10292736 bytes; SHA-256 `522a1e6f91c21218209be33df896a5cc53c1c6c429116941d4472eb875737cf2`; WebView2 Loader exact bytes: True.
- StudioBenchmark_0137.exe: 10292736 bytes; SHA-256 `7191258a1acb638cbe228a00e70f992949a2543853458578ffdec01be646b179`; WebView2 Loader exact bytes: True.
