# OpenCode Studio 0.13.8 — Durable Execution 2.0 + Harness Benchmark Engine

## 结论
- 新增8项恢复审计：0.13.7 通过5/8，0.13.8通过8/8；不安全恢复错误允许2→0，安全恢复错误拒绝1→0。真实文件操作、取消模型请求、关闭并重新打开Core后验证。不是全部外部副作用恢复。
- 独立评测CLI：冻结两份测试源码及SHA-256，利用Go overlay在两个版本上执行相同的36项完成门槛审计及8项恢复审计。3组配对共264个场景执行，旧版123/132，新版132/132，三轮门槛通过。原36项审计均无回归，3轮每版共495次请求，估算输入Token分别2,557,869与2,557,859（差10，近似相同）。测试数据由确定性本地HTTP模型夹具产生，不能推断真实模型任务成功率或速度。

## 源码改造
- 参考本地 Eino `compose/checkpoint.go` 的检查点序列化与身份边界，ADK-Go `workflow/resume.go` 的待恢复与完成节点区分。不引入SDK，复用原有Go Session、TaskState、Runtime和工具权限体系。
- `internal/taskstate/state.go`：版本化契约哈希、完成文件指纹；`task_contract.go`：恢复原验收基线而非重新创建；`workspace_agent.go`、`internal/session/types.go`：原执行锁内计算写入内容指纹；`agent.go`：模型调用前保存验收条件、终态和指纹一起保存；`durable_resume.go`：核对路径和最新完成文件哈希、拒绝缺失证据或工作区漂移。已有0.13.7守卫测试中模拟的旧版无指纹成功写入现在应拒绝，增加新指纹正向验证。
- `durable138_test.go`：真实Runtime八项恢复审计，新旧两版共用；`cmd/harnessbench/main.go`：Go原生外部评测CLI。审计报告保留原始JSONL、测试SHA256、每例结果、请求和估算Token。候选缺用例、失败、旧任务结果回归、超过默认5%成本阈值均不通过。不是自动运行真实LLM的第三方官方基准。

## 复现
Windows：将0.13.7和0.13.8源码包分别解压，安装Go 1.23+及可执行的python3。打开PowerShell：
```
.\StudioHarnessAudit_0138.exe -baseline "D:\OpenCodeStudio-0.13.7" -candidate "D:\OpenCodeStudio-0.13.8" -out "D:\audit-0138" -repeat 3
```
输出目录必须不存在；只运行可信源码，在独立测试环境操作，不使用业务数据。也可在候选目录 `go run ./cmd/harnessbench` 加相同参数。退出0仅代表该专项审计门槛通过，1代表门槛失败，2代表参数或基础设施错误。原Benchmark EXE保留逐轮桥接能力，不等于自动真实模型对照。

## 回归与发布验证
- 初次全量测试执行环境中断；原始日志中已完成节点 + 三次分组回归 + 新版专项审计记录去重：274顶层、521包含父子节点、15测试包全部有pass记录，CLI包编译但无独立测试。分组三次退出码均0。原36项审计及3次配对成功。首次新增测试因HTTP夹具未释放连接超时，修正为显式释放后重跑成功。
- 专项race（恢复审计、恢复守卫、强制进程终止）、Go Vet、6个前端测试、三个Windows x64交叉编译退出0。未执行全量race、Windows实机、真实Qwen及官方SWE-bench/Terminal-Bench。
- 恢复范围：仅满足现有安全边界的普通/目标任务；文件型契约允许恢复，带必需外部命令、可选探测、规划、后台或结果未知的执行仍拒绝。旧版成功写入缺少哈希的检查点需要人工核查。哈希不防本地篡改，不是原子全工作区快照或Exactly-Once。超过128 KiB/非UTF-8写入的恢复校验保守拒绝。没有引入第三方运行时依赖。
- 原始记录位于 `docs/verification-0.13.8`。
