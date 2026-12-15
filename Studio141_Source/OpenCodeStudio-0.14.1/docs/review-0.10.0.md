# 0.10.0 审查记录

基线：用户提供的 OpenCodeStudio_099_Source.zip，以及 OpenCode v2.5.1 原始源码归档 `v2.5.1`。

实际阅读：
- `packages/core/src/session/compaction.ts`：overflow trigger、自动开关、根据实际被拒绝请求缩减预算、压缩请求再超限的缩减策略。
- `packages/ai/src/provider-error.ts`：上下文错误与 payload、限流等分类。
- `services/site/src/docs/content/zh/compaction.mdx`：自动压缩关闭时不恢复，服务端输入超限后压缩重试一次，保留原历史及近期原文。

原缺陷：0.9.9 仅在本地估算触发 `compactHistory`；provider 返回超限后，执行循环只会使用普通 HTTP retry 或终止。估算窗口与服务端真实容量不一致时无法续接。

修改：`overflow.go` 类型化上下文超限、恢复预算；`provider.go`、`agent.go`、`responses.go`、`anthropic.go` 捕获 HTTP/协议级错误；`runtime.go` 防止将超限当成普通 HTTP 重试；`compaction.go` 强制压缩、文本分段、摘要请求缩减重试；`context_budget.go` 统一输出预留；`core.go` 与 `web/app.js` 暴露重试计数和事件、丢弃失败的流式片段；`overflow_test.go` 端到端及负例。

设计取舍：使用原有 Go 检查点，未移植 TypeScript 运行时。恢复目标为被拒绝的估算输入 65%，仅当前任务暂时缩减窗口；最新用户轮次完整保留结构，长工具结果缩短。不对当前用户内容进行静默裁剪。若压缩结果仍过大或相同，明确失败。摘要使用同一模型，额外模型请求可能产生用量。关闭自动压缩时不会发摘要；最多重试一次被拒绝的主请求；摘要输入超限时使用更小的文本分段重试一次，最多32次摘要请求/过程。未实现后台、手动、原生 provider 压缩以及精确 tokenizer；当前单轮内部还不能生成语义检查点。最新附件保留，历史媒体不重发给摘要模型；旧媒体仍保存在本地历史。

测试是 Linux 上真实本地文件操作和受控 HTTP 响应，以及 Windows x64 交叉编译。未直接调用真实 Strata/云端 API，也未验证 Windows 原生 WebView2 GUI。取消测试夹具首次未读取请求体导致 httptest Close 阻塞，已修正为读完请求并给服务端退出等待设置上限，复测通过。测试日志见同目录。
