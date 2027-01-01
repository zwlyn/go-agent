# Reasonix × DeepSeek 执行效果改造建议

日期：2027-01-01 · 基线：`dev/reasonix-context-rollover` @ `03736f40`
性质：对照分析 + 实施建议（本轮未改产品代码）
对照对象：Codex CLI、Claude Code、Aider、SWE-agent/OpenHands、FastContext 等开源 Agent 与研究

## 结论（TL;DR）

Reasonix 已经覆盖了 Codex / Claude Code 绝大多数“表面功能”（AGENTS.md、计划模式、Todo、
Skills、Hooks、Subagent、Checkpoints/Rewind、后台任务、MCP、权限与沙箱、压缩与
rollover、语义能力路由、恢复审查、advisor/best-of-n）。**继续加“新工具”对 DeepSeek
的边际收益很低，甚至会稀释工具选择。** 真正还缺、且直接影响 DeepSeek 执行效果的是
宿主侧的四类可靠性机制：

1. **DeepSeek thinking 协议正确性**：多轮带 `tools` 请求里，非工具调用的历史助手消息
   没有回传 `reasoning_content`，与官方“所有历史轮都必须回传”的约束存在冲突风险。
2. **长任务的连续性与上下文隔离**：自动 rollover 仅在 Studio 生效，CLI/TUI/headless 和
   goal 会话仍只能压缩或在阈值处截断；subagent 只能“从零开始”，不能 fork 上下文吃缓存。
3. **宿主拥有的约束与验证闭环**：`runtime/completion`、`runtime/taskcontract` 在当前
   主线没有生产引用（只有测试），普通回合结束后没有任何“改动未经校验”的宿主判断；
   编辑后也没有默认诊断反馈。
4. **跨会话记录检索与自动记忆沉淀**：目前只有 rollover 祖先链召回和显式 `remember`，
   历史会话、工具回执不能按需检索，也没有 Codex 式的空闲记忆整合。

建议顺序：P0（1→2→3）→ P1（4→5→6）→ P2（7→8），每项都可以独立成一个小 PR。

| 优先级 | 机制 | 主要 DeepSeek 收益 | 预估规模 |
| --- | --- | --- | --- |
| P0 | thinking `reasoning_content` 回传补齐 | 避免多轮工具会话 400/兼容性回退 | 小（~1 PR，含 live 测试） |
| P0 | 自动 rollover 接入 CLI/TUI/headless/goal | 128K 长任务不再丢硬约束与工具证据 | 中 |
| P0 | 普通回合“验证回执”接线 + 编辑后诊断 | 抑制“没跑测试就说完成” | 中 |
| P1 | 宿主约束账本（约束抽取/去重/校验/持久化） | 对抗长程规则遗忘与跨会话假设漂移 | 中 |
| P1 | 跨会话 record 检索 + 空闲记忆整合 | 复用历史结论，减少重复探索 | 中大 |
| P1 | Context-fork 子代理（继承前缀与缓存） | 子任务不再丢需求、子代理首轮吃缓存 | 中 |
| P1 | 编辑后自动诊断 / 定向验证推断 | 早期发现破编译、错测试 | 中 |
| P2 | 仓库地图（Aider 式 PageRank repo map） | 提升定位召回、降 token 25–39% | 中 |
| P2 | 失败驱动的推理强度升级 | 难题自动升 effort，不用手动切 | 小 |

## 一、已验证“已有、无需重复造”的能力

- 工具面：核心 9 工具 + 宿主控制工具 + `use_capability` 延迟目录（`internal/assembly/boot/agent_preset.go`），
  与 Claude Code / Codex 的“少而稳定”方向一致；语义路由可自动选用 skill/MCP。
- 指令与记忆：`REASONIX.md/AGENTS.md/CLAUDE.md` 层级与 `@import`；项目/全局记忆、subject 冲突、
  pinned 预算、自动召回（`internal/state/memory`）。
