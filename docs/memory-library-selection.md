# AI Agent 记忆库选型报告：云环境 + JuiceFS 约束下替换 Cognee

> 调研日期：2026-12-28（Asia/Shanghai）。方法：优先官方文档/GitHub，星数与活跃度为 2026 年 12 月下旬索引快照，可能已变化。下文【事实】为来源直接支持，【推断】为基于架构的工程判断。未在用户环境实测，部署前须做 POC 压测。

## Summary（结论先行）

**一句话：你们的问题大概率不是“JuiceFS 不支持 POSIX”，而是“把多个嵌入式数据库（SQLite + LanceDB + Kuzu/Ladybug）放在高延迟、元数据走网络的分布式文件系统上，且可能多进程/多副本共享”。换任何默认本地文件型的记忆库（包括默认配置的 OpenViking）都会重演；选型的核心标准应是：状态能否全部外置到 Postgres / 向量库 / 图库 / 对象存储的服务端进程里，应用容器本身无状态。**

明确推荐排序（假设需求是通用 Agent 长期记忆 + 知识图谱/语义检索、云上多副本、团队可运维 Postgres）：

| 排名 | 方案 | 理由 | 前提/代价 |
|---|---|---|---|
| **1** | **Hindsight + 外置 Postgres(pgvector)** | 向量+BM25+图遍历+时间过滤全在一个 Postgres 里【事实】，天然避开文件系统坑，运维面最小，MIT | 2026 年新项目、迭代快；禁用其内嵌 pg0 上 JuiceFS |
| **2** | **Graphiti + Neo4j（或 FalkorDB 服务端）** | 与 Cognee 的知识图谱模型最接近，双时态事实、混合检索成熟，Apache-2.0【事实】 | 需自运维图库；用户/会话层要自己补 |
| **3** | **Mem0 + pgvector/Qdrant 服务端** | 生态最大、上手最快，适合“用户事实/偏好”型记忆【事实】 | 开源版图记忆已移除【事实】；默认 SQLite history 必须改掉 |
| **4（有条件）** | **OpenViking，但必须非默认部署** | 文件系统范式（记忆/资源/技能统一 `viking://`、L0/L1/L2 分层）确实独特【事实】 | 默认 local+local 与 Cognee 同坑甚至更重；须 AGFS→S3、向量→pgvector/VikingDB；AGPL-3.0 法务评估 |
| **5** | Letta | 仅当愿意把 Agent 运行时一起换掉 | V1 server 已退役、重心转 Letta Code【事实】，不适合只换记忆层 |
| 不推荐 | LangMem（非 LangGraph 栈）、MemOS、MemU、A-MEM、Memobase、Supermemory 自托管 | 见 §3：或生态绑定、或过重、或停滞、或定位漂移、或自托管授权不清 | — |

**重要提醒【推断】**：如果团队对 Cognee 的功能本身满意，最便宜的修复其实不是换库，而是把 Cognee 三层全部外置（Postgres + pgvector + Neo4j，官方称之为 “usual production shape”【事实】），JuiceFS 只放原始文件（DATA_ROOT）。换库的迁移成本（§5）远高于改配置。决定替换前建议先确认：当初出问题时是否用的默认嵌入式栈、多副本是否共享同一 `SYSTEM_ROOT_DIRECTORY`。

---

## Findings

### 1. Cognee 架构与存储依赖，及在 JuiceFS 上为何容易出问题

#### 1.1 架构【事实】

Cognee 是图-向量混合引擎：`add/remember → cognify（LLM 抽取实体/关系）→ search/recall`，状态分三层独立存储，可任意组合：

| 层 | 默认（嵌入式文件） | 生产外置选项 |
|---|---|---|
| 关系（元数据/用户/数据集/权限） | SQLite，`<SYSTEM_ROOT_DIRECTORY>/databases/cognee_db` | Postgres、Turso（本地文件） |
| 向量（embedding） | LanceDB，`databases/` 下 | pgvector、Turso；社区适配 Qdrant/Pinecone/Weaviate/Milvus/Redis 等 |
| 图（实体/关系） | Ladybug（即改名的 Kuzu 嵌入式引擎，`kuzu` 仍为别名） | Neo4j、ladybug-remote；`postgres_demo` 官方明示“demo feature, not production-ready”，生产版 Postgres 图适配是授权产品 |

