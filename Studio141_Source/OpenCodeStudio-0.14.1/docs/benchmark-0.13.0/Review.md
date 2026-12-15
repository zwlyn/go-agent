# Studio 0.13.0 — Source-first 第一阶段

## 实际改造
- 基于上一轮未归档的 0.12.8 工作目录（不是退回 0.12.7）。已另外补发 `Studio128_Source.zip`。上一轮最终日志记录 235 顶层测试、415 个父子测试节点、11 包通过；最终竞态检测退出码 0。历史回放中 ledger/SQL 的八组成功，额外 discovery 回放在首轮工具目录断言失败（新版已预加载 Git 工具，旧轨迹断言工具隐藏）；不能计为全部回放成功。
- `internal/providerretry/advice.go` 是从用户提供的 Pi `packages/ai/src/utils/provider-retry.ts` 与 Codex `codex-rs/http-client/src/retry_after.rs` 进行的 Go 语言移植，而不是直接依赖 TypeScript/Rust 库。保留来源说明、Pi MIT 许可证、Codex Apache-2.0 许可证和 NOTICE，并嵌入 EXE 关于页面。
- Pi: 服务端否决、毫秒 header 优先、数值秒及 HTTP 日期、最大等待上限。Codex: 在收到错误响应时捕获绝对截止时间，避免传递错误后重置等待。适配: 不允许 `X-Should-Retry:true` 扩大旧白名单；严格非负十进制解析与超限保护；保留 1/2/4 秒退避下限和最多三次自动重试。部分流、上下文溢出、命令/工具操作不自动重放。该模块仅替换共享 model-turn HTTP 重试决策，非所有模型请求路径的通用重试框架。

## 实测
- 同一 `provider_retry130_test.go` 原样运行于旧版（退出1）与新版（退出0）：16个叶测试场景旧版7个通过、新版16个通过。HTTP 503 明确否决场景，Chat Completions、Responses、Messages 三种协议的真实本地 HTTP 请求次数均从2降为1。模拟协议服务，不是真实 Qwen 推理。额外 `internal/providerretry/advice_test.go` 验证 HTTP 日期、预算及白名单。
- 全量 `go test -count=1 -json ./...` 首次工具调用超时未完成，重新运行退出0：240顶层、442父子节点、12包全通过，包含36项原 Harness 故障注入、0.12.8 四项恢复用例。全量 `go test -race -count=1 ./...` 退出0，Go Vet、6组JS测试退出0。GUI 与 console Windows x64 交叉编译退出0。未重新运行全部历史固定轨迹回放，未进行Windows桌面实机、真实模型或跨Harness Benchmark。

## Eino/ADK-Go 集成检查及下一步
- 提供的 Eino `adk/prebuilt/planexecute/plan_execute.go` 现有 `New(ctx, *Config) (adk.ResumableAgent,error)` 把 Planner 与 Executor/Replanner 的 `adk.NewLoopAgent` 串联，默认最大循环10；`NewPlanner`、`NewExecutor`、`NewReplanner` 有现成配置。依赖 `adk`, `compose`, `schema`, `components/model` 等和第三方 sonic 等。
- `GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off go list -deps ./adk/prebuilt/planexecute` 实测退出1，缺 sonic、jsonschema、gonja、pyfmt、ordered-map、uuid 等，当前机器 `proxy.golang.org` DNS 解析失败。ADK-Go 快照 `go.mod` 要求 Go 1.26.11，而本机 Go 1.23.2。完整依赖尚不可用，因此没有声称已接入 Eino 或 ADK-Go，也未复制一套自制 Planner。
- 下一步建议在可联网构建机用固定源码快照生成 vendor（或本地 module proxy），将 `planexecute.New` 置于可选复杂任务路由，适配现有模型接口、权限和 Tool Engine；Replanner 的结束信号必须经 Studio 独立任务契约/证据门槛。计划、执行、重规划的各自模型调用全部计入统一任务预算，避免简单任务额外消耗。与原直接执行路径用相同独立任务集重复比较，才决定是否启用。
- 上游 zip SHA-256 见 `upstream-sha256.txt`。所有原始日志位于本目录。可复现：`go test -count=1 -run '^Test130' .`、`go test -count=1 ./internal/providerretry`、`go test -count=1 -json ./...`、`go test -race -count=1 ./...`、`go vet ./...`、`for f in tests/*.test.js; do node "$f"; done`。Windows构建参考 build.cmd/build.sh。