- 计划/目标：plan mode、`todo_write`/`complete_step`、goal 模式 + 独立 evaluator（`internal/runtime/goaleval`）。
- 上下文：snip/prune、compaction、rollover、跨段 anchor/tool receipt 召回、磁盘校验缓存
  （见 `docs/context-rollover-development.md`，当前分支的主体工作）。
- 子代理：`task`/`fleet`/`skill:explore|locate|research|review|security-review|test`，并行与写租约都在。
- 安全与恢复：Ask/Auto/Yolo、沙箱、Guardian、Auto recovery reviewer、perseveration/progress guard、
  `advisor` 与 `best_of_n`（可选）。
- 编辑可靠性：exact-match + fuzzy、read-before-edit、post-write receipt、`lsp_diagnostics`、`code_index`。

因此下面的建议只列**对照后仍缺或未接线**的部分。

## 二、P0：先修协议与长任务主链路

### P0-1 DeepSeek thinking：非工具助手轮也要回传 `reasoning_content`

- 官方文档：只要请求带 `tools`，后续所有请求必须完整回传 `reasoning_content`，“即使该轮
  模型未实际进行工具调用”；缺失会 400。来源：
  <https://api-docs.deepseek.com/zh-cn/guides/thinking_mode/>、
  <https://api-docs.deepseek.com/zh-cn/guides/tool_calls/>。
- 现状：
  - `internal/model/openai/reasoning_replay.go:18` 仅当 `len(m.ToolCalls) > 0` 才回传；
  - `internal/model/anthropic/reasoning.go:36` 同样只覆盖工具调用轮；
  - `RequiresToolCallReasoning()` 被放在该分支内部，最终的纯回答助手消息不会带该字段。
- 影响：同一会话里“工具循环 → 最终回答 → 用户追问”的第二步可能被 API 拒绝，或只能依赖
  `reasoning_content` 为空时不校验的宽松行为；不同网关表现不一致。
- 建议：对 DeepSeek 协议（thinking 未关闭且请求带 tools）的所有历史助手消息回传
  `reasoning_content`（空字符串也可，按官方“空值可通过”的说明）；为两种 provider 各加
  序列化测试；用 live DeepSeek 跑一次“工具调用结束后追问”的回归。OpenAI 兼容与
  Anthropic 兼容两条线都改。
- 验收：单测断言 JSON 中每个历史 assistant 都有该键；live 冒烟无 400；对上下文体积的影响可接受
  （必要时配合 compaction/rollover 截断旧段）。

### P0-2 自动 rollover 不再是 Studio 专属，goal 会话可续接

- Codex / Claude Code：自动压缩在所有入口生效；Reasonix 的 `RolloverIfDue` 只有
  `internal/frontend/serve/session_rollover.go:32` 调用，CLI/TUI 仅有手动 `/rollover`。
  `internal/session/control/session_rollover.go:84` 还明确拒绝 `c.Goal() != ""` 和 composition 绑定的会话。
- 为什么对 DeepSeek：128K 下长任务先丢的是开头约束与工具回执；rollover 的 anchor+receipt 召回
  比摘要压缩更保真，但用户一换入口（`reasonix run`、TUI、goal 自动续跑）就退回普通 compaction。
- 建议最小切片：
  1. 在 controller 增加“回合边界检查”接口，由 CLI/TUI/headless 在 ready/idle 时调用
     `RolloverIfDue`（沿用现配置 `rollover_mode/ratio`，默认 `suggest` 不变）。
  2. 放宽 goal 会话限制：rollover 时把 goal 合同、当前 todo（已有 `continuation_todos` 持久化）、
     验收检查与 evidence 句柄写入 successor 的 typed local 记录；保留 `Goal()` 状态或显式
     重建目标绑定；保留未恢复 inbox/运行中任务时的拒绝条件。
  3. 自动 rollover 仍不消费待发送 prompt，不抢焦点；headless 只产出 successor 路径与退出码。
- 验收：在 `TestEffectRolloverTenWindows` 基础上增加 CLI/TUI 边界测试与 goal 续跑测试；
  live 模型上比较“同一长任务 rollover vs compact”的约束恢复率、完成度、输入 token 与工具调用数。