来源：Cognee 官方 Store Configurations，2026-12-28 读取 https://docs.cognee.ai/guides/store-configurations

另外还有第四类状态：原始文件与抽取文本在 `DATA_ROOT_DIRECTORY`，会话缓存默认 SQLite（可换 Redis/Postgres）。官方支持把 data root 放 S3；但把 system root 放 S3 时，**SQLite 和 Ladybug 会直接抛 `DatabaseOnObjectStoreError` 拒绝启动**，只有 LanceDB/Postgres/Neo4j 能跑——这本身就是官方对“嵌入式库不能放对象/网络存储”的表态。来源：https://docs.cognee.ai/guides/s3-storage （索引，2026-12-04 更新）

两个放大问题细节【事实，同上官方文档】：
- **per-dataset 隔离默认开启**：图和向量层每个数据集一个文件（`<user_id>/<dataset_id>.lbug`、`.lance.db`），数据集越多，小文件越多。
- **嵌入式图库用文件锁，不可多进程共享**：官方原文 “The embedded graph store uses file-based locking and is not meant to be shared between processes or agents running at once”，并发须用 Neo4j/Postgres 图。

#### 1.2 先纠正一个前提：JuiceFS 的 POSIX 并不“不完整”【事实】

JuiceFS 官方称通过 pjdfstest 全部 8,813 项测试，支持原子 rename、mmap（FSx 验证）、BSD flock、POSIX fcntl 记录锁、close-to-open 一致性；已知缺口是 OFD 锁（`F_OFD_SETLK`，受 Linux FUSE 限制，只支持传统进程关联锁）。来源：https://juicefs.com/docs/cloud/reference/posix_compatibility/ ；https://github.com/juicedata/juicefs

所以“莫名其妙的问题”更可能来自下面四类机制【推断，机制本身有据】：

1. **延迟与元数据放大**。JuiceFS 元数据走 Redis/MySQL/TiKV 等事务库、数据切块（默认 4MiB）存对象存储【事实：官方 cache 文档 https://juicefs.com/docs/community/guide/cache/ 】。本地盘上微秒级的 `open/stat/create/rename/fsync` 在 JuiceFS 上是毫秒级网络往返；Cognee 默认栈一次 cognify 会对 SQLite（随机页写+fsync）、LanceDB（多 fragment/manifest 小文件）、Ladybug（WAL/checkpoint）做大量小而随机的 I/O，再叠加 per-dataset 多文件，延迟被乘上文件数。公开实测（第三方，2026-06）显示 JuiceFS 上 create+rename 约 3–22ms（取决于元数据引擎），小文件负载每操作延迟为本地盘的 100–600 倍【索引：https://plori.ai/blog/juicefs-metadata-postgres-to-redis 】。表现：超时、偶发 `database is locked`、任务卡死，看起来“莫名其妙”。
2. **SQLite 的设计假设被打破**。SQLite 官方：WAL 模式要求所有进程同机共享内存，“WAL does not work over a network filesystem” https://sqlite.org/wal.html ；网络文件系统上的锁与 sync 语义不可靠可能导致损坏，官方建议数据与应用被网络隔开时用 client/server 数据库 https://a1.sqlite.org/useovernet.html 。JuiceFS 的锁实现比 NFS 好，但跨节点多副本共享同一个 SQLite 文件仍超出 SQLite 的支持模型【推断】。
3. **多副本/多进程共享嵌入式库**。K8s 里若 Cognee 开多副本挂同一 JuiceFS 目录：Ladybug 文件锁直接冲突、SQLite 单写者排队、LanceDB 并发写同一表靠 manifest 版本乐观并发、冲突报错【推断；Lance 格式并发写需外部协调为其已知模型】。官方文档亦称多进程共享同一嵌入式栈不是支持的配置。
4. **缓存一致性窗口**。JuiceFS 默认内核元数据缓存 TTL 约 1 秒、close-to-open 一致性【事实：官方 cache/POSIX 文档】；嵌入式库假设“写完立刻读到、mmap 页与文件一致”，跨客户端时可能读到旧目录项/旧 manifest，表现为数据“时有时无”、重启后恢复等【推断】。

