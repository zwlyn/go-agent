# OpenCode Studio 0.13.6 — 智能上下文与多 Agent 协作（第一阶段）

## 实现范围
基于 0.13.5。复用原 Subagent、Tool Engine、权限、Job 和模型协议层，不增加第二套 Runtime 或第三方 SDK。`subagent` 的可选 `investigations` 支持 2–3 个独立问题，`parallelism` 为 1 或 2；组默认前台串行，每个分支最多 6 个模型决策轮次，组继承原 Job 的 10 分钟期限。Core 的全部子 Agent 共享 2 个模型调用槽位（不限制主 Agent 或其他进程）。失败保留分支状态及其他调查结果，不假装成功；取消不自动重放。

共享证据缓存最多 48 页、1 MiB 文本，仅缓存不超过 256 KiB 的普通文本文件；按实际文件内容 SHA-256、路径、分页参数去重。每次复用重新读取文件字节并校验，而非直接复用 mtime；不减少底层字节读取，不提供原子快照。前一批分支的完整小页面只有在下一分支问题明确提及原路径、当前内容校验相同且上下文预算允许时，才作为明确标记的不可信宿主观察加入下一分支输入（最多约 300 估算 tokens）。未虚构模型工具调用。汇聚保留每个分支状态、模型用量、去重后的真实读取证据和版本冲突标记；报告预算 800–1800 估算 tokens。不保证语义结论正确，不能替代父 Runtime 的独立验收。Job 保存有预算的汇聚报告，完整共享索引只存在当次组内；未实现跨重启断点续接。

## 参考源码与取舍
已实际查看提供的 `eino-main.zip`：`adk/agent_tool.go`、`adk/prebuilt/supervisor/supervisor.go`；后者明确不推荐大多数场景采用全上下文共享 Supervisor，建议 AgentTool/DeepAgent。查看 `adk-go-main.zip`：`agent/workflowagents/parallelagent/agent.go`，借鉴独立分支、取消传播、结果汇聚。采用现有 Go 内核适配，不复制 SDK，不声称完整实现上游。来源和 Apache-2.0 声明见 `third_party/eino/`、`third_party/adk-go/`。

## 实际 Runtime 对照
同一版本内对照原单子 Agent 调用方式和新增分组方式；固定模拟 HTTP 模型，实际文件读取及父 Agent 写入 `result.txt`，独立断言精确值及原文件不变。非真实 Qwen 推理、非官方 SWE-bench/Terminal-Bench。输入为统一估算，并非真实 tokenizer 或 GPU 吞吐。6/6 产物通过。

| 场景 | 方式 | 父/子请求 | 输入估算 tokens |
|---|---|---:|---:|
| 未明确共享文件路径 | 原独立委派 | 3/6 | 20548 |
| 同上 | 串行分组 | 3/6 | 21749 |
| 同上 | 双并发分组 | 3/6 | 21749 |
| 明确共享文件路径 | 原独立委派 | 3/6 | 20662 |
| 同上 | 串行分组 | 3/4 | 19993 |
| 同上 | 双并发分组 | 3/5 | 20906 |

明确共享路径时，串行总决策轮次 9→7，输入估算下降 3.24%，三次逻辑读取只解析一次，另外两次由宿主重新校验内容。双并发前一批内无法复用后到的结果，仅投影一次，输入估算反而增加 1.18%。未明确共享路径时，分组报告元数据使输入增加 5.84%。故不强制所有任务进入多 Agent，不能将这些数据外推为通用任务速度提升。

## 验证与构建
- 首次 `go test -json -count=1 ./...` 因执行环境超时中断，已记录470个通过节点，无失败；剩余23个根包顶层测试补跑并返回0。合并去重共266个顶层、503个含子测试节点、15个Go包通过，36个旧 Harness 故障注入子用例通过。
- 新增专项及原只读子 Agent 测试 `-race` 返回0；未运行全量竞态检测。
- Go Vet、六组 Node 测试、Windows x64 GUI 和控制台 EXE 交叉编译均成功；GUI EXE 内嵌 WebView2Loader 原始字节校验通过。未执行 Windows 实机或真实模型测试。
- 复现：`go test -v -count=1 -run 'Test136' .`，`go test -race -count=1 -run 'Test136|TestBackgroundSubagentIsolatedAndReadOnly' .`。原始日志见 `docs/verification-0.13.6/`，统计见 `Studio136_Benchmark.json`。控制台 EXE 保留原 Benchmark CLI；新增专项由 Go test 执行。

## 下一阶段
优先引入基于真实 provider usage 的预算校准和本地模型实际吞吐测试，再决定是否自动选择并行策略。随后做分支检查点、显式安全恢复（不自动重放未知副作用）、更完整的类型感知分析以及独立真实任务 Benchmark。当前不声称完成这些能力。