### P0-3 把“验证回执”接回普通回合，并在编辑后给默认诊断

- 现状：`internal/runtime/completion`（Claim/Verdict/Gaps）和 `internal/runtime/taskcontract`
  在当前分支**没有生产引用**（`grep` 仅测试与自身）；`CompletionSummary` 事件有前端消费端
  （CLI/TUI/textsink）但运行时没有发射者。Goal 模式与 delivery preset 有各自的检查/证据，
  但普通 balanced 回合结束后，宿主不会告诉模型/用户“改过文件但最后一次验证早于最新修改”。
  `lsp_diagnostics` 是拉取式工具（`internal/platform/lsp/tool.go:70`），编辑工具只回写
  post-write replacement receipt（`internal/tools/builtin/post_write_receipt.go`），不含诊断。
- 对照：Claude Code 有 IDE 诊断/PostToolUse 钩子；Aider 自动 lint/test 修复循环；
  Codex 依赖模型主动跑测试但 UI 有明确未验证提示。
- 建议：
  1. 先确认 `completion`/`taskcontract` 是裁剪遗留还是待接线。若是待接线：在普通回合
     finalize 时用 evidence ledger 计算 `unverified_change`/`stale_verification`/
     `unbacked_claim`，发一条 content-free 的 `CompletionSummary`（已有 wire/UI），对模型
     给一次有界提醒（“有 N 个文件在最后一次验证后改动；先跑最小相关检查或说明未验证”）。
  2. 编辑成功后，如果项目有可用 LSP/语法解析，收集被改文件的**新增错误**（仅 delta、上限约
     2–4 KiB），附加在工具结果尾部；可选配置，默认只提示不阻塞。
  3. 复用 `instruction.VerifyCheck`（从 AGENTS/REASONIX 抽取的检查命令）和测试布局，推断
     最小相关检查（变更包/最近测试），在 delivery/goal 下自动执行一次，在 balanced 下作为建议。
- 验收：普通回合“只改不测”会稳定触发提示；delivery 下最终回答前验证缺口清零；
  单测覆盖 stale verification 与 delta 诊断。

## 三、P1：把可靠性放到宿主里，而不是靠模型自觉

### P1-1 宿主约束账本（memory-ledger）

- 依据：长程规则遵循是弱项；研究显示规则只在记忆里时后续易被忽略/违反
  （<https://arxiv.org/pdf/2612.32722>）。DeepSeek 在跨任务持久会话中平均掉 5.9 个百分点，
  会把未复核假设带入后续任务（<https://arxiv.org/pdf/2611.41417>）。
- 现状：goal 合同、plan 验收、rollover handoff 的“需求行候选”都是局部/易失形式；没有
  跨轮、跨 rollover 的宿主约束对象；memory 是背景事实，不会被当作硬约束校验。
- 建议：新增 `taskconstraints`（或复用 `taskcontract` 的 Requirement/Check 结构）：
  - 从根/当前用户消息中确定性抽取显式硬约束（必须/不要/不能/只改/保持兼容/must/only/do not/
    keep …），以及被用户拒绝或纠正过的方案；
  - 每条带来源消息/轮次/摘要指纹，新约束覆盖旧冲突（subject 去重），作为**可被 supersede 的
    turn-tail 块**注入（复用 `SupersededUserBlockTags` 机制，避免每轮累积，不破坏前缀缓存）；
  - rollover handoff 与跨会话 recall 优先携带账本；回合结束对照 evidence/receipts 标出未满足项。
- 验收：长会话/多次 rollover 的固定夹具矩阵 + live 模型对照；指标为硬约束命中率、
  违反次数、注入字节数与缓存命中率。

### P1-2 跨会话 Record 检索 + 空闲记忆整合

