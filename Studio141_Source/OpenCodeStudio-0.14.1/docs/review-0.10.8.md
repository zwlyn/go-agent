# OpenCode Studio 0.10.8 — Browser Agent 自动化审查

## 源码学习与技术取舍

实际检查用户提供的 OpenCode v2.5.1 源码包：

- `packages/gui-plugins/src/browser/snapshot.ts`：利用 Accessibility.AXNode、backendDOMNodeId、稳定短引用、可交互控件识别、有界文本和隐藏可编辑区域内容。本版用真实 CDP AX 树、每个快照新引用、查询/仅控件/分页，未复制复杂排名、跨框架引用及持久化引用机制。
- `packages/gui-plugins/src/browser/cdp.ts`：原生 CDP 请求、关闭/取消错误及等待策略。本版使用 WebView2 `CallDevToolsProtocolMethod`，不启动公开调试端口、不依赖 Electron；COM 仅 UI 线程调用，后台 stdio 串行请求。
- `packages/gui-plugins/src/browser/capture.ts`：截图的尺寸、时限和资源约束。保留截图尺寸和时间限制，使用 viewport JPEG 原始截图，未移植全文或元素截图及动态缩放算法。
- `packages/plugin-browser/src/tools.ts`：区分页面导航、动作参数校验及工具输出。本版用单一 `browser` function tool 枚举动作，而不是全部上游 browser namespace；不开放任意 JavaScript、网络拦截或 Cookie 查询接口。
- 用户提供 Microsoft WebView2 SDK 1.0.3650.58 头文件：核对 ICoreWebView2 vtable slot 36 CDP、slot 15 NavigationCompleted、事件 IID，ICoreWebView2_4 slot 75 DownloadStarting 等，沿用嵌入的 Loader。

## 实现

`browser_agent.go`：独立 Agent 子进程私有 stdio JSON，限流和错误关闭；owner 校验，不开放用户手动窗口；每动作（list 除外）必须审批，展示 URL、引用和上次快照可见名称。上下文>=16K（或默认）且联网开启、非只读/计划时注入工具。打开、导航、前进、后退、刷新、快照、点击、普通文本输入、滚动、截图、关闭。原有用户手动 Browser 功能保留。进程退出/聊天删除/软件退出清理，单窗口独立 profile，退出后尝试删除缓存。Agent 窗口正常任务结束后保留；最大8个总窗口。

`browser_ax.go`：真实 AX 树遍历，忽略 editable 子树和 value；有界分页及 query/interactive_only 筛选。引用含随机快照前缀，导航代次校验，动作前重新 AX 树并核对 backendDOMNodeId/role/name；禁用项不分配引用。通过 DOM.scrollIntoViewIfNeeded、Page.createIsolatedWorld、DOM.resolveNode、固定元素检查函数及 Input.dispatchMouseEvent/Input.insertText，发送真实 CDP 输入事件；输入前检查实际输入类型、可见性、焦点。不支持 iframe/Shadow DOM 的完整操作、文件上传、密码填写、任意脚本、复杂控件、浏览器全套自动化。页面仍可能在检查与动作之间变化，事件发送不证明业务成功，要求再次快照验证。

`browser_automation_windows.go`：导航起止 ID、源地址代次、私有 IPC、COM 调用及回调，25秒子进程动作预算，35秒父请求预算。无重试/重放，取消在途操作关闭连接。Agent 禁止下载/默认脚本弹窗，继续禁止宿主对象、web messages、非 HTTP(S) 导航、设备权限和新窗口；Studio 端口检查包含前导零端口。网页仍有普通浏览器网络访问能力，允许用户批准的内网开发服务，不是网络/OS 沙箱。审批不是对每个自动加载子资源的批准。已获准 Shell/MCP 仍具当前用户权限。

`web/terminal-browser.js`、`index.html`：手动/Agent 窗口分离显示；手动初始 URL 与 Agent 最近一次工具成功读取的 URL/标题明确区分。Agent 截图按现有图片能力、每张2MiB、最大4096像素及活跃轮次媒体预算，作为模型原生图片工具结果保存在未加密历史；手动截图依然保存 Downloads。无新增外部运行时依赖。

## 验证范围

新增5项 Go 主测试：AX 隐私及分页/有界输出、快照引用和点击/填写/页面变化及焦点防护、导航/滚动/截图 CDP 合约、IPC 取消不重放、工具审批/跨聊天/手动窗口隔离及 JPEG 原生回传（三种模型协议序列化）。使用受控 CDP 替身和真实 Go 管道，并非真正 Windows 浏览器交互。保留原有地址隔离测试。`browser_windows_live_test.go` 提供可选真实 WebView2 夹具；设置 STUDIO_BROWSER_TEST_EXE 为已编译 EXE 后在有 WebView2 Runtime 的 Windows 桌面运行 `go test -run TestBrowserWindowsLive -v`，验证本地 HTML 的真实输入、点击、页面更新、截图。该测试仅交叉编译，未执行。全量 Race、Vet、JS 单元/契约及 Windows 构建见日志。

限制：未验证 Windows GUI、真实 CDP 事件及真实 Strata 模型；不宣称真实网站 E2E 通过。未实现嵌入主界面的浏览器标签、网络/Console 面板、跨 iframe、完整表单控件、浏览器自动化脚本或 Playwright 兼容。页面内容可能包含敏感数据，用户审批快照与截图后才发送当前模型；隐藏编辑值不等于自动脱敏。关窗、取消或进程崩溃后可能残留缓存，且已执行点击的副作用不会回滚。
