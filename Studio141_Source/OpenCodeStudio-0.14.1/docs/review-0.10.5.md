# OpenCode Studio 0.10.5 界面与交互审查

## 参考来源（本地实际打开）

- OpenCode v2.5.1 `packages/app/src/session/composer/activity-chips.tsx`：以真实后台工作项及状态驱动活动展示，复用不变的条目。
- `packages/app/src/session/composer/queue-panel-machine.ts`：队列同步与显示状态分离，已存在的条目不因每次同步而消失。Studio 采用签名判定和原有后端队列 API，并未移植动画状态机或拖动重排协议。
- `packages/app/src/session/session-layout.ts`：按会话和区域管理布局尺寸。Studio 采用全局本地持久布局，未实现逐会话独立布局。
- `packages/app/src/session/timeline/cursor-machine.ts`：历史定位、会话切换和跟随阅读位置分开。Studio 采用消息 ID、锚点和跟随最新状态，未实现原版虚拟化、URL hash 跳转及增量历史分页。
- Codex `codex-rs/tui/src/bottom_pane/chat_composer/footer_state.rs`：统一输入、状态与弹出层的布局和输入焦点所有权。参考的是公开 TUI 源码，不是 Codex 商业桌面客户端的 GUI 源码。

## 实际实现与取舍

- `web/workbench.css`：独立覆盖层；统一颜色、间距、工具状态、消息最大宽度及响应式面板。右工作区默认关闭，适用于聊天优先布局；可用顶部按钮重新打开。系统字体，无网络字体、CDN 或新运行时。
- `web/app.js`：历史与实时内容同一个滚动区；按消息 ID 和内容复用未变化节点，更新时保留展开状态；滚动锚点和跟随最新；新会话重置。历史 API 仍返回完整历史，不是虚拟化或增量网络传输。发生变化的消息仍会重建，选择文字可能受影响。
- `web/workbench.js`：当前聊天消息搜索和定位、活动条、真实工具状态、上下文比例、分隔线拖动与键盘操作、窄窗口处理。活动文案来源于后端状态和 SSE 事件，不是人为估计任务进度。未发生事件时只显示一般运行状态。
- `web/management.js`：不变的侧栏同步不再重建；会话切换代次保护；全文搜索定位共用聊天定位函数。`web/workspace.js`：输入框按实际内容增高。`web/extensions.js`：后台任务卡片及日志刷新阅读位置保护。
- `management.go`：独立 `/api/preferences/layout`，验证尺寸并原子保存；常规设置不会覆盖布局，布局不会覆盖主题、默认权限、压缩等参数；兼容旧配置。当前模型、工具定义、权限和执行循环不变。
- 保留原有文件、媒体、表格、MCP、审批、停止、队列和后台任务接口。未声称增加 Browser、Execute、PTY、编辑器或新工具。

## 验证范围

- Go 回归及 Race、Vet；新测试覆盖布局默认值、无效宽度拒绝、设置隔离、重启恢复。
- Node DOM 契约测试直接运行实际工作台 JS 与消息渲染代码：节点复用、展开状态、滚动锚点、回到最新、消息查询、状态、布局保存。非真实浏览器排版测试。
- Chromium 实际联调尝试在访问本地引擎时被 `ERR_BLOCKED_BY_ADMINISTRATOR` 拒绝，未绕过。附带可复现浏览器测试脚本；没有 Windows 实机截图、视觉像素级验证、WebView2 DPI 测试或真实模型验收。