- 依据：“You Don’t Need Long Context, You Need the Record” 显示“保留原始记录 + 召回工具”
  优于纯摘要（<https://arxiv.org/pdf/2611.39334.pdf>）；Codex 已提供 `memories`，空闲会话
  自动整合成紧凑摘要并可按文件深查。Reasonix 目前只有祖先链召回，历史会话仅 UI 搜索；
  `memory_compiler` 已被移除，`remember` 完全依赖模型主动调用。
- 建议：
  - 每工作区持久化可增量更新的记录索引（消息、工具回执、决策），结合 BM25 + 现有语义路由；
    避免每轮打开 SQLite（开发文档已记录 projectiondb 打开 100–150 ms 的教训）——用长驻连接或
    独立 sidecar 索引文件，生成在空闲/会话结束时，验证 digest 与 mtime；
  - `recall` 增加 `scope=ancestors|workspace|all`，返回带 session/segment/role/tool 元数据与
    新鲜度提示的片段；不把 LocalOnly/凭据写入索引；
  - 会话结束或 rollover 时做一次有界廉价模型调用，把明确偏好/纠正/决策抽取为记忆候选，
    走现有记忆审批与 subject 冲突规则（可配置关闭）；
  - 召回块明确标注“记录是当时事实，使用前重读文件/测试”，抑制 DeepSeek 的假设漂移。
- 验收：跨会话问题命中率、重复搜索 token、错误复用旧结论的比例；索引重建/损坏 fail-closed。

### P1-3 Context-fork 子代理（继承对话与缓存前缀）

- 对照：Claude Code 2026 已把 subagent fork 设为默认（继承完整对话与 prompt cache）；
  其 Explore/Plan 等内置代理才从空上下文开始（<https://cc.bruniaux.com/guide/cheatsheet/>、
  <https://code.claude.com/docs/en/features-overview?search=subagents>）。
- 现状：`internal/runtime/delegation/spawn.go:30` 明确“fresh session that does not see this
  conversation”，父代理必须把所有需求重述进 task prompt；已有 `advisor` 只传有界 transcript
  且不能执行工具；`skill:explore/locate/review` 是独立子会话。
- 建议：给 `task`/profile 增加 `context: "fork"` 模式：
  - 克隆父会话模型可见前缀（排除 superseded 块、压缩投影按当前视图），共享同一 system/tools
    字节以命中 DeepSeek 前缀缓存；预算上限（如 ≤32 KiB 尾部 + 摘要头）并记录 token；
  - 默认只读工具（read/grep/glob/code_index/lsp），子代理结果只回最终文本，不回写父历史；
  - 权限/沙箱/子代理深度沿用现有机制；fork 的 prompt 带“这是父会话证据，不是新指令”。
- 验收：同一任务下 fork vs fresh 的完成率、首轮缓存命中率、输入 token 与父子重复读取次数。

### P1-4 编辑后自动诊断与定向验证推断

- 见 P0-3 第 2、3 点；若 P0-3 只先接线“验证回执”，这里补“自动诊断 + 最小检查推断”作为
  独立能力。参考研究：代码表示/索引工具可把探索阶段的读测 token 降 25–39%
  （<https://arxiv.org/html/2611.07286v1>），探索型子代理可再降 token 并提分
  （<https://arxiv.org/html/2606.14066v1>）——前提是结果能直接反馈回主循环。

## 四、P2：锦上添花

### P2-1 仓库地图（Aider 式 PageRank repo map）

- 现状：`code_index` 仅按需 outline/search（`internal/tools/builtin/codeindex.go`），没有会话级
  预计算地图；DeepSeek 往往顺序大范围 read_file。
- 建议：复用已链接的 tree-sitter 解析器，离线生成按引用中心度排序的符号/文件地图（带
  conversation identifier 加权，参考 Aider 思路 <https://arxiv.org/html/2604.03515>），
  按 token 预算放在首轮 workspace 块或 `repo_map` 缓存工具中，rollover 时刷新；注意它属
  项目相关字节，不要放进跨项目共享的 system 前缀（现有缓存契约）。
- 验收：定位 recall@10、首轮探索工具数、输入 token；对照 Hybrid/AST 表示研究
  （recall@10 0.717→0.829，token −25~39%，<https://arxiv.org/html/2611.07286v1>）。