**结论**：Cognee 默认栈是为单机零配置设计的；上云的正确姿势是三层外置。问题不在 Cognee 独有，任何“嵌入式 DB 文件放共享文件系统”的方案同理。

### 2. OpenViking 架构与文件系统要求

OpenViking 是字节跳动火山引擎开源的 “Context Database for AI Agents”（2026-01-05 建仓，2026-12 下旬约 44.1k stars、v0.6.0，AGPL-3.0，CLI/SDK 部分 Apache-2.0）【索引：https://reporadar.spreix.com/repos/volcengine/OpenViking 】。它把记忆/资源/技能统一成 `viking://` 虚拟文件系统，每目录带 L0 摘要（`.abstract.md`）、L1 概览（`.overview.md`）、L2 原文，渐进加载省 token【事实：官方文档 https://docs.openviking.ai/en/concepts/architecture ，2026-12-28 读取】。

#### 2.1 存储层到底是什么【事实，同上官方文档】

双层分离，这点设计得比 Cognee 默认栈干净：
- **内容层 RAGFS**（Rust 重写的 AGFS）：存 L0/L1/L2 文件与多媒体。后端可插拔：`localfs`（本地目录）、`s3fs`（S3 兼容对象存储）、`memory`（测试）。支持 multi-write：主后端 + 异步备份后端（`storage.agfs.backups`）。
- **向量索引层**：存 URI、稠密/稀疏向量、元数据、摘要文本。后端：`local`（本地持久化）、`http`（远程向量服务）、`volcengine/vikingdb`（火山 VikingDB）、`pgvector`（Postgres）。

但**默认配置是 `agfs.backend=local` + `vectordb.backend=local`，全部落在一个 workspace 目录**【事实：官方部署文档示例 https://docs.openviking.ai/en/operate/deployment/self-hosted 】。本地向量后端底层为 RocksDB 类嵌入式存储（Helm chart 要求 ReadWriteOnce PVC 并注明 “for RocksDB data”【索引：https://orange.jaytex.org/volcengine/OpenViking/tree/main/deploy/helm 】），另有 QueueFS、usage_audit 等 SQLite 文件。

#### 2.2 官方对 NAS/共享文件系统的态度——这是关键证据【事实】

官方部署文档（2026-12-28 读取）明文：
- 本地向量后端（`local`/`cuvs`）对 workspace 持独占 `.openviking.lock`，**single-replica only（unsafe on NAS）**；
- 多副本部署必须：共享向量后端（volcengine/vikingdb/pgvector/http）+ NAS 上用 `agfs.backend: "local_to_nas"` + 每副本隔离 queuefs/usage_audit 的 SQLite 路径，或改用 PostgreSQL QueueFS/PathLock。

来源：https://docs.openviking.ai/en/operate/deployment/self-hosted

**回答用户担心**：是的，若把默认 OpenViking 的 workspace 放 JuiceFS，你会遇到与 Cognee 同类甚至更明确的问题——官方直接说本地后端在 NAS 上不安全，且只能单副本；RocksDB/SQLite 小文件随机写在 JuiceFS 上的延迟问题同 §1.2【推断】。未检索到 OpenViking 针对 JuiceFS 的专门说明或 issue 结论（见 Could not verify），但 NAS 结论可类推 JuiceFS（同为网络文件系统）【推断】。

