# OpenCode Studio 0.10.9 — Browser 诊断与可靠性改造

## 源码依据与独立实现
基线：用户提供的 Studio108_Source.zip。核对用户上传的 OpenCode v2.5.1：
- `packages/gui-plugins/src/browser/diagnostics.ts`：订阅 Runtime.consoleAPICalled、Runtime.exceptionThrown、Log.entryAdded 与 Network 请求/响应/失败/完成事件；分离 console 与请求缓存、处理重定向、限制保留数量。
- `packages/gui-plugins/src/browser/diagnostics-machine.ts`：请求生命周期状态机（本版只实现核心事件，不复制 ExtraInfo/完整 hop、WebSocket 及跨 CDP session 链）。
- `packages/gui-plugins/src/browser/cdp.ts`：事件订阅与取消、等待轮询；`packages/plugin-browser/src/tools.ts`：等待条件、未满足状态、审批与动作分离。
- `packages/gui-plugins/src/browser/capture.ts`：原始画面尺寸、缩放与截图预算限制；`page-log.ts`：敏感地址信息最小化原则。诊断工具仍保留必要 URL 路径（不是 OpenCode 的纯 origin 崩溃日志）。
- Microsoft WebView2 SDK 1.0.3650.58：核对 ICoreWebView2 GetDevToolsProtocolEventReceiver vtable 42、receiver add slot 3、event args get_ParameterObjectAsJson slot 3、事件处理器 IID。独立 Go/JS 实现，不引入 Electron、Playwright、Node 或额外浏览器运行时。

## 实现与设计取舍
1. `browser_diagnostics_windows.go`：在 Agent 首次导航前注册7类 CDP 事件并启用 Runtime/Log/Network，使用已有 UI 线程 COM 调度。诊断初始化失败明确退出；初始导航失败状态可保留供诊断/重新导航。事件 JSON 有大小上限，处理后只保留允许字段。未注册手动浏览器。
2. `browser_diagnostics.go`：每窗口独立内存缓冲，console/network 各256条，最老记录淘汰；事件丢弃计数，单页12KB、默认30条、最大100条、错误过滤及关键字、0基偏移。重定向按 hop 保留，记录 HTTP 状态码、失败/取消、可用耗时；没有响应正文、请求正文、Header、Cookie 或对象展开。URL 移除账号、密码、query、fragment；日志字符串、异常文本和 URL 路径仍可能含敏感信息。未实现完整脱敏，不能视为安全的云端传输。模型审批后的工具结果仍存聊天历史（未加密）。
3. `browser` console/network/wait：原有权限机制不变，拒绝审批不执行；诊断不依赖页面完成加载。wait 只观察 AX/页面状态，支持 loaded/url/text/text_gone/element；元素条件是可访问控件名称匹配，不保证可见或可点击。默认5秒、最大15秒，未满足正常返回 not_met，不关闭窗口；实际 IPC 超时仍关闭连接且不重放。单个 CDP 请求可能占用超过条件等待预算，受外层25秒子进程和35秒父进程请求约束。AX 控件状态变更使旧引用失效。
4. `browser.go` + `web/terminal-browser.js`：用户主动读取本聊天 Agent 窗口的诊断记录，过滤/翻页，安全文本节点渲染，防止关闭后异步结果覆盖。不会自动发送模型或持续轮询。诊断请求与 Agent 共用串行 IPC，繁忙时可能超时；若实际请求超时沿用连接终止策略。
5. `screenshot(full_page=true)`：读取真实 CSS content size，CDP clip + captureBeyondViewport；原始 CSS 尺寸上限16384边长/16MP，目标4096边长/4MP，实际图片仍受父进程2MiB及4096像素校验。默认可见截图保持。懒加载、虚拟列表、固定元素、设备缩放可能影响结果；不自动滚动加载或拼接。

## 明确边界
继续采用独立原生 WebView2 窗口，未实现主界面内嵌标签页、跨 iframe/OOPIF 事件及定位、复杂原生 select 专用操作、WebSocket 帧、请求/响应正文、HAR、性能追踪、完整自动化测试报告。不是操作系统/网络沙箱。没有关闭 TLS 或浏览器隔离。真实 WebView2 Windows GUI/CDP 尚未运行，所有 Windows 代码仅交叉编译；新增 `TestBrowserWindowsLive` 夹具实际运行需要 Windows 交互桌面及 WebView2 Runtime。

## 实机测试方法
在 Windows 安装 Go 1.23+ 与 WebView2 Runtime，解压源码和发布包，在源码根目录 PowerShell 执行：
```powershell
$env:STUDIO_BROWSER_TEST_EXE = 'C:\\path\\OpenCodeStudio.exe'
go test -run '^TestBrowserWindowsLive$' -v -timeout 3m
```
夹具使用本地 HTTP 服务，不需要模型密钥，检查真实 console.error、HTTP 500、条件等待、输入、点击、可见及整页截图。未在本容器运行该测试。

## 本次构建实测
- Linux Go Race 全量回归：141 个顶层测试全部通过。Go Vet、全部 JS 语法检查及5个 JS 测试脚本通过。
- Windows amd64 主程序和测试程序交叉编译成功；20 项内嵌资源逐字节核对通过。
- EXE SHA-256: `478c8c4f17a1f675ba02cfb98548f91c52ae50a9e1043078a53f7010dde074ab`。
- 未执行 Windows 实机测试。