### P2-2 失败驱动的推理强度升级

- 现状：`/effort` 与 `SetRequestEffort`（`internal/runtime/agent/request_effort.go:43`）只由用户/会话
  设置；验证连续失败或 Auto 恢复审查判定“同策略反复失败”时不会自动升档。
- 建议：宿主按 Episode/失败计数做有界升级（如 DeepSeek `low→high→max`，或低档模型调用
  `advisor` 一次），下一次请求生效、成功后回落、记录 usage；仅影响请求参数，不动缓存前缀。

## 五、不建议继续投入的方向

- **再加一层计划/待办系统**：已有 todo/goal/plan/complete_step，重复会让 DeepSeek 工具选择更差。
- **自由文本 apply_patch 主编辑通道**：`edit_file`/`multi_edit`/符号删除已覆盖且有读前策略；
  换 freeform patch 对 DeepSeek 的参数稳定性未必更好，除非有 live 对照数据。
- **全量向量 RAG**：开发文档已实测 SQLite/embedding 热路径不划算；应优先 BM25+结构索引+
  摘要头，语义仅作轻量路由。
- **更多并行 Agent**：已有 task/fleet/best_of_n/peers；DeepSeek 的瓶颈在单线执行纪律与上下文，
  不在并发数。

## 六、实施与验证顺序（可直接执行）

1. **Slice A（P0-1）**：两 provider 的 reasoning_content 回传修复 + 序列化测试 + live DeepSeek 追问冒烟。
2. **Slice B（P0-2）**：controller 边界自动 rollover 接口 → CLI/TUI/headless 接入 → goal 合同/todo/
   evidence 延续 → 多窗口 live 对照。
3. **Slice C（P0-3）**：确认并接线 `completion/taskcontract`（或标记归档删除），发射普通回合
   CompletionSummary，有界未验证提醒；再加编辑后诊断 delta。
4. **Slice D（P1-1）**：约束账本，先复用 `SupersededUserBlockTags` 注入与 rollover handoff，
   再存记忆账本。
5. **Slice E（P1-2/P1-3）**：跨会话 record 索引与空闲记忆整合；context-fork 子代理。
6. **Slice F（P2）**：repo map；失败驱动 effort 升级。

所有 live 对照沿用 `LIVE_OUT` / `LIVE_MODEL=192|deepseek` / `LIVE_ARM` 的隔离约定，不覆盖冻结
benchmark；确定性夹具矩阵先进 CI，模型成绩单独记录。

## 七、实施进度（分支 `feat/deepseek-exec-p0p1`）

- [x] **P0-1** `71e831e6`：DeepSeek 带 tools 请求的所有 assistant 历史轮都回传 reasoning_content/thinking（OpenAI 与 Anthropic 兼容入口），最终非工具回答也保留原始 reasoning。
- [x] **P0-2** `bed630c7`：TUI/headless 接入自动 rollover（`RolloverMode=auto` + `Used>=RolloverAt`），rollover 携带 Goal 状态 sidecar 到后继会话。后续增强：Agent 在回合内每个工具结果落地后的干净边界检查阈值（`Options.RolloverRatio`，boot 从 `RolloverPolicy` 传入 auto 模式），命中返回 `ErrMidTurnRollover`；Controller 同步 `Run`/`RunTurnWithRaw` 与异步 guarded turn 都会在 gate 释放后自动 `RolloverIfDue` → `Resume` 后继会话并发起一次 synthetic 续接轮（异步先正常发 TurnDone 再自动续接）；若宿主无法轮转（绑定 composition、pending inbox 等）则在原地以禁用标记续接，不丢当前任务。同一用户请求链最多自动轮转 3 次，超限退回原地禁标续接；异步续接会校验会话路径/长度，若用户已切换会话或输入新消息则放弃续接。仍未覆盖：同一 provider 请求内部的流式中途（只能在工具边界安全切换）。
- [x] **P0-3**：普通回合接线 `completion.Build`，每轮 Run 结束发射 `CompletionSummary`（complete/partial/blocked + gap kinds）；
  `Options.VerifyNudge`（boot 默认开启）在“有改动但无最新通过验证”的最终回答前注入一次有界宿主提醒；
  `Options.PostEditDiagnostics` 在成功编辑后把 LSP 诊断（最多 2 文件、3s/文件、截断）附在工具结果后。