**但 OpenViking 有完整的逃逸路线**【事实】：内容层切 `s3fs`（直接用对象存储，不经 JuiceFS）、向量层切 `pgvector` 或 VikingDB、队列切 Postgres 后，它就是无状态服务，可多副本，JuiceFS 完全退出数据路径。这是它相对 Cognee 默认栈的优势——不是“基于文件系统所以危险”，而是“文件系统是逻辑范式，物理后端可换”。

其他风险【事实/索引】：项目仅约 1 年、发版极快（近乎每日），本地向量记录格式出现过单向不兼容升级（新格式旧版本读不了，降级须恢复备份，官方架构文档明示）；AGPL-3.0 对闭源商业化/对外提供服务有传染性要求，须法务确认（内部使用通常风险低，修改后对外提供网络服务须开源修改）。

### 3. 其他主流开源记忆实现横向对比

星数/活跃为 2026-12 下旬索引快照。**“JuiceFS 风险”指默认/典型部署把状态放共享文件系统时的风险；所有方案把数据库服务端的数据目录放 JuiceFS 都不推荐——数据库应放块存储或用云托管实例，JuiceFS 只做文件/备份。**

| 项目 | 定位 | 存储后端（云原生程度） | 图/向量/全文 | 部署复杂度 | 活跃度/许可证 | JuiceFS 风险 |
|---|---|---|---|---|---|---|
| **Hindsight** (Vectorize) | retain/recall/reflect 三动词，world/experience/observation 分型 | **单 Postgres+pgvector**：向量 HNSW、tsvector BM25、递归 CTE 图遍历、时间索引全在 PG【事实】 | 图✓ 向量✓ 全文✓ 时间✓ | 中（服务+PG；有 Helm/Docker） | MIT；2025-10 建仓，2026-12 星数报道 50k–72k 不一（增长异常快，慎看）【索引】 | **低**（外置 PG 时） |
| **Graphiti / Zep** | 双时态知识图谱框架（Zep 商业版的开源引擎） | 自带图库：Neo4j/FalkorDB/Neptune/Relate(嵌入式)；向量索引在图库内【事实】 | 图✓✓ 向量✓ BM25✓ | 中高（图库运维） | Apache-2.0，~33.9k★，2026-12-25 仍在 push【索引】 | 低（图库服务端+块存储）；嵌入式 Relate/Kuzu 模式高 |
| **Mem0** | 对话抽原子事实的用户/会话记忆层 | 20+ 向量后端（Qdrant/pgvector/Pinecone/Milvus/Redis…）；自托管 server 用 Postgres+pgvector【事实】 | 图✗（开源版已移除，平台版才有）向量✓ BM25✓ | 低 | Apache-2.0，~71k★，生态最大【索引】 | 低-中：默认 Qdrant 本地路径 `/tmp/qdrant` + SQLite history `~/.mem0/history.db`【事实】，须改服务端后端 |
| **OpenViking** | 文件系统范式上下文库（记忆+资源+技能） | RAGFS local/s3 + 向量 local/pgvector/VikingDB【事实】 | 图△（弱）向量✓ 稀疏/BM25 视后端 | 中高 | AGPL-3.0，~44.1k★，2026-01 建仓、发版极快【索引】 | **默认高；S3+pgvector 后低** |
| **Cognee**（现状） | 文档/对话→知识图谱+向量 | 三层可外置 PG/pgvector/Neo4j【事实】 | 图✓ 向量✓ 全文△ | 中高 | Apache-2.0，~33–34k★【索引】 | 默认高；外置后低 |
| **Letta (MemGPT)** | 有状态 Agent 运行时，记忆块自编辑 | Postgres+pgvector（native）/Turbopuffer/Pinecone；本地默认 SQLite【事实】 | 图✗ 向量✓ | 高（整套运行时） | Apache-2.0，~25.8k★；**V1 server 已退役**，重心转 letta-code（git+Markdown 记忆）【索引】 | 中；且方向已变 |
| **LangMem** | LangGraph 长期记忆工具库 | 委托 LangGraph BaseStore，生产用 AsyncPostgresStore【事实】 | 图✗ 向量✓ | 低（库） | MIT，~1.7k★；PyPI 最新 0.0.30 为 2025-10-27，节奏慢【索引】 | 低（PG store 时）；仅适合 LangGraph 栈 |
| **MemOS** (MemTensor) | “记忆操作系统”，MemCube 多知识库 | 自托管 Neo4j+Qdrant；图后端含 PolarDB/Postgres(AGE)，向量 Milvus/Qdrant【事实】 | 图✓ 向量✓ | 高（双库+重依赖） | Apache-2.0，~12.7k★，活跃【索引】 | 低-中；研究色彩重、组件多 |
| **MemU** (NevaMind) | 跨编码 Agent 的个人记忆 wiki | SQLite（本地单写）/Postgres+pgvector【事实】 | 图✗ 向量✓ | 低 | Apache-2.0 文本（GitHub 识别 NOASSERTION），~14.5k★；已从通用框架转个人/coding-agent 定位【索引】 | 中；定位与团队云服务不匹配 |
| **A-MEM** | Zettelkasten 动态链接记忆（论文代码） | ChromaDB（默认内存、持久化需自接）【事实】 | 图△（链接）向量✓ | 低 | MIT，~1.2k★；最后提交 2025-12-12，近乎停滞【索引】 | 高且无人维护，不选 |
| **Memobase** | 用户画像+事件时间线 | FastAPI+Postgres(pgvector)+Redis【事实】 | 图✗ 向量✓ | 中 | Apache-2.0，~2.9k★；**最后提交 2026-01-11**，云服务据报已下线【索引】 | 低，但维护风险高，不选 |
| **Supermemory** | 记忆/上下文引擎+应用，混合搜索 | 托管版 Cloudflare+Postgres；本地版单二进制、内嵌图引擎、数据在 `~/.supermemory` 一目录【事实】 | 图✓ 向量✓ 全文✓ | 本地低/企业自托管不清 | MIT（仓库），~32.3k★【索引】；自托管 lite 有 1 万文档授权限制的说法【索引】 | 中-高：本地版即文件目录型；企业自托管授权须先谈清 |

