# docs：调研报告与设计记录

这个仓库同时是设计沟通的同步渠道：Cc 本地另有一个 agent 一起设计，双方通过仓库同步。约定：

- 设计讨论沉淀为 `docs/` 下的 Markdown，结论更新时改原文并在 commit message 说明。
- HTML 是报告的阅读版快照，内容以同名 Markdown 或仓库 README 为准；HTML 与 Markdown 不一致时以 Markdown 为准。
- 新的对比/推演（如 Hindsight 拆解、改造链推演）单独成文放这里，不要只留在聊天里。

## 现有文档

| 文件 | 内容 |
|---|---|
| `minimal-architecture.html` | 记忆服务最小可用架构图：本质（索引而非存储、多亲性）、拍脑袋原型与弱点、v0 极简版、补强路线 |
| `soc-vendor-memory-research.html` / `.md` | SOC 厂商 AI Agent 记忆层调研：Torq/Simbian/Prophet/Command Zero 等，P0 清单 |
| `memory-library-selection.html` / `.md` | 记忆库选型调研：Cognee/OpenViking/Mem0/Graphiti/Hindsight 对比，存储架构与云环境适配 |
