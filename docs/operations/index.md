# 运维文档目录

> 上级目录：[工程文档](../index.md)

## 范围

本分类记录构建和部署、数据库演进、运行观测、数据维护、入口安全和仓库的开发流程。给部署者的逐条命令手册在 `guides/`，作为相关资料引用，不属于 Project Doc。

## 文档

- [Native GetTok subscription operations](native_gettok_subscriptions.md)：原生应用凭据、精确付费周期、订阅专用结算、暂停及恢复边界，以及默认关闭的 NOWPayments 生产档案。读取时机：部署或恢复 Desktop 订阅接入、处理付款证据、准备加密货币生产收款或排查已接受请求时读取。
- [Paddle sandbox agent handoff](native_gettok_paddle_handoff.md): Russian-language owner-requested assignment for merchant setup, SDK provider qualification and native paid-period acceptance. Read when handing the authorized sandbox work to another agent.
- [Live Paddle merchant](native_gettok_paddle_live.md): live seller 285500 prices, closed production checkout switch, notification destination, API key and secrets, and the owner inputs still open. Read before deploying the payment host or opening production checkout.
- [Native plan versions](native_gettok_plan_versions.md): where plan terms, prices, the upstream tariff and routing live, what each change reaches, how to publish a new version, and the planned move of existing subscribers at renewal. Read before changing a plan, a price or the upstream provider.
- [Native refunds and abuse limits](native_gettok_refunds.md): what Paddle decides as merchant of record, the 14-day and 10% refund rule, the operator check before a refund, abuse signals and the maximum loss per plan. Read before publishing refund terms, issuing a refund or reviewing refund abuse.
- [Native plan changes](native_gettok_plan_changes.md): mid-period upgrade with Paddle proration, downgrade at the next renewal confirmed by lifecycle evidence, allowance math, `change_pending`, held and replayed evidence, and what remains before enabling the `plan_changes` switch. Read before enabling plan changes, changing their code or reviewing a held plan change receipt.
- [Paddle completion plan](native_gettok_paddle_completion_plan.md): proposal for the actual renewal, merchant-term Desktop journey and production checkout with SDK release. Read before planning Paddle work after the merchant 47300 evaluation.
- [Native subscription scope and financial review](native_gettok_evidence/identity_r1_r7_review.md)：源码摘要、独立审查发现及对应复查。读取时机：评估原生订阅的状态归属、并发、延迟结算和验证范围时读取。
- [Native payment custody and restore review](native_gettok_evidence/payments_r8_review.md)：独立检查付款证据、原始交易归属和完整数据库恢复。读取时机：评估付款确认、重放及恢复边界的验证结果时读取。
- [Native qualification workflow review](native_gettok_evidence/qualification_r10_review.md)：独立检查真实服务编排、固定源码与客户端包、系统凭据库及证据脱敏。读取时机：评估原生订阅 CI、源码输入和端到端验证范围时读取。
- [插件运维](plugin_operations.md)：插件安装、签名来源、更新恢复、紧急开关、资源观察与数据备份。读取时机：部署或排查插件、调整分发代理、轮换索引密钥或恢复安装与业务数据时读取。
- [部署与数据库迁移](deployment_and_migrations.md)：构建产物、运行方式、首次初始化、迁移机制，以及通用的升级、备份和回退规则。读取时机：修改 Docker 或二进制发布、启动装配、数据库迁移、备份或升级流程时读取。
- [共享身份部署与恢复](shared_identity_deployment.md)：Identity 凭据边界、迁移 317、318、319、有限 session、临时数据清理及回退。读取时机：启用共享登录、排查中央账户故障、运行 native E2E 或恢复账户。
- [版本升级说明](upgrade_notes.md)：记录配置文件版本、模型目录变化，并按迁移编号列出需要特别处理的升级：停机要求、缓存版本变化、验证和回退方式，并标出已被取代的专题。读取时机：升级跨越多个版本、编写新的破坏性迁移，或核对某个历史字段的来龙去脉时读取。
- [可观测性与数据生命周期](observability_and_data_lifecycle.md)：日志、Ops、Usage、审计、聚合、清理和备份的总览，以及到详细文档的入口。读取时机：判断数据归属、留存、备份范围，或进入观测的详细文档之前读取。
- [请求 ID 与请求查询](request_lookup.md)：统一请求标识、内存批写、外部别名、计费兼容和请求详情。读取时机：修改请求 ID、记录、搜索、详情权限或请求记录留存时读取。
- [提供商维护](provider_maintenance.md)：凭据刷新、管理操作、临时不可调度、提供商测试、自动恢复、额度和能力探测、OAuth 用量查询。读取时机：修改 token refresh、提供商状态、计划测试、quota 和 endpoint capability 探测或恢复策略时读取。
- [上游传输安全](upstream_transport_security.md)：代理生命周期、连接池隔离、TLS 指纹路由、目标和重定向校验、Header 安全。读取时机：修改代理、HTTP client、TLS profile 和 router、base URL 或直连回退时读取。
- [运维监控与告警](ops_monitoring_and_alerting.md)：Ops 信号、实时和历史查询、告警规则、静默、邮件通知和计划报告。读取时机：修改 Ops collector、dashboard、错误采集、告警评估或报告任务时读取。
- [开发、验证与上游同步](development_workflow.md)：工具链、依赖规则、编码约定、后端文件组织、生成代码、测试分层、Issue 与 PR 模板、发布和 fork 同步。读取时机：准备开发环境、修改 schema 或依赖、新增或改名后端文件、运行验证、创建 Issue 或 PR、发布或同步上游时读取。
- [边缘与 HTTP 入口安全](edge_security.md)：长连接场景下的入口限制、可信代理、流式传输，以及应用和网络边缘在 DDoS 防护上的分工。读取时机：修改 HTTP server、反向代理、请求限制、客户端 IP 解析、SSE 或 WebSocket 时读取。
- [使用记录与运维预聚合](pre_aggregation.md)：Usage 和运维查询的预聚合、回填、降级和清理规则。读取时机：修改聚合任务、Usage 和仪表盘的查询路由、时间桶或历史回填时读取。
