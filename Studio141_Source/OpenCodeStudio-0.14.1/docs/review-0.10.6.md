# OpenCode Studio 0.10.6 — 工作台工具改造审查

## 基线与参考源码

以用户提供的 `OpenCodeStudio_0105_Source.zip` 为基线，实际检查 `v2.5.1` 中以下文件。没有引入 OpenCode 的 TypeScript/SolidJS 运行时，以下为独立 Go/JS 实现而非逐行移植。

| 上游源码 | 借鉴 | 取舍 |
|---|---|---|
| `packages/app/src/workspaces/files/content-machine.ts` | 文件加载代次、按目录隔离内容状态 | 本地编辑器草稿和文件读取分离，异步返回校验；尚未实现文件监视器 |
| `packages/app/src/workspaces/files/view-cache.ts` | 文件独立的滚动、选区状态 | 进程内保存最多24个打开文件；不将未保存草稿自动写入磁盘 |
| `packages/app/src/providers/models/picker-sections.ts` | 收藏、最近使用、提供商分组、去重 | 已配置模型分组，不引入价格或免费模型目录推断 |
| `packages/app/src/providers/models/search.ts` | 模型搜索 | 名称、提供商、真实模型 ID 的多词过滤 |
| `packages/app/src/providers/connect/mcp-machine.ts` | 明确连接/断开状态与操作代次 | 表单保存与连接独立；保留原有审批、stdio/HTTP 协议；未移植 OAuth |
| `packages/app/src/session/timeline/turn-diff-machine.ts` | 差异作为独立视图 | Agent 审查记录与真实 Git 工作区分开 |
| `packages/core/src/plugin/vcs/git.ts` | 真实 Git 状态、按文件差异及预算控制 | 独立暂存/未暂存/未跟踪视图；仅支持仓库根目录；不做自动提交 |
| `packages/core/src/git.ts` | 字面 pathspec、安全输出界限、差异读取 | 限制外部 diff/textconv、可选索引锁；不等同 Git 沙箱 |

## 实际改造

- `studio_review.go`：真实 Git 状态与差异、按文件读取、回滚令牌校验、本地模型收藏及最近使用持久化。Git 命令使用独立参数、禁止交互，输出严格有界。未暂存回滚仅限可支持的普通文本，拒绝特殊属性、二进制、删除、未跟踪、重命名和无文本修改情况；不修改索引。外部 Git/文件进程仍存在最终校验与替换间的竞争窗口，不是事务隔离。
- `workspace_files.go`：4 MiB UTF-8 编辑端点，保存前校验哈希、保留统一 CRLF，混合换行只读；前台或后台任务涉及重叠工作区时禁止手动写入；选行引用可从 4 MiB 以内文件取局部内容，仍执行原附件上限。
- `web/studio-tools.js`、`web/studio-tools.css`：多标签文本编辑、内存草稿、查找替换、基础高亮、行号、选行引用、Git 过滤和差异行号、模型搜索及收藏、MCP 图形表单与工具详情。小文件高亮为原有 Markdown 词法子集，超过 60000 字符使用纯文本；无 LSP/语义诊断。
- `mcp.go`：保存配置仅断开已变化或移除的服务连接，未改变配置的服务保留现有进程和状态。使用完整配置映射保存，未提供多客户端并发编辑版本控制。
- `core.go`：模型列表返回上下文、真实模型 ID、Provider、图片/PDF 及推理配置元数据，不返回 API Key。推理强度编辑仍走已有模型设置。

## 测试与限制

Go 全量 Race 测试、Vet、JS 语法、Markdown/Workbench/Studio-tools DOM 契约测试均通过。五项新增 Go 主测试覆盖真实 Git 暂存与未暂存差异、中文及空格文件名、重命名、过期回滚令牌、保留暂存区、Git 输出硬上限、CRLF 大文件及后台冲突、收藏重启恢复、真实 stdio MCP 未变连接保留。Windows x64 主程序及测试二进制交叉编译通过。DOM 契约测试使用模拟节点及受控 API，真实 Chromium 联调在本地 URL 导航时被 `ERR_BLOCKED_BY_ADMINISTRATOR` 阻止，未规避策略。Windows WebView2 真实布局、DPI、剪贴板、真实模型及第三方 MCP 未实机验收。Git 审查需本机安装 Git 且信任仓库（Git 配置/过滤器不是沙箱）；忽略子模块、每文件补丁最多 512 KiB，未跟踪文本预览最多 256 KiB，单次 UI 显示最多 4000 行。手动编辑草稿仅当前进程保留，退出前需保存。明文 MCP 配置值仍为本地文件，建议使用环境变量引用。未实现完整 Monaco 编辑器、LSP、并排 Diff、分块回滚、Git stage/commit、MCP OAuth/工具独立启停。

测试日志：`docs/test-0.10.6.log`。历史版本的 README 章节保留，不代表当前限制未发生变化。
