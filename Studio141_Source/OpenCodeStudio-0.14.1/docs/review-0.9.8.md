# 0.9.8 — 公开 Agent Harness 设计借鉴与实现审查

## 直接阅读的材料（不是代码复制）
- 本地提供的 OpenCode v2.5.1 源码 `packages/core/src/session/runner/retry.ts`：按策略判断重试、可取消等待、发布调度事件；Go 独立实现只重试明确的短暂 HTTP 状态，不覆盖上游全部分类。
- 同一源码 `packages/core/src/tool/plugin/read.ts`：offset/limit、按行编号、限制页大小。Go 独立实现 UTF-8 文本分页；没有实现上游图片/PDF工具结果、目录分页及大行的完整读取。
- Pi: https://github.com/earendil-works/pi/blob/main/packages/agent/src/agent-loop.ts — 实读公开 loop 的 steering、follow-up、finishTurn 和 length 停止原因保护。移植其思路：批次边界引导、普通消息排队、完成条件；暂不采用其全量扩展钩子和工具并发结构。
- Anthropic: https://www.anthropic.com/research/effective-harnesses-for-long-running-agents 以及 https://github.com/anthropics/cwc-long-running-agents — 任务进度、验收目标、独立 evaluator。当前版本实现有限待办完成门槛与执行检查点，不是完整 Claude Code /goal 或独立 evaluator。未访问或复用泄漏的私有 Claude Code 源码。
- Codex 官方闭环工程示例 https://developers.openai.com/cookbook/examples/codex/build_iterative_repair_loops_with_codex — 校验反馈和迭代修复，作为目标验证设计的后续参考，本次并未实现完整评估工作流。
- 已定位但本轮未完整审查的源码仓库： https://github.com/openai/codex 、 https://github.com/charmbracelet/crush 、 https://github.com/Aider-AI/aider 、 https://github.com/OpenHands/software-agent-sdk 。构建容器无法解析 GitHub；需要源码包才方便全仓库跨文件追踪。已有 OpenCode 不需重复上传。

## 实际修改及验收边界
- `runtime.go`、`workflow.go`、`core.go`：每会话执行预算、目标门槛、持久化引导、慢 SSE 订阅断线恢复。
- `agent.go`、`provider.go`：安全重试、分页 read_file、工具批次完整占位/逐步落盘、截断及无效工具参数拒绝。命令超时可配置，不实现新 OS 沙箱或进程树管理。
- `web/index.html`、`web/app.js`：执行策略窗口、运行中引导按钮、重试与引导提示。
- `runtime_test.go`、`frontend_test.go`：模拟模型真实 HTTP 和实际文件修改；18轮、预算耗尽、目标继续与停滞、503重试/401不重试、无效或截断工具不执行、逐工具检查点、引导和普通排队、分页及慢订阅断开。原有测试全部回归。
- 真实 Windows GUI、真实模型与命令后代进程取消尚未验证；没有对等实测证明本版模型任务成功率高于 Codex/OpenCode。目标待办由模型更新，不是独立验收；记录落盘不代表数据库事务或自动恢复。真实大附件场景的频繁 JSON 保存性能未测试。
- 本次未实现多 Agent、LSP、Patch、项目地图、后台压缩、独立 evaluator 或完整事件日志；后续应基于源码和可重复 benchmark 逐个完善。
