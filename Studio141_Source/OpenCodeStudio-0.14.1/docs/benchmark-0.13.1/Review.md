# OpenCode Studio 0.13.1 — Go 原生 PlanExecute 适配与验证报告

## 源码复用与边界
- 基线：0.13.0。参考用户提供的 Eino `adk/prebuilt/planexecute/plan_execute.go`，将 Planner / Executor / Replanner、有序计划与已执行步骤机制适配到现有 Go Runtime；不是完整 Eino SDK 集成。
- 新模块 `internal/planexecute` 保持纯状态机，沿用现有 Tool Engine、权限、任务契约、失败账本、上下文及共享轮次预算。无新增运行时依赖；保留 Apache-2.0 来源及许可证（见 `third_party/eino/`）。此前 Pi、Codex 模型重试移植保留。
- “规划执行”是可选策略，普通/目标/严格验收模式不变。不自动选择或恢复任务；不会自动重放工具。
- 规划和重规划仅允许 todowrite，混合批次在副作用发生前拒绝。步骤完成须有真实成功证据，已完成前缀不可重写。失败后允许中止步骤并重规划，失败账本保留；正常步骤可快速推进到紧邻下一步。最终仍经原任务契约验收。

## 专项验证
固定模拟模型策略 + 真实 Runtime、文件操作及独立产物断言。拒绝场景按预期停止，不代表一般任务成功率。

| 场景 | 预期完成 | 实际状态 | 产物正确 | 请求次数 | 输入 Token 估算 |
|---|---|---|---|---:|---:|
| goal_baseline | True | succeeded | True | 3 | 15379 |
| planned_success | True | succeeded | True | 6 | 23501 |
| replan_recovery | True | succeeded | True | 7 | 26243 |
| no_evidence_recovery | True | succeeded | True | 7 | 29608 |
| planner_side_effect | False | failed | False | 3 | 5199 |
| no_replan | False | failed | True | 7 | 22879 |
| wrong_artifact | False | failed | False | 8 | 35688 |
| budget | False | failed | False | 3 | 9221 |
| batch_order_recovery | True | succeeded | True | 7 | 28891 |
| fast_advance | True | succeeded | True | 5 | 20808 |
| failed_step_replan | True | succeeded | True | 7 | 30049 |
| unresolved_failure | False | failed | True | 9 | 43890 |

目标模式 3 次请求，完整规划 6 次，快速推进 5 次。完整规划与快速推进输入估算 23,501 → 20,808（-11.46%）；只是两条受控策略轨迹，不可外推实际模型效率。正确产物仍可能因未解决失败或计划协议未完成而被阻止，属于对应注入场景的预期行为。

## 回归与发布
- 全量 Go：244 顶层测试，462 父子节点，13 个包，36 原有故障注入叶子全部通过。
- 全量 race、vet、六组前端测试、Windows x64 GUI 与 console 交叉构建均通过（退出码 0）。
- 初次测试发现新增状态机触发模块依赖边界检查，已明确将纯状态机列为允许的叶子依赖，仍限制其访问工具执行器、Core 与网络。
- Responses 与 Anthropic Messages 的原生协议专项各 4 次模型请求，投影错误 0，产物验收通过；Chat Completions 经上表场景覆盖。

## 复现
在源码根目录运行：
```sh
go test -count=1 -v -run 'TestPlanExecute131|TestArchitecture|TestSingleFileDistributionNotices' .
go test -count=1 -json ./...
go test -race -count=1 ./...
go vet ./...
```
完整原始测试日志位于 `docs/benchmark-0.13.1/`。Windows 构建使用 `build.cmd`，Linux 使用 `build.sh`；独立 Benchmark 控制台程序沿用原有 CLI 能力，新增规划专项以 Go 测试为准。

## 局限与后续评测
未进行真实 Qwen/ChatGPT 推理或跨 Harness 正式排行，未进行 Windows 桌面实机验收。规划模式为实验性可选功能，会增加简单任务调用成本；纯后台任务步骤需要追加本地验证；持久化任务状态不代表自动恢复执行。不能宣称已达到世界第一。下一步优先用固定模型和同一套独立验收任务对比普通与规划模式，衡量成功率、错误放行率、Token 与耗时，再决定是否默认路由；继续从现有成熟源码中移植可验证的机制。
