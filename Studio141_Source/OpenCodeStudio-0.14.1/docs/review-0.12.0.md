# OpenCode Studio 0.12.0 — Adaptive Tool Selection + Prompt Cache

## 范围
基线为 Studio119_Source.zip 内的 0.11.9 源码；恢复上轮未完成的 0.12.0 工作目录。保持原有 Tool Engine、全权执行、严格验收、并行读取、检查点、真实失败账本及原始历史。没有新第三方依赖。

## 实现
- `adaptive_tools.go`：对主 Agent 的真实合资格目录分组；web、browser、terminal、worktree、mcp 按关键词预加载或 `discover_tools` 展开，其余核心能力保留。Excel 仍以附件资格为准；子 Agent 的只读目录保持不变。每次任务内已展开组保持可用，追加新定义而不重排既有定义。历史回查工具在自适应模式的首轮就按模型窗口提供。资格变化仍可移除工具。
- `agent.go`：每轮先按现有权限、联网配置、连接、模型窗口生成工具目录，再投影并建立不可变执行快照。直接调用隐藏且合资格工具时，由快照拒绝当前调用，随后展开对应组供下一轮使用；无自动重放，无当前轮权限提升。发现工具及隐藏调用拒绝不计成功执行证据。重复发现无新增工具时返回失败提示，沿用既有循环检测。发现本身并非审批。已开启全权的合资格工具依然自动执行，计划/只读和联网限制未改变。
- `prompt_cache.go`、`compaction.go`、`overflow.go`：将动态待办、后台状态、恢复提示从不断变动的系统前缀移动到最新 user/tool 文本的临时标记区，独立预留 token，裁剪时保留；当末尾是 assistant 等不适合的位置时仍放在系统消息内。原始用户和工具结果保留不变，工具请求/响应 ID 不变。摘要、项目规则、权限、窗口、连接变化与早期结果裁剪仍可能破坏缓存前缀。这不是模型响应缓存，也不保证服务端持有 KV Cache。
- `provider_chat.go`、`responses.go`、`anthropic.go`：读取 Chat Completions 的 prompt_tokens_details.cached_tokens 或 prompt_cache_hit_tokens、Responses 的 input_tokens_details.cached_tokens、Anthropic 的 cache_read_input_tokens。缺失和明确为零区分；异常统计拒绝显示。没有向兼容服务强制加入私有缓存参数。
- `management.go`、`core.go`、`internal/session/types.go`、前端：新增两个独立可关闭的默认开启选项，旧设置缺字段时自动使用默认。上下文悬浮信息显示合资格工具数、实际投影工具数、工具定义 Token 估算及服务端报告缓存数据。输入显示使用最近一次请求的 input usage，服务未返回则用估算值。新增可选字段保持旧 JSON 兼容。

## 对照测试（同一新版内关闭/开启优化，不是两个发行版实机测试）
`Test120AdaptiveCacheAB` 向模拟 HTTP 模型发送真实请求，执行待办、读文件、写文件、更新待办、完成任务。两组实际写入并核对文件内容，均成功，均 3 次模型请求。Linux 环境无实际 Windows Browser 工具或已连接 MCP 服务。

| 指标 | 两项关闭 | 两项开启 |
|---|---:|---:|
| 初次提供工具数 | 28 | 20 |
| 3 次累计工具定义估算 token | 13209 | 9903 |
| 3 次累计输入估算 token | 16634 | 14261 |
| 相邻系统文本完全一致 | 0/2 | 2/2 |
| 相邻工具目录完全一致 | 1/2 | 2/2 |
| 相邻完全相同的前缀消息数（两次比较相加） | 0 | 6 |

工具定义估算减少 25.0%，累计输入估算减少 14.3%。这是启发式估算，不代表模型服务实际分词、KV Cache 命中率、费用或端到端速度。模拟服务返回的 cache usage 仅用于检查数据解析、传递和展示。

## 新增测试
- Test120CatalogActivationAndPermission：动态模拟 MCP 工具未展开及同批调用拒绝；展开后有序追加，实时只读与联网资格有效；显式网页需求预加载；重复发现无进展。
- Test120RuntimeStateBudgetAndHistory：大工具输出裁剪时运行状态不丢，预算准确，原始记录不变、工具 ID 不变，assistant 尾部不改写。
- Test120CacheUsageProtocols：Chat / Responses / Anthropic 的缓存统计，零值、未知和异常区别处理。
- Test120AdaptiveCacheAB：三轮模拟模型真实文件工作，比较目录和前缀一致性；确认临时状态未写进持久化历史。
- Test120DirectHiddenCallRecovery：先拒绝隐藏 Git worktree list，再提供定义并真实执行 Git 查询。

原有两个测试适配：Plan 测试仍检查真实待办信息和计划权限，只将断言改为临时尾部；Responses 协议全目录测试明确关闭自适应选项，保留原有完整工具和真实文件回传断言。

## 验证与交付
- go test -count=1 ./... — exit 0
- go test -race -count=1 ./... — exit 0
- go vet ./... — exit 0
- 所有 web JS 语法检查及 6 个前端测试脚本 — exit 0
- Windows amd64 GUI EXE 交叉编译 — exit 0
- EXE 为 PE32+ x86-64 GUI 文件，9,493,504 bytes；SHA-256：7adfb054e8055603354cb7a33da45c82bd146b70b4bace9a51c1545a5796d45c。

## 局限和取舍
按需发现可能增加一次模型轮次；对弱工具调用能力模型或跨领域任务，可关闭自适应工具选择。词法分类不能保证识别所有需求，模型可通过 discover_tools/all 展开；不能保证模型主动发现所有能力。缓存稳定优化可能让不适应临时状态标记的模型效果变差，可独立关闭。未连接真实 Qwen/Strata，未实际运行 Windows GUI/WebView2/ConPTY，无法报告真实性能增益，也无法验证用户端 EXE 下载是否成功。下一步使用相同本地模型执行固定任务集，记录真实完成率、请求数、缓存命中、prefill/总耗时及人工干预，避免把 token 估算当作性能结论。
