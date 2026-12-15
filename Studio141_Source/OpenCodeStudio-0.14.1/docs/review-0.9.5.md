# 0.9.5 审查：非阻塞附件、电子表格本地解析

参考：
- OpenCode v2.5.1 `packages/app/src/composer/prompt-parts.ts`：附件独立身份和文件引用；`packages/core/src/tool/plugin/read.ts`：有界读取、分页、偏移与截断提示。
- OpenAI 公开 Responses API 文件输入文档（https://developers.openai.com/api/docs/guides/file-inputs）：对表格采用结构化摘要与头部信息，而不是直接注入整个工作簿；完整聚合和复杂分析可使用计算工具。未获取 Codex 商业桌面端内部表格解析器，不能声称完全复刻。
- 自研 Go 实现不依赖 Excel、Python、Node、Bun、OpenCode 或第三方 Go 包。适配用户现有 OpenAI-compatible Chat Completions / Responses，不要求本地模型服务支持 input_file。

## 功能与使用
- 已移除发送附件时浏览器 confirm。点击发送本身即授权当前附件内容发送；底部非阻塞提示仍显示，切换模型、执行命令等其他安全确认保留。
- 点击 +、拖拽、项目文件树或 @ 引用 CSV/TSV、XLSX、XLS。表格上传仅本地解析，不请求模型。附件点击可浏览工作表、指定行列；表格引用是整份解析快照，预览范围不是发送范围。UI 使用文本节点渲染，不执行单元格 HTML 或宏。
- 模型首次得到文件名、格式、工作表、维度、少量样例和 table_id；通过 read_spreadsheet 读取真实单元格，可不传 ID 列出当前聊天已发送的工作簿；query_spreadsheet 支持全范围搜索、按单列精确筛选、count（非空）、sum、min、max。求和采用 math/big.Rat 精确十进制，返回非数值、公式等计数。没有跨表 JOIN、分组聚合或完整计算引擎。
- CSV 支持 UTF-8/BOM、带 BOM UTF-16、GBK 双字节回退，保留文本前导零、转义逗号和引号内换行；不支持完整 GB18030 四字节、无 BOM UTF-16 或任意编码。CSV 行号指逻辑记录，空行由标准 CSV reader 跳过。分隔符根据首条记录尝试逗号/分号/Tab。
- XLSX 支持共享字符串、inline 字符串、数值、布尔、错误、公式表达式和缓存值、常见日期/百分比及自定义数值格式信息、隐藏工作表和合并范围。日期、百分比、数值使用原始值与格式信息，未完整模拟 Excel 显示；共享公式未展开；公式不重算，缓存可能陈旧。图表/图片/外链不解析或执行。
- XLS：自主实现 CFB FAT/DIFAT/miniFAT、BIFF8 普通工作表、SST/CONTINUE、常见数值/RK/MULRK、布尔、字符串、公式缓存、合并范围。旧 BIFF5、加密工作簿、特殊图表/宏表、不常见 BIFF 扩展可能不支持；BIFF 公式 token 不解码，只读缓存值。测试为构造的 BIFF8 夹具，并非各版本 Excel 的实际文件全集。
- 边界：单文件16 MiB、最多128张工作表、50万个非空单元格、展开后文本32 MiB、XLSX XML总计64 MiB；单次范围读取最多200行×80列、24 KB 输出，有截断提示。附件仍受总数与上下文预算约束。原工作簿不会被修改；保存的是解析后的单元格快照，不是完整二进制文件。
- 数据与权限：表格快照保存在 `%APPDATA%\OpenCodeStudio\go-engine\tables`，未加密；工具只能读取本聊天已发送的表格，分支/队列持久化引用；发送才会把摘要及按需工具结果提供给当前模型。草稿快照在下一次正常启动时清理（同原版一样仅支持单实例使用）；已发送、归档、分支和队列引用保留。全表内容尚未加入历史全文搜索索引，搜索可通过 query_spreadsheet。模型可从摘要看到隐藏工作表信息，上传前应确保整份工作簿可由所选模型处理。

## 验证边界
Go 单元与端到端受控模型测试、双协议工具回传、真实文件与解析夹具、Windows x64 交叉编译。Windows GUI/DPAPI、真实 Strata 模型、各版本 Excel 文件兼容性没有实机验证。不能将受控模型服务测试当成真实模型具备表格推理能力的证明。
