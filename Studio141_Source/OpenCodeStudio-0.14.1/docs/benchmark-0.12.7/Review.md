# OpenCode Studio 0.12.7 — Evidence-based Completion / Task Contract

## 实际结果
基线：原始 0.12.6 源码 + 原定向审计文件。新版：同一测试文件原样运行，未更改测试判定或独立 oracle。36/36 符合预期（原18/36）；应拒绝24/24、应允许12/12。错误允许15→0，错误拒绝3→0。全部231个顶层Go测试、400个包含父节点与子节点的测试、11个包通过；Race Detector、Go Vet、六个JS脚本、八次历史固定轨迹回放、Windows x64 GUI/console交叉编译通过。

定向审计整体请求144→165，输入估算688052→815290；应允许场景请求54→48，应拒绝场景90→117。拒绝错误完成会增加续接成本，不能宣传为全面加速。固定注入和回放不是独立模型推理，也不等于通用成功率。

## 实现
- `task_contract.go`：用户声明的有界验收 DSL，首次推理前读取声明的源及保护文件，完成时重新检查实际产物；最多16项普通 UTF-8 文本检查，每文件128 KiB上限，拒绝非规范路径及符号别名。文件匹配、精确 key=value 提取、保护文件内容不变、禁止目标存在。原值不写入验收失败提示。仅支持完全匹配的有限英文提取句式作为便利入口，不将任意自然语言转换成契约。此便利入口对应原定向测试任务形式，因此36次结果属于已知缺陷回归，不是独立泛化评测。
- `required_command`：用户指定程序、参数、工作目录，基于 executor recoveryKey、真实退出码及 evidence ID 匹配；后续可能改变工作区的操作撤销成功证据。验收不会自行执行命令。严格验收保留原有独立模型审查，命令身份不证明测试脚本语义或完整业务正确性。
- `runtime_evidence.go`：write_file/edit_file/edit_ranges 的有效目标按工具和资源路径区分，拒绝参数/路径的 preflight 仍支持重新提交正确参数，不等于执行失败被任意成功清除。
- `internal/runcontrol/execution.go`：确定性验收项参与完成闸门及无进展判断；advisory 记录可选诊断失败，保护其真实退出码；`internal/taskstate/state.go` 深拷贝新增状态字段。
- 单次明确允许的验收后可选探测：只在 goal、全部检查和待办已完成、无其他未解决失败时才有资格；仅单次 run_command 的已知非零退出码，之后所有契约仍通过才记录 advisory，不接受未知结果、后台任务或拒绝操作；不可与 required_command 同时使用。这个开关允许一项未明确命令身份的后置探测，不构成无副作用保证。
- 用户纠偏时停止已声明契约的任务，需重新提交完整新任务，避免悄悄覆盖原验收基线。无契约任务保持原完成机制。无新增依赖或工具定义。

## 使用示例
在目标模式或严格验收模式的任务消息最前面粘贴（替换为自己的路径及命令）：

```text
TASK_CONTRACT_V1
{"checks":[{"kind":"file_equals","path":"output.txt","content":"OK\n"},{"kind":"unchanged","path":"input.txt"},{"kind":"absent","path":"scratch.txt"}],"required_command":{"program":"python3","args":["-m","unittest","discover"],"workdir":"."}}
END_TASK_CONTRACT
完成对应文件处理任务，保留 input.txt 原内容并通过真实验证。
```
`extract_field` 示例：`{"kind":"extract_field","source":"input.ini","key":"CLIENT_CODE","path":"result.txt","suffix":"\n"}`。源字段必须唯一；按原始值精确匹配。required_command 由 Agent 正常调用 run_command 才能满足，契约不替代审批。Windows 可根据安装情况把 python3 换为 python 或绝对路径。禁止用不可信命令或不可信任务作为契约；契约不是安全沙箱。

## 补充测试
`task_contract127_test.go`：不同字段、中文、CRLF、大小写、前导零、嵌套路径、保护文件被改动、禁止文件出现、目录变化、非法路径、未知字段、重复字段、符号链接、嵌入文本不激活契约；真实 Runtime 七个结构化任务（正确命令、正确产物却运行无关命令、验证后改动、改动后重新验证、错误内容、失败资源未修复、相同资源修复）及独立失败作用域回归。新增测试在开发中设计，不是盲测。

## 复现
1. 解压源码，安装 Go 1.23+、Node.js、Python 3、Git（测试所需），执行 `go test -count=1 -json ./...`、`go test -race -count=1 ./...`、`go vet ./...`、`for f in tests/*.test.js; do node "$f"; done`。
2. 定向原审计：`go test -run '^TestHarnessAudit126$' -count=1 -json`；新契约测试：`go test -run '^Test127' -count=1 -v`。原始日志见 `docs/benchmark-0.12.7/`。
3. 比较 `results.json` 和 `replay_reports` 中的独立验收结果。真实模型速度、KV Cache、SWE-bench/Terminal-Bench 官方完整数据集以及 Windows GUI 实机未验证。0.12.6 的自动回查回归随全量测试通过；本次未重新测量真模型吞吐。

## 下一步
优先扩展独立任务契约（结构化表格、数据查询、受保护的测试脚本、命令证据与多个验收项绑定），并用未用于设计的任务集进行真实模型重复评测。不能将已知定向故障回归结果外推为任意任务完成可靠性；特别关注保守阻塞带来的推理开销。