逐项要点：

- **Hindsight**：架构上最对题——它明确拒绝多存储扇出，向量/BM25/图/时间全压一个 Postgres【索引：https://lossless-group.github.io/context-v-corpus/corpus/hindsight/ 】，等于把 Cognee 三层运维合并成一个托管 PG。风险是年轻、星数暴涨的真实性、以及 benchmark 多为自报。POC 时重点验：中文抽取质量、reflect 延迟/成本、PG 规模上限。
- **Graphiti**：若你们重度依赖 Cognee 的实体关系与“事实随时间失效”（valid_at/invalid_at 双时态），它是语义上最接近的替代【事实：https://github.com/getzep/graphiti 】。代价：Neo4j 运维（或 FalkorDB，Redis 系、内存型，数据目录同样要块存储）、用户/会话/权限层自建。Zep 商业版（自有图库 Konig）可作为托管备选。
- **Mem0**：若记忆主要是“用户偏好/事实”而非文档知识图谱，它最省事；但注意 2026 年开源版已移除图记忆、写路径改 ADD-only【索引：https://llms-technical-reviews.com/p/mem0/ 】，与 Cognee 的图模型差异最大，迁移时关系信息会丢失（见 §5）。
- **Letta**：记忆块（core/recall/archival）理念好，但它是 Agent 运行时而非记忆库；且 V1 server 退役、let​ta-code 转向 git Markdown 记忆【索引：https://aiagentmemory.org/articles/letta-ai-guide/ 】，此时入场等于押注其新方向，不适合“只换记忆层”。
- **LangMem**：存储委托 Postgres 时天然避坑【事实：https://github.com/langchain-ai/langmem 】，但它是工具库不是服务，非 LangGraph 栈要自建抽取/调度/服务层，且发版停滞一年。
- **MemOS/MemU**：MemOS 组件最重（Neo4j+Qdrant+调度器），适合做研究对比不适合做生产底座【推断】；MemU 已转个人编码助手记忆，团队云场景错位。
- **A-MEM/Memobase**：架构不差但维护停滞（分别约 12 个月、11 个月无提交）【索引】，生产选型直接排除。
- **Supermemory**：产品力与热度高，但“开源”边界模糊：仓库 MIT、本地单二进制是内嵌图引擎+单目录（放 JuiceFS 同坑）、完整自托管走企业包【索引：https://github.com/supermemoryai/supermemory 】。除非接受托管 API 或谈清企业授权，否则不作为自托管底座。

