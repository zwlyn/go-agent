# OpenCode Studio 0.13.4 — Hybrid Retrieval + Change Impact Candidates

## 范围与来源
以 Studio133_Source.zip 为基线；重新检查用户提供的 Aider `aider/repomap.py:get_ranked_tags`（已有图排序来源）和 Codex `codex-rs/app-server/src/fuzzy_file_search.rs`（有限结果、稳定排序、可取消设计）。本轮新增的 BM25 与 Reciprocal Rank Fusion 为标准算法的独立 Go 实现，并非 Codex 或 Aider 原样移植。无新增第三方运行时依赖；保留原 Aider Apache-2.0 来源及许可证。修改 `internal/repomap/hybrid.go`、`repo_map.go`，新增测试与版本说明。原 `Rank` 和标签缓存不变，默认仍为 graph。`strategy` 为可选参数；权限、扫描范围、任务契约保持不变。

## 机制
- hybrid：在符号名称及路径拆词上计算 BM25（k1=1.2, b=0.75），符号词频权重高于路径。保留图排序和词法排序各前100个候选，用加权 RRF（常数60，图权重1、词法2）合并；完整显式标识符优先，复合标识符覆盖补偿。有词法候选才融合，无候选退回原图排序。使用旧文件/图/输出预算；非全文、非向量语义检索。
- impact：区分大小写的一个标识符，列出定义行号和候选引用文件计数。跨类型/包同名误匹配仍可能存在；Go AST 标识符不等于真实调用关系，其他语言是词法近似。定义歧义、零定义、候选截断与扫描限制显式提示。不是完备的影响集或测试范围依据。执行真实验证仍必要。
- 无额外模型调用，仅在现有 `repo_map` 被选择且显式 strategy 时执行。

## 实测
6个定向合成多语言检索反例（Go、Java、Python、JS、TS、Rust）：原 graph 的目标均未进前10，hybrid 的目标均为第一名。Recall@3 0/6 → 6/6，MRR@10 0 → 1。刻意针对旧算法的缺陷，不能外推到通用检索准确率。另有精确符号、无词法候选、倒序输入确定性、取消请求及同名歧义测试。
真实 Runtime + 确定性本地 HTTP 模型：hybrid 定位后 impact 列表生成报告，独立文件契约通过，原始文件全部未改，5次模型请求，累计输入估算27080。不是实时 ChatGPT/Qwen 推理。旧181文件三策略任务回归：6/5/5次请求，31830/25671/26844估算 tokens，均通过独立验收；扩展工具 schema 使 auto 路径估算略增125 tokens。

181个文件完整工具微基准，热符号缓存，Linux，三次中位数：

| 模式 | ms/op | B/op |
|---|---:|---:|
| graph | 24.596 | 18,731,460 |
| hybrid | 36.779 | 20,878,001 |
| impact | 3.873 | 3,360,013 |

混合模式存在额外计算成本；impact 的输出任务与另外两种不同，其耗时不能理解为同质量检索加速。工具耗时不等于 Agent 端到端耗时。保留默认 graph。

## 测试与发布
首次全量 `go test -json` 被执行环境中断，14个 internal 包已完成；根包剩余23个顶层测试单独补跑成功。两份日志去重共260个顶层测试、489个含子测试节点，15个包，0个失败记录；36个原 Harness 故障注入子测试通过。仅 repomap 模块 `-race` 通过，未执行全量竞态检测。Go Vet、6个 Node 测试、Windows x64 GUI 与控制台 Benchmark 两个 EXE 编译通过，已检查 PE 文件和内嵌 WebView2Loader 原始字节。未执行 Windows 实机、真实 LLM、官方 SWE-bench/Terminal-Bench。独立 Benchmark EXE 保留原 CLI；新增检索基准使用 Go test 运行。

复现：`go test -count=1 ./...`；`go test -race -count=1 ./internal/repomap`；`go test -v -run 'TestRepoMapImpact.*134' .`；`go test -v ./internal/repomap -run 'Test(Hybrid|Impact).*134'`；`go test -run '^$' -bench '^BenchmarkRepoMapHybrid134$' -benchmem -benchtime=200ms -count=3 .`。

## 后续
使用真实多语言仓库和独立缺陷任务比较检索策略，再进行类型感知关系、验证范围建议、按需上下文预算和模型驱动消融。不要用同名引用统计代替可靠的调用图，也不要以检索指标冒充 Harness 任务成功率。
