# 0.10.3 官方工具文档对照审查

依据：https://opencode.ai/docs/tools/；用户提供 OpenCode v2.5.1 ZIP。文档现行功能与归档版本可能有差异；本程序使用独立 Go 实现，不依赖上游运行时。

| 官方工具 | 本程序实现及边界 |
|---|---|
| read | read_file：文本/目录分页、长行截短；PNG/JPEG/PDF 原生媒体，受模型能力及本地大小限制；无 GIF/WebP |
| glob | glob_files：递归、路径范围、隐藏开关、数量限制、单组花括号；非完整 ripgrep glob |
| grep | grep_text：Go RE2 正则、字面匹配、大小写、include、路径与结果限制；旧默认字面匹配，非完整 PCRE/ripgrep |
| edit | edit_file：唯一精确替换或 replaceAll；另有 edit_ranges；无模糊替换 |
| write | write_file：创建父目录、工作区与审批校验 |
| patch | 多文件新增/更新/移动/删除，精确 @@ 多段，预检及进程内尽力回滚；无命名锚点、非崩溃原子 |
| shell | 前台 PowerShell (Windows)/sh (Linux)，workdir/timeout，权限审批、退出码、日志；无后台进程管理 |
| webfetch | Markdown/text/html、超时、长输出日志、审批和公网保护；基础 HTML 转换、无 JS |
| websearch | 原有 Exa 专用 MCP 接入，非通用 MCP 客户端 |
| question | 单选/多选/自填、取消，UI 与模型消息关联 |
| skill | 原有项目级 load_skill，未实现完整资源、全局发现及动态扩展 |
| sessions | 当前会话 rename/move，移动在工具批次结束后提交，权限回到逐次审批；非跨会话调度 |
| worktrees | 真实 Git create/list/remove，仅管理自身登记的工作树，保护未提交内容与活动会话；需要 Git |
| subagent | 未实现独立子会话、后台执行及跟进 |
| execute | 未实现 Code Mode JavaScript 沙箱，不以任意 shell 替代 |
| Browser | 未实现附加浏览器及自动化运行时 |
| generate_image | 未实现提供商原生图像生成 |
| MCP / 扩展 | 仅 Exa 专用适配；通用发现、动态工具注册、认证未实现 |

原有 todo、天气、表格、日志及上下文压缩保留。新工具按模型上下文和权限开放。

## 实际参考的上游源码
- `packages/core/src/tool/plugin/{read,glob,grep,edit,write,patch,shell,question,skill,opencode,subagent,webfetch,image-generate}.ts`
- `packages/core/src/tool/patch-grammar.txt`
- `packages/core/src/worktree/git.ts`
- `packages/core/src/session/runner/to-llm-message.ts`
- `packages/ai/src/protocols/{openai-chat,open-responses,anthropic-messages}.ts`
- `packages/core/src/codemode/bun.ts`、`packages/core/src/mcp/client.ts`（分析依赖及架构，未实现）；Browser 仅核对文档及目录，未移植。

## 实现位置
`basic_tools.go`、`basic_files.go`、`basic_patch.go`、`basic_worktree.go`、`basic_web.go`、`questions.go`，原有 agent、workflow、provider 协议、web/app.js 等配套修改。

## 取舍与限制
不新增 Node/Bun、Python 或 OpenCode 运行时。保留工作区限制和现有审批；前台 shell 仍不是 OS 沙箱。Patch 多文件写入不是数据库事务，外部进程及崩溃可能造成部分变更；不会保证任意外部修改下可回滚。原生媒体协议支持不等于真实模型必定支持该媒体。PDF 不额外解析。测试使用 Linux、Git 和受控 HTTP 服务，不代表 Windows GUI、云端服务或本地 Strata 实机验收。未实现项目不计入通过项。