### 4. 针对“云环境 + JuiceFS”的选型建议

#### 4.1 判定原则【推断】

天然避坑 = 应用无状态 + 状态在服务端数据库（Postgres/Neo4j/Qdrant 托管或块存储）+ 原始文件在对象存储。踩坑 = 任何嵌入式 DB 文件（SQLite/RocksDB/Chroma 本地/LanceDB 本地/Kuzu）落在 JuiceFS/NFS 上，尤其多副本共享。注意：把 Postgres/Neo4j/Qdrant 自己的数据目录放 JuiceFS 同样是坑（它们也用 mmap/WAL/文件锁）；数据库要么用云托管，要么 PVC 用块存储（RWO），JuiceFS 只承担：原始文档、导出备份、冷数据、跨节点共享只读文件。

#### 4.2 推荐落地方案

**方案 A（首选，图+向量都要）**：Hindsight + 云托管 Postgres(pgvector)（或块存储 PVC 的 PG）。JuiceFS 仅存原始文档与备份。先 2 周 POC 对比 Cognee 现网召回质量再定。
**方案 B（图谱语义优先）**：Graphiti + Neo4j（AuraDB 托管或块存储自建）；会话/用户层自建薄服务。
**方案 C（事实型记忆优先）**：Mem0 server + pgvector（与现有 PG 合并），明确改掉默认 SQLite history 与本地 Qdrant 路径。
**方案 D（零迁移修复）**：保留 Cognee，三层外置 Postgres+pgvector+Neo4j，DATA_ROOT 放 S3/JuiceFS，SYSTEM_ROOT 不再落 JuiceFS。作为对照组与回退路线，成本最低。

#### 4.3 如果坚持 OpenViking，怎么规避【事实配置项 + 推断组合】

1. **内容层**：`storage.agfs.backend = s3`（S3/OSS/MinIO 兼容对象存储直连），不要 localfs 指向 JuiceFS；或主后端放块存储 PVC、JuiceFS/S3 作为 `agfs.backups` 异步备份（multi-write）。
2. **向量层**：`storage.vectordb.backend = pgvector`（已有 PG 时）或 VikingDB；禁用 `local/cuvs` 上共享存储。注意切换向量后端不自动迁移存量向量，需 reindex/OVPack 迁移（官方 Vector Backends 页【索引：https://docs.openviking.ai/en/guides/16-cuvs/llms.txt 】）。
3. **队列/审计**：QueueFS 与 usage_audit 切 PostgreSQL 后端，或每副本独立本地路径；多副本时 `server.temp_upload.default_mode="shared"`，NAS 场景才用 `local_to_nas`（官方多副本清单【事实】）。
4. **workspace**：即使后端外置，workspace 仍有锁文件/临时文件，放块存储 RWO PVC，单副本起步验证，再扩多副本；JuiceFS 只做 ovpack 备份与原始资源冷存。
5. **版本治理**：锁定版本、升级前备份（本地格式单向兼容问题提示其升级风险）、AGPL 法务确认、中文 embedding/VLM 成本评估（每文件/目录生成 L0/L1 需 VLM 调用，文档量大时成本显著【推断】）。

### 5. 迁移成本提示（从 Cognee 迁出）

数据模型差异【事实+推断】：Cognee 是 dataset 隔离的实体-关系图 + chunk 向量 + 原始文件；Hindsight 是分型事实+链接；Graphiti 是 episode→实体/事实边（双时态）；Mem0 是原子事实条目；OpenViking 是文件树+L0/L1 摘要。**没有任何一家能无损导入 Cognee 的图**：实体类型、边标签、ontology、provenance 都会在转换中丢失或变形；embedding 模型/维度不同则必须全量重嵌。

