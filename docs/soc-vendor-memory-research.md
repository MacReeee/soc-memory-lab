# SOC AI Agent / AI SOC 记忆层（Memory Layer）设计调研

> 调研日期：2026-12-28（index 检索 + 重点页面全文打开；未做登录后验证）。目的：为单租户自研 SOC 告警调查 Agent（HIDS/NIDS 日志→规则告警→Agent 调查；计划基于 PostgreSQL+pgvector 四层记忆：工作上下文 TTL、权威事实版本/冲突审批、文档层、情景记忆去重/离线合并）提供参考。
> **证据分级**：【官方技术文档】可验证细节 >【官方博客/产品页】官方宣称 >【第三方】评测/转述 >【营销】无方法论的数字。查不到明确写“未公开/未查到”，不推断为不存在。文中准确率/降噪率除注明外均为厂商宣称、未独立验证。

## Summary

1. **行业已从“RAG 知识库”转向显式记忆层，但公开深度两极分化。** 初创（Torq、Simbian、Prophet、Dropzone、Command Zero、Intezer Org Brain）把记忆当卖点、披露最细；大厂（Microsoft、Palo Alto、SentinelOne、IBM、Splunk）多披露插件/图谱/案件上下文，记忆写入、衰减、冲突机制基本未公开；国内厂商普遍披露“安全大模型+知识库/知识图谱+RAG+智能体”，除日志易、360、阿里云提及“记忆管理/记忆存储”模块名外，记忆分层与学习闭环细节未公开。
2. **共识架构（可直接映射到四层 PG）**：①当前环境图（资产/账号/IP/实体解析+业务重要性）②历史案件/先例记忆（相似案件召回）③组织知识/指导（SOP、例外、白名单模式）④分析师反馈闭环（确认/纠正→蒸馏为事实或训练信号）⑤调查工作记忆（问题、证据、假设、工具轨迹）。这正对应：权威事实层≈①③、情景记忆≈②④、工作上下文≈⑤、文档层≈③的原始材料。
3. **最值得借鉴的五个具体设计**：Torq 的“确定性 observable 匹配优先于纯语义相似 + 先例引用 + 冲突先例降置信”；Prophet/Simbian 的“记忆写入不静默、带来源、diff/审批、可回测”；Command Zero 的“同主体新告警重开已结案件并重跑问题”；Google ECG 的“timed/timeless 实体 + prevalence/first-seen/last-seen + 来源类型分层”；Elastic 的“private/global + required-knowledge（必注入）vs 按需检索”分级。
4. **最大分歧**：学习是“检索时注入先例”（Dropzone/Radiant/多数 RAG）还是“训练每租户模型”（Torq Reflex、CrowdStrike/SentinelOne 的专家反馈训练、Darktrace/UEBA 基线）；写入是自动沉淀（Dropzone，第三方批评无复核门）还是审批后生效（Prophet/Simbian）。对单租户自研，前者（检索+审批）成本/风险远低于后者（自训练模型）。
5. **安全共识薄弱、风险真实**：厂商普遍宣称租户隔离、RBAC 继承、审计、不用客户数据训练共享模型；但记忆投毒专项防护几乎无人公开。第三方研究显示日志字段本身可携带注入指令、污染记忆可跨任务持续——自研必须把“日志/告警文本→记忆写入”当不可信输入处理（见 §5）。

---

## Findings

### 1. 国际厂商记忆设计要点表

