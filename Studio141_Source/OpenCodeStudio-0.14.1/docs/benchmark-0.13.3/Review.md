# OpenCode Studio 0.13.3 — 增量符号索引与词法回退

## 源码与设计
以 Studio132_Source.zip 为基线。实际检查用户提供的 Aider 源码 `aider/repomap.py` 的 `get_tags` 与此前已适配的 `get_ranked_tags`。本轮将逐文件标签缓存移植为 Go 原生有界进程内 LRU，保留 Apache-2.0 来源记录，不引入 Python、SQLite、第三方 Go 依赖。

- 每次工具调用仍遍历并检查当前路径、读取文件、验证 UTF-8 与大小，再计算 SHA-256。命中仅复用解析结果，不复用旧文件清单；不会因为 mtime 相同而直接信任旧内容。删除、重命名、跨工作区及符号链接不应出现旧索引结果。文件系统并发修改仍非原子快照。
- 最多 800 个缓存条目、约 16 MiB 估算保留内存，LRU 淘汰。存放符号与引用及文件身份，不持久化源文件或缓存。该限额不是进程 RSS 硬上限。解析与查询图计算仍有开销。多个并发未命中可以重复解析。缓存默认随进程启用；不改变工具目录、路径限制和任务验收。
- 词法回退：无精确符号命中时，将 camelCase、PascalCase、snake_case 等拆分，要求至少两个不同词且完整覆盖符号组成部分才给予额外排序权重。保持精确匹配优先。此项为 Studio 自研适配，非 Aider 原版算法，非完整 BM25 或语义检索。

## 性能实测（Linux、合成 Go 仓库，三次 Go Benchmark 中位数）
181 个文件完整 RepoMap：每次实际读取文件、校验路径与内容并执行 PageRank；各组输出与无缓存基线相同。基准用精确符号查询 SettleInvoice，新增词法回退不触发。

| 模式 | 中位耗时 ms/op | 分配字节/op |
|---|---:|---:|
| 无缓存 | 60.548 | 25,517,844 |
| 冷缓存 | 53.389 | 26,599,637 |
| 热缓存 | 21.101 | 13,114,132 |

热缓存耗时减少 65.15%，约 2.87 倍加速；分配字节减少 48.61%。冷缓存样本有波动，不能据此断言首次扫描加速。分配字节不是保留内存或 RSS。

180 个文件仅标签解析微基准：无缓存 19.112 ms；热缓存 0.382 ms；每轮修改一个文件 0.527 ms。该微基准不包括磁盘扫描、图排序或 LLM 推理。

复跑 0.13.2 的三种确定性模拟模型检索策略，分别 6/5/5 次模型请求，累计输入估算 31830/25671/26719 tokens，独立产物验收全部通过。没有观测到本轮模型轮次下降；不能将工具级提速等同于端到端 Agent 加速。

## 验证与发布
- 新增内容变更（保留 mtime）、重命名、删除、符号链接、跨根目录、LRU、并发、复合名称与精确符号优先测试通过。
- 全量回归首次运行被超时中断，已补跑剩余 23 个顶层测试；两份日志去重并集：255 顶层、478 含子测试节点、15 个包、0 个失败，旧 36 个 Harness 故障注入通过。14 个 internal 包独立重跑通过。不是单次完整 go test 命令成功。
- RepoMap 模块竞态检测、go vet、6 个前端 Node 测试通过。全量竞态检测未执行。
- 两个 Windows x64 EXE 交叉编译成功，PE32+ 与内嵌 WebView2Loader.dll 原始字节校验见 results.json；未在 Windows 实机执行。独立 Benchmark EXE 保留原 CLI，新增微基准通过 Go test 执行。
- 真实 Qwen、GPT-6.2、SWE-bench、Terminal-Bench 未测试。Java/Python/Vue 等真实仓库效果尚未验证。

## 复现
`go test -count=1 ./...`；`go test -race -count=1 ./internal/repomap`；`go test -run '^$' -bench BenchmarkFullRepoMap133 -benchmem -benchtime=300ms -count=3 .`；`go test -run '^$' -bench BenchmarkTagCache133 -benchmem -benchtime=300ms -count=3 ./internal/repomap`。

## 后续重点
以真实多语言项目衡量定位正确率、端到端执行效果；比较精确搜索与图检索的预算，按证据选择而非强制使用 RepoMap。研究文件系统级增量发现、类型与调用图、混合召回及多 Agent 协作。暂不取消每次扫描与内容校验，避免未经验证的 mtime 快速路径引入过期索引。
