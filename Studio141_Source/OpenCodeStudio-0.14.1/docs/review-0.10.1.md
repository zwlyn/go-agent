# 0.10.1 跨 Agent 源码审查与实现记录

本轮直接打开用户提供的六个 ZIP，选择与现有 Go Agent 最紧密的模块做针对性审查；不是声称已经逐行审核所有仓库。原先用户提供的 OpenCode v2.5.1 是 0.10.0 继承基线，未改动它的源码。没有引入未经授权泄露的 Claude Code 实现，Anthropic 参考的是正式公开的长任务示例项目。所有功能采用独立 Go 实现，不复制外部项目实现或添加第三方运行依赖。

| 归档 | 实际检查文件 | 学习和选择 | 不照搬 / 保留缺口 |
|---|---|---|---|
| pi-main.zip | packages/agent/src/agent-loop.ts: prepareToolCall, runToolCall, executePreparedToolCall | 在工具执行前检查实际开放工具与参数；错误也必须配对；记录执行耗时。 | 不采用默认无沙箱权限；本轮不并行写文件，不迁移整个 TypeScript 事件流。 |
| crush-main.zip | internal/agent/capped_tool.go, internal/agent/agent_tool.go, LICENSE.md | 工具结果受限，过长命令输出放本地并提供引用；Go 模块设计。 | 该归档 LICENSE.md 为 FSL-1.1-MIT，不复制源码；保留现有 Go 标准库，不引入 Fantasy；暂不移植子 Agent。 |
| codex-main.zip | codex-rs/apply-patch/src/parser.rs, lib.rs, seek_sequence.rs | 多 hunk 定位与实际文件改动分离，精确更新，提交失败明确反馈。 | 上游支持 add/delete/move 等及逐步放宽空格、标点匹配，本轮只支持同一文件多片段唯一精确替换，不采用可能误改的模糊匹配，不宣称完整 apply_patch 或事务性多文件写入。 |
| aider-main.zip | aider/coders/search_replace.py, aider/repomap.py | 比较编辑定位策略和相对缩进/搜索替换策略；选择确定性匹配。项目地图的排序、缓存和 token 预算值得后续研究。 | 不采用 diff_match_patch / git cherry-pick 等模糊回退，也不把简单目录树称为 repo map；Tree-sitter 符号地图及依赖排名仍待实现。 |
| software-agent-sdk-main.zip | openhands-sdk/openhands/sdk/event/base.py, event/llm_convertible/observation.py | 事件 ID、tool_call_id/action_id、环境观察与执行状态分离。 | 持久化工具证据元数据及执行状态，继续使用既有原子 JSON 检查点；并非完整 append-only 事件数据库或容器隔离。 |
| cwc-long-running-agents-main.zip | README.md, claude-code-config/.claude/hooks/verify-gate.sh, track-read.sh, .claude/agents/evaluator.md | Default-FAIL, fresh-context evaluator, actual evidence, generator/evaluator loop。 | 官方钩子自身明确指出 basename 检查、Bash 绕过和证据行不匹配问题，不能当安全边界。独立实现真实退出码/证据 ID 门槛，验收只收有界观察、不允许工具。仍非真正独立测试 runner，独立上下文与独立模型不是一回事。 |

## 改造优先级和架构取舍

1. `tool_execution.go` 统一执行入口和结构化证据：采用本项目所用 JSON Schema 子集，不引入大型验证依赖；现有工具文本错误分类逐步迁移。对不合法的工具参数，记录失败结果并保留工具配对。工具权限仍由原后端检查，而非只依赖模型工具清单。
2. `edit_ranges.go` 多区间写入：全部匹配原始内容，拒绝模糊和重复匹配。可编辑大文件而不将其整体提交模型；一次审批。保留已有 `edit_file` 和 `write_file`。变更预览按精确片段显示，未实现真实 Git patch 或跨文件回滚。
3. `tool_logs.go` 命令输出流式写本地磁盘，保留前尾预览与完整已存字节（有配额）；通过 ID 列表和分页重读。对话压缩不删除日志；目录隔离、ID 校验，下载经原桥接鉴权。日志未加密，删除聊天清理；分支不共享历史日志，旧命令截断内容不可凭空恢复。操作系统非沙箱；外部进程可能访问本地文件。
4. `verification.go` opt-in 严格验收，实际运行命令 + 新上下文复核。只采纳真实 evidence ID，命令成功后发生写入尝试或后续失败命令会使之前的成功证据失效。即便 PASS 也只是模型对有限证据的判断，不能保证完整正确。没有强制引入昂贵的第二模型或不受限的 Agent 循环；最多3次验收，正常聊天不增加此调用。拒绝审批、任务取消和超时继续受现有策略控制。
5. `runtimeTools` 按上下文长度、附件和权限投影工具；不增加小窗口不必要的工具定义。原有 4K 预算测试仍可通过。此前压缩上下文只保留预览，本版还可以重读日志。

## 自测与限制

测试先发现新增工具定义使4K预算测试失败，改为按窗口加载；发现计划模式拒绝提示与旧协议测试写死工具数量，保留拒绝含义并检查协议真实工具集合；日志下载测试最初错误地使用 JSON envelope 测试助手，修正为直接检查 HTTP 原始 body。最终回归结果见 test-0.10.1.log。真实命令通过 Go 测试子进程执行；验收模型使用受控 HTTP 服务，未测试真实模型判定质量。Windows 单文件为交叉编译，真实 WebView2、下载、DPAPI 未实机验证。无云端费用。后续建议优先实现完整事件日志、真实多文件 patch 及回滚、Aider 式可预算项目符号图、独立测试执行器、MCP/LSP/扩展和后台预压缩。

## 输入归档 SHA-256

6fd0325fac1302f858cba6e524c8d68a29f6a985492e06903c6039cb45734c80  pi-main.zip
5b6f3fc3bfe800ce5119aefdef1f4305adcf21b137965559cccfc1971049b463  crush-main.zip
7d623917edfc486263148e097b9a86c11b8180951547f191f8729263702e53da  aider-main.zip
778983efb9627a6727b89b6688a7785b4d585be62bc9a21c2d18e0fc5665b850  codex-main.zip
2529f113f0a9cef384d785431cde3f3c98cbf5971e03956862662c85b73129b8  software-agent-sdk-main.zip
f1fe427dd896d138352f04611d868f65efaab4ba35cf49424266896761cf696e  cwc-long-running-agents-main.zip
