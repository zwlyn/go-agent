# 0.9.9 Provider 复核与移植记录

基线：用户此前提供的 OpenCode v2.5.1 原始源码 ZIP、OpenCodeStudio 0.9.8 Go 项目；继续已开始的 0.9.9 工作树。保留 Go 标准库、WebView2 单 EXE 架构。

## 实际源码参考
- packages/ai/src/providers/{openai,deepseek,anthropic,alibaba,moonshot,minimax,zai,google,openrouter}.ts：提供商、协议、URL、认证分离。
- packages/ai/src/protocols/openai-chat.ts：兼容请求、工具 delta、Gemini tool extra_content、reasoning 历史字段；本版只完整实现 Gemini thought_signature 与 DeepSeek reasoning_content，尚未实现全部结构化 reasoning_details 合并。
- packages/ai/src/protocols/open-responses.ts 与 providers/openai-options.ts：stateless Responses、encrypted_content 与输出预算。
- packages/ai/src/protocols/anthropic-messages.ts：Messages 协议、工具及媒体块；provider/anthropic.ts：x-api-key。Go 独立实现基础消息、流式块、签名与 tool_result。
- packages/ai/src/providers/catalog/{openai,anthropic}.json：抽取能力及上下文元数据至 web/provider-catalog.json，仅对实际发现的模型 ID 提供提示，不表示账号可访问。不包含定价或其他目录字段。
- 官方 API 复核：https://api-docs.deepseek.com/guides/thinking_mode/ 、https://api-docs.deepseek.com/api/create-chat-completion/ 、https://developers.openai.com/cookbook/examples/responses_api/reasoning_items 、https://developers.openai.com/api/docs/guides/migrate-to-responses 、https://ai.google.dev/gemini-api/docs/openai 。

## 设计选择与限制
- 官方 URL 固定；自定义 API 用独立配置，禁止自动重定向。保留旧模型配置和 DPAPI 密钥作用域。不要将 API Key 贴到聊天中。
- DeepSeek 原生 Chat Completions；Responses 可手动使用自定义协议（未做 DeepSeek 专用 Responses 思考参数）。Claude Messages 默认 max_tokens=4096 或按小窗口缩减，未提供原生 adaptive thinking 设置。OpenAI/DeepSeek 推理强度需以所选模型真实支持为准。
- 其他提供商以兼容协议接入，并不宣称所有模型、功能、认证方式均已兼容。模型发现依赖服务的 /models；有分页或返回上限时提示。Gemini 使用兼容 API，而非 Google 原生协议。OpenRouter/Kimi reasoning_details、OAuth、动态云端模型定价未移植。未自动改动本地模型或切换云端。
- 原始历史保留，新的 provider/model/protocol 组合清除不兼容的推理项与工具签名；正常文本和工具记录仍在历史中。若更换模型需要重新发送历史，应检查数据隐私。
- 目录提供历史快照，实际连接、文本/工具/图片能力测试才可证明当前账号对应接口行为。真实模型测试必须用户授权且有可用密钥。
- 测试服务只接收假密钥、合成消息和合成附件。Windows 原生 GUI 和真实云端 API、DPAPI 未实机验证；不把源代码静态绑定检查当成 GUI 测试。Windows 仍需 WebView2 Runtime。