现实路径【推断】：
1. **保原始层**：`DATA_ROOT_DIRECTORY` 的原始文件/文本是唯一可无损迁移资产，先盘点完整性；图与向量视为可重建的派生数据。
2. **重放而非搬运**：把原始文档/对话按时间重放到新系统重新抽取（LLM 成本 = 全量 cognify 一遍），用新系统的抽取结果为准；不要写图-to-图转换器，除非图里有人工标注/ontology 资产——有的话单独评估。
3. **双写与影子评估**：新旧并行写入、离线对比召回（准备 50–200 条真实查询的标注集），达标后切读流量，旧系统只读保留一个周期。
4. **工作量量级【推断，须按数据量校准】**：POC（含部署+小样本重放+评估）约 1–2 人周；生产迁移（全量重放、双写、权限/多租户映射、监控备份）约 3–6 人周，文档量/LLM 抽取吞吐是主要变量；若选 OpenViking 另加 AGPL 评估与 S3/pgvector 部署调优约 1 人周。方案 D（Cognee 外置）约 2–5 人日。

## Could not verify

- 用户现网 Cognee 的具体配置（是否默认嵌入式栈、副本数、JuiceFS 元数据引擎与挂载参数、报错日志）未知，§1.2 的归因是机制推断，未实测复现。
- 未检索到 OpenViking 针对 JuiceFS 的官方说明/已知 issue；NAS 结论类推 JuiceFS 属推断。OpenViking 本地向量后端 RocksDB 细节来自 Helm chart 索引，未读源码确认版本与参数。
- 各项目星数/最近提交为 2026-12 下旬第三方索引快照（Hindsight 星数各源差异大），非 GitHub 实时值；许可证以仓库标注为准，Supermemory 自托管授权、MemU 许可证识别异常须以官方文本/商务确认。
- 各系统中文抽取/召回质量、benchmark 真实性未独立验证；报告未做安装实测。

## Sources

一手（官方文档/GitHub，2026-12-28 读取，index）：
- Cognee Store Configurations — https://docs.cognee.ai/guides/store-configurations
- Cognee S3 Storage — https://docs.cognee.ai/guides/s3-storage
- OpenViking Architecture & Storage — https://docs.openviking.ai/en/concepts/architecture
- OpenViking Self-Hosted Deployment — https://docs.openviking.ai/en/operate/deployment/self-hosted
- JuiceFS POSIX Compatibility — https://juicefs.com/docs/cloud/reference/posix_compatibility/
- JuiceFS Cache — https://juicefs.com/docs/community/guide/cache/
- SQLite WAL — https://sqlite.org/wal.html ；SQLite over network — https://a1.sqlite.org/useovernet.html
- Graphiti — https://github.com/getzep/graphiti
- LangMem — https://github.com/langchain-ai/langmem
- MemOS — https://github.com/MemTensor/MemOS
- MemU — https://github.com/NevaMind-AI/memU
- A-MEM — https://github.com/agiresearch/A-mem
- Memobase — https://github.com/memodb-io/memobase
- Supermemory — https://github.com/supermemoryai/supermemory

二手/索引（星数、活跃度、源码走读，2026-12-28 检索）：
- https://llms-technical-reviews.com/p/mem0/
- https://lossless-group.github.io/context-v-corpus/corpus/hindsight/
- https://lossless-group.github.io/context-v-corpus/corpus/openviking/
- https://aiagentmemory.org/articles/letta-ai-guide/
- https://reporadar.spreix.com/repos/volcengine/OpenViking
- https://plori.ai/blog/juicefs-metadata-postgres-to-redis
- https://github.com/irresi/awesome-agentic-knowledge-base/blob/HEAD/surveys/MemTensor__MemOS.md
- https://agentsystems.blog/memobase-review
- https://www.memoryatlas.dev/frameworks/a-mem