| 厂商/产品 | 分层 | 存储与检索/实体建模 | 学习闭环 | 召回方式 | 来源（类型/日期） |
|---|---|---|---|---|---|
| Microsoft Security Copilot | 会话历史（手动删、日志≤90天【官方培训文档】）；Promptbook=可复用调查流程（程序性记忆）；插件=工具；未见案件/实体长期记忆分层 | 插件实时查 Defender/Sentinel/Entra/Intune/第三方；上传文件作上下文（第三方称 3MB/文件）；向量/图存储未公开 | 数据共享可选开启供微软改进安全模型（第三方转述官方隐私页）；分析师反馈回写本租户记忆未公开 | 工具调用为主，promptbook 顺序注入前步响应 | [Learn](https://learn.microsoft.com/en-us/training/modules/security-copilot-describe-core-features/2-describe-standalone-experience)【官方】；[隐私转述](https://www.pryv.ai/ai-tools/microsoft-security-copilot)【第三方,2026-12-11核查】 |
| Google SecOps / Gemini | 实体上下文图 ECG + 案件（相关告警专利分组）+ UEBA 风险；Gemini 案件摘要/分诊 Agent | **ECG 三来源**：ENTITY_CONTEXT（IdP/CMDB 权威）、DERIVED_CONTEXT（prevalence、first/last-seen）、GLOBAL_CONTEXT（GTI/VirusTotal/WHOIS）；邻接表、实体合并/别名（aliasing）、timed vs timeless 实体、5天回望生成实体上下文、12个月热数据 | 分析师笔记/历史案件可按 artifact 回溯；反馈如何改记忆未公开 | 实体调查面板预加载 context/summary/IOC；3P Context Agent 富集；Gemini 多轮对话 | [ECG 文档](https://docs.cloud.google.com/chronicle/docs/event-processing/entity-graph)【官方技术文档】；[富集文档](https://cloud.google.com/chronicle/docs/event-processing/data-enrichment)【官方】；[产品页](https://cloud.google.com/security/products/security-operations/investigate)【官方】 |
| CrowdStrike Charlotte AI | Enterprise Graph（统一遥测）+ Shared Context Layer“跨 Agent/调查/租户的持久记忆”【官方宣称,2026-09-02发布】；AgentWorks 编码 SOP/机构知识 | 图谱细节（节点/边 schema、存储引擎）未公开；单传感器跨端点/身份/云/SaaS/网络 | Falcon Complete/OverWatch 专家标注推理回流训练语料（厂商级、非单租户记忆）；“每次调查让下一次更准”【营销】 | 多 Agent 并行共享同一环境记忆、收敛单一裁决；答案可溯源、RBAC | [Charlotte](https://www.crowdstrike.com/en-us/platform/charlotte-ai/)【官方】；[反馈环博客](https://www.crowdstrike.com/en-us/blog/inside-the-human-ai-feedback-loop-powering-crowdstrike-agentic-security/)【官方】；[2026-09-02发布](https://www.nasdaq.com/press-release/crowdstrike-unveils-next-evolution-agentic-soc-2026-09-02)【官方通稿】 |
| Palo Alto Cortex XSIAM / AgentiX | 统一规范化数据（XDM）+ SmartGrouping 案件 + SmartScore；AgentiX 案件调查 Agent；显式记忆层未公开 | 数据湖/拼接（stitching）；SmartScore 参考“其他组织如何处置相似案件”【官方】——跨租户先例的匿名化方式未公开；MCP 工具层 | 1.2B playbook 执行训练【营销】；本租户反馈回写未公开；零训练数据政策、RBAC 继承、人工审批、案件笔记审计【官方】 | Agent 生成 XQL 查 30+ 天日志；MCP 调 1000+ 集成 | [AgentiX 架构](https://live.paloaltonetworks.com/t5/community-blogs/architecting-autonomous-secops-cortex-agentix/ba-p/1255740)【官方社区】；[XSIAM 简介](https://www.prismacloud.io/apps/pan/public/downloadResource?pagePath=/content/pan/en_US/resources/techbriefs/cortex-xsiam)【官方】 |
| SentinelOne Purple AI | 未公开分层；2026-10-21 ASOC 宣称 Memory=“每次调查与分析师纠正喂给经测试的改进” | Singularity 数据层；存储/检索未公开 | 专家反馈环微调【官方宣称】；Athena：调查后提议自动化 workflow、相似告警自动触发（程序性记忆沉淀） | Auto-Triage/Investigation 工具调查；证据化裁决 | [Athena](https://www.sentinelone.com/blog/the-purple-ai-athena-release/)【官方】；[ASOC 2026-10-21](https://www.sentinelone.com/press/sentinelone-brings-security-superintelligence-to-the-soc-with-singularity-asoc/)【官方通稿】 |
| Splunk AI Assistant / AI SOC Analyst | 案件/finding 上下文保全；知识对象（dashboard/保存搜索/告警）语义检索；长期记忆未公开 | Splunk 索引 + Semantic Search 找已有知识对象；MCP 工具注册表 | AI 建议 disposition 不覆盖分析师 disposition【官方文档】；反馈学习未公开 | Agent 预调查 finding、侧栏呈现证据时间线；工具调用+人工审批 | [AI SOC 文档](https://help.splunk.com/en/splunk-enterprise-security-8/administer/8.7/ai-assistant-in-security-and-agentic-capabilities/setting-up-the-ai-soc-analyst-agentic-workflow-in-splunk-enterprise-security)【官方技术文档】；[Lantern 2026-12-14](https://lantern.splunk.com/@api/deki/pages/10435/pdf/Getting%2bmore%2bfrom%2bSplunk%2bAI%2bAssistant%2bv2%2bwith%2bAgent%2bMode%2band%2bSemantic%2bSearch.pdf?stylesheet=default&mt-language=JA)【官方】 |
| Elastic Security AI Assistant | **Knowledge Base 文档层**（private/global、required-knowledge）+ 近24h open/ack 告警上下文（按风险分→新近排序）+ 会话历史（99条） | ES 索引 + semantic_text 字段（ELSER 稀疏向量）RAG；索引可挂资产清单/值班表/情报/漏洞扫描，并声明 Data Description+Query Instruction+Output Fields | “Remember/Always remember”对话写入（private）；分析师裁决自动回写未公开；不存 prompt、不训练【官方】；字段级匿名化（Allowed/Anonymized） | required 条目每条消息必注入，其余 RAG 按需；告警 KB 全量注入有 token 上限警告 | [KB 文档](https://www.elastic.co/guide/en/serverless/main/ai-assistant-knowledge-base.html)【官方技术文档,全文】；[AI Assistant 文档](https://www.elastic.co/guide/en/serverless/main/security-ai-assistant.html)【官方】 |
| IBM QRadar / watsonx | 案件（offense）摘要上下文；长期记忆未公开 | QRadar 数据 + watsonx.ai（SaaS，本地 watsonx 不支持【第三方转述 FAQ】）；SOAR Response Assistant 以 incident/artifact 为上下文 | 数据不用于训练【官方 App 说明】；反馈闭环未公开 | 一键摘要（IP/日志源/规则）+ 自然语言追问 | [Investigation Assistant](https://www.ibm.com/products/qradar-siem/investigation-assistant)【官方】；[SOAR App](https://apps.xforce.ibmcloud.com/extension/7c746a2de27f697024748ab36876d537)【官方】 |
| Exabeam Nova | 实体画像 + 案件时间线 + context tables（客户维护）；第三方评测明确“Memory & State Persistence: Not documented”、不缓存调查细节 | New-Scale Fusion 规范化（CIM）数据；Gemini on GCP；不存/不缓存/不训练【官方】 | Threat Scoring 自适应学习【官方宣称】；偏好/裁决记忆未公开 | 调查 Agent 预拉实体历史、背景上下文、二次搜索 | [Nova](https://www.exabeam.com/ar/platform/exabeam-nova/)【官方】；[Agentic Index 评测](https://agenticindex.io/vendors/exabeam)【第三方,2026-11-20读】 |
| Securonix (Sam/Agentic Mesh) | UEBA/AEBA 行为基线（用户/实体/AI Agent）+ 威胁链 + 案件；Agentic Mesh“管理 context 与 memory”【第三方转述】 | 统一 SIEM；基线/同伴组偏离/行为漂移；存储未公开 | 基线持续学习；分析师反馈回写未公开 | 风险叙事预加载：身份/权限/资产敏感度/情报/业务上下文动态评分 | [UEBA](https://www.securonix.com/products/ueba/)【官方】；[2026-10-08 ABA 发布](https://www.securonix.com/press_release/advanced-behavioral-analytics/)【官方通稿】 |
| Darktrace Cyber AI Analyst | 实体“pattern of life”行为画像（用户/设备/子网持续更新）——本质是基线记忆，非案件记忆 | 无监督自学习模型；图/向量存储未公开 | 基线自适应（慢速投毒/漂移防护未公开）；分析师反馈机制未公开 | 告警触发自动调查、拼接相关告警成 incident 报告 | [IDC 2024 转载](https://www.darktrace.com/blog/darktrace-positioned-leader-in-idc-network-detection-and-response-2024)【官方】；[客户案例](https://www.darktrace.com/customers/chuo-springs-co)【官方】 |
| Vectra AI Pro | 实体归因（IP/MAC/UPN/云角色→单一实体）+ 行为基线 + 攻击图/叙事 | 跨网络/身份/云/SaaS/EDR 关联；存储未公开；API/MCP 对外供自建 Agent | 环境学习【营销】；反馈回写未公开 | 实体级优先级（非单告警）、Agent 组装证据叙事 | [2026-08-05 发布](https://www.vectra.ai/about/news/vectra-ai-launches-vectra-ai-pro-to-accelerate-the-agentic-soc)【官方通稿】；[Agentic SOC](https://www.vectra.ai/agentic-ai-security-and-resilience)【官方】 |
| Abnormal | 身份行为基线（Attune 模型）+ Identity Trust Graph（人/非人/云身份） | 邮件/身份行为信号；记忆层未公开（非通用 SOC 调查 Agent） | 基线学习；反馈未公开 | AI Data Analyst 问答、Workbench 调查 | [第三方档案](https://www.vensearch.com/vendors/abnormal-ai-abnormal-security)【第三方,2026-10-14】——官方记忆细节未查到 |
| Material Security | 组织上下文 + 相似邮件聚类成案（campaign 记忆的弱形式） | Google Workspace/M365 API；存储未公开 | 策略配置的自动处置；反馈学习未公开 | 渐进式多步调查、首报触发全组织相似匹配处置 | [用户举报自动化](https://material.security/use-cases/automate-user-report-response)【官方】 |
| Prophet Security | **Guidance 记忆**：组织级/整调查/单步三级粒度、自然语言编写；close-out 反馈可自动成 guidance | 存储引擎未公开；单租户+BYOK【第三方】 | **不静默学习**：每条带来源、可审/改/删；新 guidance 预览+**用本租户历史告警回测**后生效；ISO 2859-1 抽样审计裁决【官方宣称】 | guidance 注入调查各步；每问/查询/推理全记录 | [SOC Managers](https://www.prophetsecurity.ai/solutions/soc-managers)【官方】；[Agentic Index](https://agenticindex.io/vendors/prophet-security)【第三方,2026-10-22读】 |
| Dropzone AI | **Context Memory 四类**：环境/行为/历史（先例、误报史、处置效果）/组织（流程、风险容忍） | **向量库 RAG**【官方】；实体关系/时序模式/基线/例外跟踪（实现细节未公开） | 调查结论自动存、用户改结论时追问理由并适应、扫工单系统补上下文【SANS 2025 简报】；**第三方批评：自动建 CME 无复核门、结论变更摘要不自动更新** | 调查时动态检索历史先例/政策/相似调查 | [Context Memory](https://www.dropzone.ai/glossary/context-memory-in-ai-security-how-ai-soc-analysts-learn-your-environment)【官方,全文】；[SANS 简报 2025-09](https://content.dropzone.ai/hubfs/SANS-AI-Product-Briefing_Dropzone.pdf)【第三方 SANS】；[Intezer 对比批评](https://intezer.com/guides/soc-as-a-service/dropzone-ai)【竞对第三方】 |
| 7AI | Enterprise Insights“机构知识” + Skills 编码调查方法【竞对第三方转述】；官方记忆细节未查到 | Federated SIEM 跨源查询；存储未公开 | 确认事件+分析师反馈学习【第三方】；检测优化/狩猎反馈环 | Agent 群按域分工、组织上下文注入 | [Intezer 指南](https://intezer.com/guides/soc-as-a-service/7ai)【竞对第三方】；[PAN Technoscope 2026](https://www.paloaltonetworks.sg/apps/pan/public/downloadResource?pagePath=/content/pan/en_US/resources/research/the-ai-soc-technoscope-series-the-ai-soc-market)【竞对第三方报告】 |
| Radiant Security（2026-08 技术资产被 Cribl 收购【第三方】） | Context memory + triage tuning + verdict feedback 三机制【奖项页转述】 | 自带日志管理（无限摄入/保留宣称）；存储未公开 | 裁决反馈保留上下文、按组织风险容忍对齐 | 五步：分类（已知→复用计划/新→生成计划）→富集→计划（专家知识+环境+context memory）→执行→结论 | [奖项页](https://awards.thehackernews.com/winners/2026/radiant-secutiy-ai-soc-platform/)【第三方】；[产品单页 PDF](https://pub-mediabox-storage.rxweb-prd.com/exhibitor/document/exh-1f44c647-6163-4b3d-8dca-97157b0bc6ee/53d05d40-6e9f-47ea-9eb4-9c10e2348811.pdf)【官方材料】 |
| Torq SOC Brain | **Context Graph**（当前真相：身份/资产/网络/政策/裁决为一等对象，事实带时间/来源/权限/决策理由）+ **Memory Layer 三件套** | 实体解析（一用户节点汇 Okta/Entra/Slack/Workday/HR）；Recall 索引化案件历史；存储引擎未公开 | **Recall** 先例推理、**Reflex** 每租户模型持续训练于确认裁决/纠正（校准置信、高置信直通/低置信升级）、**Retrospect** 导入部署前历史案件冷启动；租户隔离、不训共享模型、裁决可溯源到图事实/先例/Reflex 信号 | Recall：**确定性 observable 精确重叠（IP/hash/URL/host/email）检索→按重叠+新近排序→语义 LLM 判断先例适用性、识别冲突先例、调置信、引用先例**；Recall 与 Reflex 不一致本身作升级信号 | [Context Graph & Memory](https://torq.io/context-graph-and-memory/)【官方,全文】；[2026-07-28 SOC Brain 发布](https://torq.io/news/soc-brain/)【官方通稿】；[白皮书 PDF 2026-08](https://torq.io/wp-content/uploads/2026/08/TorqContextMemoryLearningSheet_AUG2026.pdf)【官方】 |
| Simbian Context Lake | **四层**：Assets（价值）/Identities（归属）/Processes（SOP→调查步）/Decisions（历史裁决纠正）；Skills（结构化 playbook/查询表）vs Memories（小事实） | 租户域存储；引擎未公开；一条模式级条目覆盖整类（非逐 IP 例外） | Agent/分析师/工单/渗透报告多写入者→**统一审批队列**：tracked request、before/after diff、冲突永不自动应用、Agent 自提议必审批、未批准不进调查；**time-scoped 事实自动过期** | **调查中途咨询**（steer 下一步查什么），非事前固定包/事后过滤 | [Context Lake](https://simbian.ai/self-improving-defense/context-lake)【官方,全文】 |
| Command Zero | 问题库（程序性记忆，数千预置问题）+ 业务上下文上传 + **Throughline 活案件记忆** | 联邦只读 API 查询、不摄入数据；知识库随调查增长（富集/标注/历史案件）【第三方】 | **新告警按主体（用户/机/IP/域）匹配近期调查：重复→抑制、相关→并入已结案件并扩窗重跑全部问题重定裁决、新颖→新案**（默认 30 天窗可配）【官方】 | 问题驱动调查、每步可回放审计 | [Throughline](https://www.commandzero.ai/throughline)【官方】；[Platform](https://www.commandzero.ai/platform)【官方】；[Agentic Index](https://agenticindex.io/vendors/command-zero)【第三方】 |
| Intezer | **Org Brain context memory**：多年历史案件/工单、用户角色、设备、流程、例外【官方指南页】+ 组织 artifact 库 vs 全球恶意/可信库 | 代码基因相似度库（取证记忆）；Org Brain 存储未公开 | 每裁决记录、分析师挑战裁决调优 triage 逻辑、调查回写检测工程 | 调查中途实时取上下文 | [Agentic 工具指南](https://intezer.com/guides/ai-soc/agentic-ai-reducing-soc-analyst-workload)【官方】；[调查流程博客](https://intezer.com/blog/how-does-intezer-investigate-alerts)【官方】 |

### 2. 国内厂商记忆设计要点表

> 总体判断：国内公开材料以产品发布/案例为主，**记忆分层、存储引擎、衰减/冲突、投毒防护几乎全部未公开**；下表只记可查证的架构信号，数字均为厂商宣称。

| 厂商/产品 | 公开的记忆/上下文设计 | 学习闭环 | 来源 |
|---|---|---|---|
| 奇安信 安全运营数字员工（2026-06-23 发布） | 四大研判：规则/剧本（拉上下文）/**知识研判（检索知识库动态注入）**/Skills（调工具）；专家特征引擎并行提取攻击者画像、行为基线、Payload 特征→主分类器；运营助手“多轮记忆确认、长上下文记忆”；QAX-GPT 30B+、百 PB 知识库训练【营销】 | 未公开（反馈回写/误报学习细节无） | [产品页](https://www.qianxin.com/product/detail/pid/527)【官方】；[发布新闻 2026-06-23](https://www.qianxin.com/news/detail?news_id=15015)【官方】 |
| 深信服 安全 GPT / XDR | 思维链研判、网端数据聚合、情报查询；记忆/知识库架构未公开 | 未公开；宣称 30 秒闭环、闭环时间降 96.6%【营销,2023-09-22】 | [官方 2.0](https://www.sangfor.com.cn/news/be60cb496aac47e99666017ab2772802)【官方】 |
| 绿盟 风云卫 / AISOC | **SecKG 安全知识图谱 + SecLLM 图模融合**：动态知识融合、图检索增强生成、图嵌入；训练注入千亿级知识图谱【官方宣称】；并案分析、攻击图谱、SOAR 剧本沉淀为同类事件范式 | 交互式偏好学习（大模型职责之一）；细节未公开；宣称降噪>95%、研判准确率>90%【营销】 | [2025-08-29 发布转述](https://finance.sina.com.cn/stock/relnews/cn/2025-08-29/doc-infnrwzc7267584.shtml)【第三方转官方】；[金帽子材料](https://www.4hou.com/golden-hat-2024-info/aKjn)【官方申报】 |
| 安恒信息 恒脑 3.0 / AiLPHA XSIAM | 知识强化、工具拓展、模型适配；AiLPHA 资产融合/攻击链还原；记忆分层未公开 | 未公开；宣称日均百万告警、准确率>95%【营销,2025-05-09】 | [恒脑 3.0 发布](https://www.dbappsecurity.com.cn/content/details4756_33341.html)【官方】 |
| 360 安全大模型/智能体 | **智能体七模块含“记忆存储”**、大模型“记忆中枢”类脑框架；RAG+TAG（工具增强）；企业私域知识训练成专属知识库、规章/流程/处置经验融合建智能化知识库【第三方报告转述】 | 执行反馈模块；监督评测引擎；细节未公开。IDC 2024 安全运营实测七维度（第三方测评，含引导式调查与修正） | [数世咨询 2024 报告](https://www.dwcon.cn/post/3566)【第三方,数据截至2024-04-07】；[360 新闻](https://360.net/about/news/article67510bd16ddf08001f91a733)【官方】 |
| 微步在线 Flocks | 多维聚合→分级研判（关联情报+企业知识库）→批量处置→**复盘优化把处置经验沉淀为 Agent 记忆**；情报 API/MCP/本地 NGTIP | 反馈闭环“越运营越准”【第三方榜单文，疑似厂商供稿，证据弱】；记忆结构未公开 | [华为云社区选型文](https://bbs.huaweicloud.com/blogs/511292)【第三方/营销性】 |
| 天融信 天问智能体 | 日志标准化补资产/业务/人员上下文；黑白名单+同源聚合+战术打标+情报/漏洞/时空特征治理；研判输出失陷置信度+误报概率 | **人工确认结论自动沉淀为标注样本、反哺模型微调**【官方案例转述】——国内少见的明确反馈路径，但微调细节/防污染未公开 | [2026-11-10 案例](https://finance.sina.com.cn/roll/2026-11-10/doc-iniyfqta2697392.shtml)【第三方转官方】 |
| 启明星辰 盘小古 | 溯源图（语义/因果/时空推断）降噪溯源；情报+知识赋能；大小模型协同 | 运营反馈持续优化大模型【官方,2023-09-13】；机制未公开 | [2024-05-09](https://www.venustech.com.cn/new_type/sdjd/20240509/27416.html)【官方】；[2023-09-13](https://www.venustech.com.cn/new_type/sdjd/20230913/26242.html)【官方】 |
| 日志易 AI SOC | **平台含“记忆管理、RAG 知识库管理”**；自定义 Agent 可挂载 Skill/Tool-MCP/RAG/记忆并配审批策略；图计算+LLM 攻击链子图逐段解读；结论回写告警字段 | **误报自动回流持续调优规则**【官方宣称】；记忆结构/衰减未公开 | [AI SOC 产品页](https://www.rizhiyi.com/ai-soc/)【官方】 |
| 山石网科 Agentic SOC | Open XDR 底座供上下文、AI 工作台调度技能；业务语义层（WOI）锚定企业事实；沙箱隔离、节点校验、高危双人确认 | 专家经验沉淀为可复用资产【宣称】；记忆细节未公开 | [演讲转述 2026-11-06](https://weibo.com/ttarticle/p/show?id=2309405362282950688827)【第三方】 |
| 亚信安全 AI XDR / 信立方 | 归并/语义降噪/关联资产降噪/端网融合四层降噪；全生命周期资产管理；授权后威胁上云进情报、全网联动 | 持续学习宣称；本租户记忆未公开 | [产品页](https://www.asiainfogroup.com/product/436/)【官方】 |
| 腾讯安全 AI 安全助手 | 安全知识语料二次训练（3B 知识库→7B/13B 模型【第三方转述】）；对话安全知识库+情报威胁库 | 未公开 | [发布转述](https://ex.chinadaily.com.cn/exchange/partners/82/rss/channel/cn/columns/sz8srm/stories/WS658bca21a310c2083e414c80.html)【第三方】 |
| 阿里云 Agentic SOC | 三层：SLS+Flink+**Igraph 图计算**+Qwen+SOAR / **AgentRun 平台（生命周期、调度、记忆管理、工具编排）** / Team Leader+专业 Agent；事件调查 Agent 思维链展示背景上下文；误报加白建议 | 记忆管理仅模块名，结构/写入/衰减未公开；宣称自主研判率 81%、收敛率 99.94%【官方指标，无方法论】 | [架构文档](https://www.alibabacloud.com/help/zh/security-center/user-guide/agentic-soc-agent-architecture)【官方技术文档,全文】 |
| 华为 HiSec / 星河 Agentic SOC（2026-04-28） | PB 级数据库构建**统一知识图谱**、10 亿日志秒级检索【营销】；UEBA 动态基线；多租户分级隔离 | 未公开 | [发布](https://e.huawei.com/cn/news/2026/solutions/enterprise-network/launches-network-security-agentic-soc)【官方】；[HiSec NG-SIEM](https://e.huawei.com/cn/products/security/hisec-ng-siem)【官方】 |

### 3. 七个维度横向归纳

**3.1 分层**：成熟披露呈四分法——(a) 环境/实体层（Torq Context Graph、Google ECG、Simbian Assets/Identities、Vectra 实体归因）；(b) 先例/决策层（Torq Recall、Simbian Decisions、Dropzone 历史、Intezer Org Brain）；(c) 指导/程序层（Prophet guidance、Simbian Skills、Microsoft Promptbook、Command Zero 问题库、7AI Skills）；(d) 工作记忆（调查问题/证据/假设轨迹，Command Zero/Prophet 全记录）。行为基线（Darktrace/UEBA/Abnormal）是第五种“统计记忆”，与文本记忆性质不同。

**3.2 存储与检索**：明确披露引擎的极少：Dropzone=向量库 RAG；Elastic=ES semantic_text/ELSER；Google=图邻接表+别名合并；阿里=Igraph+SLS；绿盟=SecKG 图检索增强。多数只说“知识图谱/Context Graph”不给 schema。实体建模共识是**先做实体解析再谈记忆**（同一人/机多标识合并、资产价值/归属/权限附着），否则先例召回必脏。

**3.3 写入与学习闭环**：三条路线——①检索式（先例/guidance 注入，不改模型：Dropzone/Prophet/Simbian/Radiant）；②模型式（每租户分类器/微调：Torq Reflex、天融信标注微调、CrowdStrike/SentinelOne 专家语料）；③基线式（UEBA/Darktrace 自适应）。误报抑制学习普遍以“例外/模式条目”实现（Simbian 一条覆盖整模式、阿里误报加白建议、日志易误报回流调规则），而非逐条白名单。

**3.4 召回**：三种注入时机——事前预加载画像（Google/Exabeam/Vectra 实体面板）、调查中途按需咨询（Simbian 强调、Intezer、Torq Recall 在分诊时）、必注入（Elastic required-knowledge）。排序信号公开的仅 Torq（observable 重叠+新近+冲突降置信）与 Elastic（风险分+新近）；其余未公开。

**3.5 时效与遗忘**：公开最少。仅 Simbian time-scoped 过期、Torq 新近加权+事实时间戳、Google timed 实体+5天回望、Command Zero 30天活案件窗、Elastic 24h 告警窗、Microsoft 会话保留期。**衰减函数、版本冲突裁决、记忆删除传播基本无人公开**——自研的版本/冲突审批在此反而领先于公开实践。

**3.6 安全与隔离**：共识宣称=租户隔离、不训共享模型、RBAC 继承（Palo Alto/Splunk/CrowdStrike）、审计溯源、人工审批高危动作。差异在写入门：Prophet/Simbian 审批后生效 vs Dropzone 自动写入（被竞对批评）。记忆投毒专项（来源可信度、日志文本隔离、异常写入检测）**未见厂商公开**。

**3.7 评估**：无统一记忆效果指标。厂商报的是端到端数字（triage 准确率 98% 类、降噪率、MTTR、省时）且多无数据集/方法；相对可信的第三方有 SANS 2025 简报（Dropzone）、IDC 2024 中国安全大模型实测（360）、Prophet 宣称 ISO 2859-1 抽样审计+历史回测。**“记忆本身贡献多少”无人做消融公开**。

### 4. 共性模式与分歧

**共识**：①案件（而非单告警）为记忆单位、相关告警先聚合；②实体画像预加载是标配；③分析师反馈必须回流（形式不一）；④组织知识（SOP/例外/资产价值）与遥测分开存；⑤裁决带证据链/可审计；⑥客户数据不训共享模型。
**分歧**：①检索注入 vs 训练模型（成本/可解释/更新速度权衡）；②自动沉淀 vs 审批生效（速度 vs 投毒/错误固化）；③图谱优先（Google/Torq/绿盟/华为）vs 向量 RAG 优先（Dropzone/Elastic）vs 联邦查询不落库（Command Zero/7AI）；④跨租户先例（Palo Alto SmartScore、CrowdStrike 专家语料）vs 严格单租户（Torq/Simbian/Prophet）——单租户自研天然选后者。

### 5. 安全：记忆投毒（第三方研究，非厂商宣称）

- 日志字段（UA/URL/DNS/用户名）可携带间接注入，伪造“分析师笔记/先前结论”类上下文操纵对摘要任务注入成功率最高；结构化标记+约束输出只能降不能除（arXiv 预印本转述，2026-05-23）。[转述](https://www.llm-hacking.com/hacks/poisoning-watchtower-soc-log-injection.md/)【第三方】
- 毒化遥测/工单/检索/记忆可跨 SOC 任务传播，任务感知防御优于通用过滤（通用过滤会误删真 IOC）；预印本、未同行评审、无厂商产品实测（2026-11-02）。[转述](https://sled.lighthouseadvisory.consulting/resources/arxiv-statefence-evidence-chain-contamination-blue-team-llm-agents-20261102?edition=palo-alto-networks%2F2026-11-04)【第三方】
- 含义：HIDS/NIDS 日志与告警文本是攻击者可控输入，**绝不能未经清洗/审批直接蒸馏进权威事实层**；情景记忆引用时须标注来源可信度并与权威事实隔离呈现。

---

## 对自研四层 PG 记忆系统的建议清单（按优先级）

### P0 先补（直接决定误报抑制与可信度）
1. **先例召回双通道**（Torq）：情景记忆检索先做确定性 observable 精确匹配（IP/hash/域名/主机/账号/规则ID，PG 索引即可），再做 pgvector 语义召回；合并排序=重叠数×新近衰减×裁决权重（人工确认>Agent 自判）；**冲突先例（同 observable 一真一假）显式呈现并降置信、触发升级**，裁决引用先例 ID。
2. **写入审批与来源分级**（Prophet/Simbian）：Agent 提议的事实/guidance 进待审队列（diff、来源案件、证据链接），批准后才进权威层；分析师纠正时强制填理由并蒸馏为模式条目。保留现有冲突审批，再加“回测”：新 guidance/例外生效前在历史告警集上试运行，报告会翻转的裁决数。
3. **实体解析与画像表**（Google ECG/Vectra）：资产/账号/IP 规范实体 + 别名合并（IP↔主机随时间、账号多标识）、timed 属性（valid_from/to）、prevalence（该实体在环境出现频次）、first/last-seen、资产价值/归属/责任人；来源分 ENTITY（CMDB/人工权威）/DERIVED（统计）/GLOBAL（情报），召回时分开标注。PG 关系表+邻接表足够，不必上图数据库。
4. **活案件重开**（Command Zero）：新告警按主体匹配近 N 天（建议 30 天）已结案件，重复→抑制并计数，相关→重开、扩窗、增量重跑调查问题、裁决变更留痕。这是情景记忆去重之外的“纵向合并”，对低慢攻击尤其关键。
5. **记忆投毒防线**：日志原文只进工作上下文/证据引用，不直接写权威层；蒸馏时剥离指令性文本、保留结构化字段；记忆条目带 source_trust 与 provenance 链；异常批量写入/单源高频例外告警。

### P1 应补（提升召回质量）
6. **指导层三级粒度**（Prophet）：组织级/规则级/调查步级 guidance，区别于文档层原文；文档层条目加 Elastic 式元数据：required（必注入，如处置红线）vs 按需检索、适用场景描述、查询指令、输出字段白名单。
7. **调查中途召回**（Simbian）：把记忆查询做成 Agent 工具（查实体画像/查先例/查例外），而非仅开局塞满上下文；工作上下文记录每次召回命中与是否被采纳，供离线评估。
8. **模式级例外而非逐条白名单**（Simbian/阿里加白）：例外条目=模式（账号模式+主机模式+行为+时间窗）+到期时间+批准人；到期自动失效并提醒复审（time-scoped）。
9. **冷启动导入**（Torq Retrospect）：上线前导入历史工单/告警处置记录规范化为情景记忆种子；无历史则先以规则误报史种子。
10. **反馈结构化分类**：处置结果用固定分类（真阳/误报-业务正常/误报-规则缺陷/信息不足/已处置）而非自由文本，否则学习信号不可用；误报-规则缺陷自动生成规则调优建议队列（日志易/Prophet Detection Engineer 模式）。

### P2 可选
11. 轻量每环境分类器（Torq Reflex 的廉价版）：样本量足够（数千确认裁决）后，用结构化特征（规则、实体 prevalence、时段、先例一致率）训逻辑回归/GBM 给先验分，与 LLM 裁决不一致时升级人工；样本不足时不要做。
12. 记忆效果评估：固定历史回放集，测有/无记忆消融的裁决一致率、误报抑制率、真阳漏报率、召回命中率/采纳率、过期条目占比；新 guidance 上线走回测门（见 P0-2）。厂商均未公开此法，自研做出来即是优势。
13. 字段级脱敏（Elastic 匿名化）：若调用外部 LLM，记忆/证据注入前按字段白名单+标识符假名化，映射表只留本地。

### 不适合单租户自研的做法
- **跨租户/厂商专家语料训练**（CrowdStrike/SentinelOne/Palo Alto SmartScore）：无数据规模与标注团队，照搬只会引入不可控先验；单租户价值在本地先例而非全球模型。
- **自研安全大模型/微调基座**（国内厂商路线、腾讯 3B 知识库训练、天融信标注微调）：成本高、更新慢、防污染难；检索注入+guidance 可达大部分效果且可审计。微调只考虑 P2-11 的小分类器。
- **全量日志无限保留+PB 级图谱**（Radiant/Google/华为）：自用场景用分层保留（原始日志短期、案件/实体/先例长期）替代。
- **自动写入无复核**（Dropzone 被批评点）：单人/小团队更经不起错误记忆固化与投毒，审批队列成本可控（只审蒸馏条目，不审每案）。
- **多 Agent 群+共享黑板**（CrowdStrike/7AI/微步 19 Agent）：无并行域数据时徒增协调与记忆一致性成本；单 Agent+工具化记忆查询足够，共享记忆层设计保留即可。
- **行为基线自学习替代规则**（Darktrace 路线）：与现有规则告警体系冲突且漂移不可控；基线只作 DERIVED 特征（prevalence/偏离分）注入，不作裁决者。

## Could not verify / 未公开清单
- 绝大多数厂商的存储引擎、向量/图 schema、召回排序公式、衰减函数、冲突裁决、记忆删除与版本管理：未公开（Torq/Simbian/Prophet/Elastic/Google 为相对最细者）。
- 所有准确率/降噪/MTTR 数字：厂商宣称，无公开数据集与方法，未独立验证；国内第三方榜单文（微步等）疑似营销供稿，证据等级低。
- 7AI、Abnormal、Material 的官方记忆设计：未查到官方细节，仅第三方/竞对转述。
- 国内厂商分析师反馈回写、相似案件召回、误报抑制学习的具体机制：除天融信（标注微调）、日志易（误报回流调规则）有明确宣称外，其余未公开。
- 专利层面未做系统检索（Google 告警分组仅见产品页“专利技术”宣称）。

## Sources
见正文各表内链接（均为检索时返回的 verbatim URL，2026-12-28 读取；官方/第三方/营销已逐条标注）。重点全文页：Torq Context Graph & Memory、Simbian Context Lake、Dropzone Context Memory、Elastic AI Assistant Knowledge Base、阿里云 Agentic SOC 架构。
