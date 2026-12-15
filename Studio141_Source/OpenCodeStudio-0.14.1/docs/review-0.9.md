# 0.9.0 源码审查与实现对照

检查用户提供的 v2.5.1 原始源码（非使用线上猜测）：
- `packages/app/src/home/projects/menu.tsx`：项目有新建会话、历史、导入、编辑、文件管理器、通知、隐藏等独立操作。
- `packages/app/src/home/sessions/search.ts`：全局搜索状态与延迟/取消；`packages/app/src/session/timeline/search-controller.ts`：消息部分抽取及命中定位。
- `packages/core/src/filesystem/search.ts`：文件/目录索引与 Ripgrep；其 find 是文件名检索，并不等同内容 grep。本版明确把聊天、文件内容两类搜索分开，由 Go 自研扫描，不依赖 rg/npm。
- `packages/app/src/settings/pages.ts`：常规、外观、通知、快捷键、项目、工作区、提供商、模型、角色、密钥、扩展、服务器、实验、关于。参考分类，只展示已经实际实现的设置，不放无效按钮。
- 用户截图 Codex：项目菜单置顶、编辑、资源管理器、归档聊天、移除项目；聊天菜单重命名、置顶、未读、新窗口、移动、分支、复制、归档、删除。本版对应功能已经有真实后端或 OS/剪贴板操作，分支仅完整历史，无指定消息分叉、Worktree。

原 0.8 的 renderSessions() 仅 title+directory includes(q)，项目仅临时分组，设置直接弹出模型配置。新版本改为独立 projects.json、metadata/move/delete API、独立窗口共享服务、聊天/文件搜索及预览接口、preferences.json，旧菜单已清理。文件搜索不持有 Agent 的全局锁；聊天按会话获取安全快照后释放锁再进行匹配。所有搜索仅本地执行。

安全与不足：不支持系统沙箱；项目/会话记录明文存储，密钥仍用 DPAPI。搜索默认排除常见构建目录，不支持完整 .gitignore、GBK/UTF-16 和跨行文件正则；有明确限额。Go 正则全词为 ASCII 单词边界。Windows 资源管理器、新窗口、WebView2/DPAPI、真实模型未实机验收。浏览器管理策略拒绝导航，UI 测试失败保留日志。源文件工具仍非 OS 沙箱。
