# 0.9.7 原生 PDF 接入与回归审查

依据用户提供的 OpenCode v2.5.1 源码，而非另行设计文档提取器：

- `services/site/src/docs/content/zh/attachments.mdx`：原生 PDF 媒体及模型能力限制；不支持格式给出说明。
- `packages/app/src/composer/attachments/attachments.ts`：PDF 能力与图片能力分别检查。
- `packages/core/src/session/runner/to-llm-message.ts`：附件原始媒体转换为模型消息。
- `packages/ai/src/protocols/openai-chat.ts`：PDF 的 `file` 类型和 data URL。
- `packages/ai/src/protocols/open-responses.ts`：PDF 的 `input_file` 类型和 data URL。

本版 Go 对应实现：native_pdf.go、images.go、responses.go、workspace_files.go、workflow.go、compaction.go。保留以前的表格计算能力，不新增任何 PDF/Word 文本提取、OCR、自动转换。Word 原生输入未支持。PDF 原始快照保留在本地未加密的历史和队列中，压缩只处理文本，不把 base64 当普通文本计算。旧文件被移出模型上下文后需要重新附加才能重新读取。单项最大20 MiB，PDF 与图片合计20 MiB；原生协议仍取决于实际模型服务。统一现有文件工具/界面的路径校验。

测试：native_pdf_test.go 用受控 HTTP 服务验证两协议的请求格式、原始数据保留和能力过滤，验证项目文件变更、非法格式与路径拒绝、队列和历史重启恢复及重试边界；执行完整 Go 回归、race、vet、JS 语法和 Markdown 单测。Windows x64 交叉编译。结果见 test-0.9.7.log。未实机验证 Windows WebView2、真实 Strata 或 PDF 服务端解析能力；不声称全部功能已通过实机验收。
