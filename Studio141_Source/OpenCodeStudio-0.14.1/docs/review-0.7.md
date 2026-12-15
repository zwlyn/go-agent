# 0.7.0 产品和代码复核

基线：用户提供的 0.6.3 完整源码 ZIP。参考 OpenAI 官方 Codex 文档：
- https://developers.openai.com/zh-Hans/docs/config-file/config-basic （approval_policy 与 sandbox_mode 分离）
- https://developers.openai.com/blog/codex-as-a-platform （任务、流式事件、中断及审批处理）
- https://developers.openai.com/blog/mastering-codex-remote-for-engineering （队列、引导、worktree、审查）

发现并修复：
1. `web/index.html` 原“审批模式”是 span，无操作入口。`agent.go` 只有无条件审批，没有策略选择。新增 workflow.go 与后端强制策略。
2. `core.go` 的 inbox GET 固定返回空，UI 执行中禁用发送。新增持久化排队、移除、恢复及失败/取消暂停。
3. `web/app.js` 的任务列表只显示 active 点，没有全局待审批状态；工具只在执行结束出现。新增全局状态接口、待审批筛选及运行/拒绝/失败状态，审批卡显示实际操作与参数。
4. 取消任务以前可能显示失败或成功而非中断；现在区分，取消后不会继续执行排队消息。
5. 新会话空模型引用会显示不存在的模型项，已修复。窗口标题、页面版本统一。
6. 旧版原有模型/密钥协议回归测试保留。真实远端和 Windows GUI 仍未验证。

不作虚假功能等价承诺：应用权限与 OS 沙箱不同；只读限制是后端工具级策略；文件路径检查不能抵御所有外部文件竞态；全权执行可能接触系统文件和网络，且不持久化。命令执行不保证终止全部后代进程。没有实现 Codex 的自动审批审查器、实时 steering、worktree、原生终端或完整代码审查。

验收：Go 自动化测试（含 API→模型替身→审批→真实文件、队列、中断）、race、vet、前端静态绑定、JS 语法、Windows x64 EXE 交叉编译。Playwright 浏览器真实 UI 测试在当前容器因 localhost 导航策略 ERR_BLOCKED_BY_ADMINISTRATOR 未能执行后续操作，需在允许 localhost 的正常 Windows 或 Linux 环境中运行。真实 Windows WebView2、DPAPI 及 Strata 联调仍待验证。