- [x] **P1-1**：宿主约束账本 `internal/runtime/constraints`——从真实用户消息确定性抽取显式硬约束（中英文 must/must not/only/keep compatible…），同对象禁止规则新覆盖旧、最多 12 条；每轮以 `<task-constraints>` 瞬态块贴近用户文本注入，并加入 `SupersededUserBlockTags` 避免历史累积；rollover handoff 携带该块到后继会话。
- [x] **P1-4**：未验证提醒附带定向检查推断（`verify_suggest.go`：按改动文件与工作区标记推断 `go test ./<pkg>`、`python -m pytest`/`py_compile`、`cargo check`、`npm test`，最多 3 条，与项目声明检查去重）。
- [x] **P1-2（记录检索 + 候选提取）**：`recall` 新增 `scope=workspace`，按工作区扫描最近 24 个历史会话（单文件 ≤4 MiB、跳过 LocalOnly/Derived/HostAuthored），返回带 session/时间/role 的历史片段并显式提示“当时记录，先重读文件/重跑检查”，排除当前会话；`constraints.Preferences` 在 rollover handoff 生成 `<memory-candidates>` 候选；rollover 时在 ask-first 模式把候选通过 `Controller.SuggestMemory` 放入待确认队列（去重已有 memory 与待确认项，发 Notice 提示），经 serve 前端审批后才写入 memory store；auto/关闭模式不自动写入，未做模型空闲整合调用。
- [x] **P1-3**：`spawn_agents` 每任务新增 `context:"fresh"|"fork"`。fork 现在克隆父会话完整模型可见消息前缀（保留 system 消息与 composition 绑定、完整 assistant/tool 配对；从父工具调用中派生时为未完成 tool call 追加统一的占位 tool_result，符合 Claude Code 做法），并复用父 agent 的 provider、model、effort 与克隆后的完整工具注册表（`Registry.Clone`），使子代理首个请求与父请求 system/tools/消息前缀字节一致，命中 prompt cache；fork 子代理禁止再派生子代理（context guard 保留工具 schema 不变）。只读/Plan 模式 fork 仍继承完整对话历史但只授予受限只读工具集（不保证共享缓存）；指定 `tools` 子集时不再复用父完整注册表，只授予所选子集；这两类受限 fork 会在 system 末尾追加 `<fork-tool-restriction>` 说明，避免模型按父提示调用未授予的工具。无父会话上下文（旧调用路径）才回退到 `<fork-context>` 摘要块；子代理最终答复只取本次子运行新增的消息，避免误用父历史中的旧回答。
- [x] **P2-2（第一版）**：分级失败驱动的推理深度升级——同一回合连续 2 次验证失败先升到次高层级，连续 4 次失败再升到 provider 支持的最高层级（`Options.EffortEscalation`，boot 默认开启），首次验证通过即回落到会话自选深度；不修改用户设置、只影响请求参数、不改提示前缀。
- [x] **P2-1**：`code_index action=map` 输出按跨文件引用加权排序的 `<repo_map>`（文件 + 代表符号，默认 1200 / 最大 4000 token 预算，最多 400 文件）；`Options.RepoMap`（boot 默认开启）在会话首个真实用户轮自动注入 600 token 预算的 repo map 一次性块（`<repo_map>` 加入瞬态标签，进程内按 workspace root 缓存 2 分钟，空仓库/失败静默跳过），只对真实用户轮注入（host/synthetic 轮不消耗机会，历史里的 host-authored 消息不阻挡首轮）；文件引用图已加 10 轮阻尼 PageRank 迭代（悬空节点均匀分摊、重复 token 不重复计权）。
