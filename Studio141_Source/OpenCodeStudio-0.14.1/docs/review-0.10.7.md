# OpenCode Studio 0.10.7 — PTY + Browser 工作区源码审查与验收

## 参考材料与取舍

- 用户提供 OpenCode v2.5.1 `packages/core/src/pty/pty.ts`：Proc 的 onData、onExit、write、resize、kill 生命周期；`packages/core/src/pty/protocol.ts`：绝对输出 cursor、64KiB replay 分块、UTF-8 输入；`packages/gui-plugins/src/terminal/renderer.tsx`：会话归属、标签选中、创建后焦点和资源释放。独立 Go ConPTY/原生 JS VT 实现，使用已认证的本地 HTTP 游标轮询而不是上游 WebSocket，保留内核和单 EXE 构建，不引入 Node/xterm。
- 用户提供 Codex `codex-rs/core/src/tools/handlers/unified_exec/write_stdin.rs`：对已有会话写入字符及等待输出的操作分离。新增 Agent PTY 的 terminal_exec、write_stdin、terminal_end；仅 Agent 自己创建的终端可访问，启动和非空输入均单独审批，轮询不重复执行。非只读/计划、32K+ 模型才注入；严格验收禁止 PTY 执行工具，仍要求前台实际验证。与当前任务/命令预算绑定，不自动重放。注意：现有授权 Shell/MCP 仍以系统用户权限运行，这不是操作系统安全隔离。
- 用户提供 OpenCode `packages/gui-plugins/src/browser/address-machine.ts`：地址编辑与页面报告分离；`browser/cdp.ts`：浏览器目标会话及错误/取消语义；`browser/capture.ts`：截图尺寸及资源管理；`browser/chromium.ts`：上游实际依赖 Electron WebContents、CDP、页面状态机。没有把上游完整 Electron/CDP 体系机械移植至 Go。采用原生 WebView2 子进程、独立配置和地址导航；仅实现用户直接操作的浏览器工作区，非 Agent CDP 自动化工具，不是假 iframe。
- Microsoft SDK：使用用户上传的 `microsoft.web.webview2.1.0.3650.58.nupkg` 中 WebView2.h 核对接口槽位和事件 IID，沿用嵌入的 x64 Loader。截图使用 CapturePreview PNG + IStream，用户主动保存到 Downloads；不自动上传。标准 HTTPS 证书校验不关闭。

## 实现及边界

- `terminal.go`：每聊天终端、多标签、1MiB 有界字节缓冲、64KiB 页、绝对偏移及丢失提示、输入队列/实际退出码、resize、关闭。最多8个运行终端/32条记录；退出 Studio 不保留进程。手动终端与 Agent 可以并行，避免同时修改同一文件；聊天移动/归档/删除需关闭活动终端。
- `terminal_windows.go`：Windows 10 1809+ CreatePseudoConsole、ResizePseudoConsole、ClosePseudoConsole，管道独立输入/输出，STARTUPINFOEX 属性、挂起创建并先加入 Job Object 后恢复线程；PowerShell/CMD，Agent 命令使用 PowerShell EncodedCommand。`terminal_linux.go`：/dev/ptmx、ioctl、控制终端、Linux sh。无外部解释器依赖（系统 shell 除外）。
- `terminal_agent.go`：真实 PTY 启动/输入/结束、每次输入审批、12KiB 模型输出、字节偏移、任务退出/超时自动停止，手动终端工具不可访问。UI 可看 Agent 终端但禁止直接输入，避免用户秘密误入模型历史。原有后台 Shell 不变。
- `web/terminal-vt.js`：基础 VT/CSI 光标、滚动、擦除、备用屏幕、基础颜色、CJK 双宽近似；OSC/DCS 不执行（含 OSC 52）。未实现完整 xterm/Unicode grapheme、复杂 TUI 查询与鼠标、交互终端录制、持久化；不宣称完全兼容 Vim/HTOP。`terminal-browser.js/css`：底部面板、输入法、粘贴、Ctrl+C、多标签/尺寸同步，隐藏继续运行。
- `browser.go`、`browser_windows.go`：独立 WebView2 窗口地址栏、前进后退、刷新停止、截图；HTTP(S) 和本地开发服务可访问，拒绝带凭据 URL、非 HTTP(S) 及 Studio 管理端口，禁用 host objects/WebMessage、拒绝弹窗及设备权限。独立 BrowserWebView2 配置与 Studio 分离，浏览器窗口之间共享配置；正常关闭请用原生关闭按钮，Studio 管理窗口可强制结束子进程。浏览器窗口列表仅记录初始 URL，关闭后移除。截取可见页面而非整页，PNG 编码后大小检查32MiB。网站登录弹窗、特殊协议或 frame 可能受限。外部网页仍具有浏览器常规联网能力，不是 OS sandbox。无嵌入式浏览器标签页/CDP/Agent 点击输入/DOM 快照；Windows WebView2 GUI 尚未实际运行验证。

## 验证

- Go Linux `go test -race -v ./...` 131 个顶级测试全部通过（含真实 Linux PTY、输入/输出/退出码/尺寸/取消、Agent PTY 审批及隔离、URL 校验/缓冲与旧功能回归）。`go vet ./...` 通过。
- 所有 web/*.js 语法检查、4套 Node JS 测试（Markdown、studio-tools、workbench、VT）通过。Windows x64 GUI EXE 和 Windows 测试二进制均交叉编译成功。新增 TestWindowsConPTYIntegration 可在 Windows 真实环境运行，但未在当前 Linux 环境执行。
- 当前容器无法运行 Windows ConPTY/WebView2。没有声称完成 Windows 实机界面、截图、进程清理、第三方网站或真实模型联调。GUI 使用手动交互，需要 Windows 10 1809+ / Windows 11 与 WebView2 Runtime。
