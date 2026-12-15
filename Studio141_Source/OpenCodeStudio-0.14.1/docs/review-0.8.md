# 0.8.0 源码对照及验收

上游依据：用户上传的 `/mnt/data/v2.5.1` ZIP 中 `opencode-2.5.1/`，非网络推测。

| OpenCode 实际源码 | 实际行为 | Go 0.8 对应模块 | 有意限制 |
| --- | --- | --- | --- |
| packages/core/src/plugin/plan.ts | Plan agent 禁止项目编辑，计划目录可在用户明确请求时写入 | workflow.go, agent.go | 不创建计划文件；完全禁止写文件和命令；显式手动切换权限 |
| packages/core/src/tool/plugin/todo.ts | todowrite 更新待办，pending/in_progress/completed/cancelled | todo.go, core.go, web/app.js | 最多 24 项，最多一项进行中，模型声明不等于已验证 |
| packages/core/src/config/plugin/instruction.ts; instruction-discovery.ts | 发现项目与全局指令；AGENTS.md 优先，CLAUDE.md 兼容回退 | project_context.go | 仅选定项目根目录，每轮重新读取；不自动扫描上级、家目录或远程 URL |
| packages/core/src/config/plugin/skill.ts; tool/plugin/skill.ts | 发现技能目录及兼容来源，按 ID 加载技能 | project_context.go, agent.go | 项目内三类目录，简单单行 description，最多 24 项；不支持完整 YAML、远程或全局技能 |

验证：Go 单元和本地 HTTP 模型替身端到端测试实际运行；JS 语法与 DOM 绑定检查；Windows x64 交叉编译；Windows DPAPI、原生 WebView2、真实远端模型未验证。浏览器自动化在 `page.goto` 被 ERR_BLOCKED_BY_ADMINISTRATOR 拦截，未到达实际界面交互。测试脚本保留，可在允许 loopback 的 Chromium 测试环境运行。

已知风险：批准命令非操作系统沙箱；模型可接收已选项目规则与读取结果；项目技能可能包含不可信指令，不授予额外权限；未实现 MCP、全局规则、分层子目录规则、真正语义压缩、图片附件、Git Worktree。没有改变原 0.7 密钥及权限机制。
