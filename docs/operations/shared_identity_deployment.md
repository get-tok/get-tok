# 共享身份部署与恢复

本文记录 GetTok 共享身份接入的启动、升级、临时数据和故障恢复约束。账户规则见[身份与租户](../domains/identity_and_tenancy.md#shared_identity_sessions)，字段定义见[共享身份配置](../interfaces/configuration.md#shared_identity_configuration)，浏览器接口见[HTTP 接口](../interfaces/http_api.md#shared_identity_browser)。当前 ordinary TEST 接入不能作为独立连续性、真实 GitHub/Google/GitLab brokerage 或生产恢复策略已经通过验证的证据。

## 部署边界

Identity 负责中央账户状态和 admission；Keycloak 负责本次用户认证；GetTok 保留本地账户、资金、团队及资源权限。human 和 workload 使用不同 client ID 与 secret，浏览器没有服务凭据。配套 Go wire 使用原生模块解析的不可变 Identity producer 版本，完整 commit、版本与校验值保存在 `backend/go.mod`、`backend/go.sum` 及配套 source manifest。协议更新需要同时检查 consumer 的兼容性和拒绝语义，不能替换为浮动 main 或本地 `replace` 后发布。

先在独立 TEST 环境配置 issuer、authority incarnation、consumer 及 exact callback。生产配置使用 HTTPS，并让反向代理保留与 `central_identity.origin` 相同的 Host。浏览器页面与 `/api/v1/auth/central/*` 使用同一公开 origin；不允许用 sibling origin 或宽泛 CORS 补偿不匹配。代理日志必须避免保存 callback query、Cookie、Authorization、密码和 CSRF headers。

固定的 `security.secret_encryption_key`（通过版本 2 YAML 显式引用环境变量）由现有 AES-GCM adapter 加密一次性 browser intent，与数据库一起备份。轮换前停止新 login starts，等待最长 5 分钟的旧事务结束，再按既有 secret 运维程序切换。已经提交的 opaque sessions 不保存 upstream token，不能把换密钥当成全部退出。

Keycloak broker alias 的存在和真实 provider 回调需要单独验证。GetTok 默认显示 `providers: [github, google]`；显式配置其他 alias 会替换这个列表，`gitlab` 仍可显式启用。该列表不会创建 Keycloak identity provider、GitHub App、Google OAuth client 或 GitLab application。只有对应 broker 已配置并启用的 alias 才应对用户显示。真实 provider 凭据和生产域名应由对应环境提供，不能用 fixture client secret 替代。

Google Console、组织和生产回调配置由 Identity 的 [Google sign-in handoff](https://github.com/agent-teams-ai/identity/blob/main/docs/operations/google-sign-in-handoff.md) 统一维护。Google OAuth client secret 只属于 Keycloak broker，GetTok 仍使用自己独立的 human client 并发送允许的 `google` hint。浏览器按钮使用 [Google 官方资源](https://developers.google.com/identity/branding-guidelines) 中未改动的渐变 G 和 HTML configurator 的字体回退；官方主文说明的 Google Sans 要求与该 configurator 尚有差异，因此源码和本地 fixture 不代表 Google 品牌审核或真实 provider 验收已完成。

## 升级与迁移 317

按[部署与迁移](deployment_and_migrations.md#migration_execution)停止旧后端，备份并验证恢复，然后整体部署配套前后端。迁移 `317_central_identity_sessions.sql` 增加默认 false 的 `users.central_managed` 以及 binding、session、login transaction 三张表。初始化过程中先执行迁移，成功后才监听请求。

升级后共享身份仍默认关闭。先验证 unmanaged 用户的现有登录、刷新和 API Key 网关调用，再显式启用 TEST 接入。新中央注册仅创建独立的新本地 owner；既有邮箱冲突必须显示冲突。只有已独立批准并实现的迁移 proof profile 才能开放旧账户转换，当前 password/TOTP 候选保持 TEST-only。

一旦存在 `central_managed=true` 的用户，不能回退到忽略该字段的旧二进制：旧实现会重新接受之前已经被关闭的 human 认证路径。回退必须保留理解栅栏的兼容版本，或在完全停止业务写入后执行经过验证的整体数据库恢复，并处理恢复期间的资金与凭据变化。不得清空栅栏或删除 binding 来恢复登录。

## 账户关闭与迁移 318

迁移 `318_central_identity_closures.sql` 增加独立于本地用户和 binding 的持久关闭记录。记录保存精确的 authority/account、closure revision、participant generation 和 manifest version 1。即使关闭先于首次注册到达，也只写入禁止准入的记录，不创建用户。写入与撤销现有中央 session 在同一事务中完成；失败或取消会整体回滚。相同 tuple 可以重试，不同 revision 或 generation 不会替换原记录。

`closure_enabled` 默认 false。显式启用前配置第三个独立的 `terminal_client_id` 和 `terminal_client_secret`，由 Identity 授予固定的 `identity.closure:participate` 用途。它不使用 human 或只读 status 凭据，也没有 consumer 请求字段。启动后读取最多 16 项的一页，先逐项提交本地关闭记录，再报告 `repair-required`。每页有 20 秒预算，完成或失败后等待 30 秒；分页游标只存在内存，失败和新一轮扫描从头读取。关闭应用时取消并等待这项工作，然后才释放数据库。

`repair-required` 明确表示产品清理尚未完成。本地 owner、角色、余额、团队和机器凭据仍由各业务所有者管理；注册提交后的订阅和推广关系也不能仅凭关闭记录推断已经处理。本实现不报告 `not-provisioned`、`erased` 或 `retained-by-policy`，不选择留存政策。丢失 report 响应后，重试相同 tuple；不得清除关闭记录或改写 generation 来绕过冲突。

已有关闭记录时，回退版本必须继续检查迁移 318 的栅栏。备份和恢复需要包含该表以及已有 binding、中央 session 和业务账户；删除 binding 或重启进程不会恢复关闭账户的准入。暂停 terminal polling 也不会清除已经提交的关闭记录，尚未处理的 obligation 继续保留在 Identity。

## 时限与临时数据

| 数据 | 准入期限 | 清理 |
| --- | --- | --- |
| login transaction | 创建后最多 5 分钟，一次消费 | 新 start 最多清理 100 个已过期超过 1 小时的事务 |
| opaque session | 本地最多 5 分钟，且不晚于 human admission 和 ID-token expiry | 新 start 最多清理 100 个已过期超过 24 小时的 session |
| account status | 60 秒总预算，已包含 5 秒 clock uncertainty | 新观察按 revision 单调合并，不能丢掉已见的拒绝状态 |
| workload token | 服务端缓存最多 60 秒，且早于 provider expiry 至少 5 秒 | 过期后重新申请独立 client-credentials grant |
| binding 与 `central_managed` | 持久的归属及认证栅栏 | 临时数据清理永不删除 |
| `central_identity_closures` | 与本地用户是否存在无关的关闭栅栏 | 普通 session 清理和重新登录永不删除 |

清理通过带索引和 `SKIP LOCKED` 的有界数据库操作执行；无新登录时，过期临时记录保留但不会获得认证能力。清理保留期与准入期限是两件事。数据库备份应包含 sticky fence、bindings 和业务账户，不能只恢复 users 或只恢复 Identity 的账户表。

## 故障处理

Identity、Keycloak 或网络故障时，不使用旧的 ACTIVE 观察继续放行，也不切回 legacy credential。上游暂时不可用返回 503；显式拒绝的 session 返回 401。局部退出只依赖当前本地 session 和 CSRF，因此无需 Keycloak 在线；本地数据库故障则不能报告退出成功。

账户仍 ACTIVE 但 session 的 security epoch、attachment generation 或截止时间不同，必须重新进行 human flow。修正数据库、重启服务、重新取得 workload token 都不能更新原 session proof。相同 revision 的冲突证据按错误处理，先排查 authority 数据恢复或版本错误，不覆盖已有观察。

生产保护操作仍要求已经验证的独立连续性 profile。403 `CENTRAL_PROOF_REQUIRED` 不表示账户丢失，也不应自动退出普通 session。Keys 页面持续说明当前社交登录不能管理 API 密钥、需要额外账户验证，并隐藏创建入口；刷新只重读权限，不会提升准入。后台模式只保留 central capability、session bootstrap 和退出，新登录与 callback 继续被后台模式 guard 拒绝。

## 验证入口

普通单元测试覆盖协议时间、计数器、生产 cookie 属性、Origin 和旧 JWT 栅栏。`integration` 标签的 PostgreSQL 测试执行完整应用迁移，验证一次性消费、原子注册、失败回滚、并发归属、密码变化后的绑定拒绝以及已见撤销不会被旧 ACTIVE 覆盖。关闭测试通过真实数据库锁分别固定注册先到和关闭先到的顺序，并检查取消、撤销失败的整体回滚、精确重试以及 binding 丢失后不能重新创建 owner。

原生 join 使用 `TestCentralNativeBFFCookieFlow`，构建标签为 `integration,native_identity,embed`。Identity 的 native runner 启动真实 Keycloak 和 Identity HTTP，并传入 loopback TEST 数据库及单独的 browser/lifecycle argv。缺少这些依赖时，测试失败，不跳过。前端使用既有 `make build-frontend` 生成 `backend/internal/web/dist`，由生产 SPA middleware 交付；不使用测试 HTML、伪造 session 接口或手工注入浏览器 cookie。

持续验证由 [Shared Identity E2E workflow](../../.github/workflows/shared-identity-e2e.yml) 运行，authority checkout 固定到明确的 commit，两个仓库各自使用固定工具链。在 Identity checkout 中执行 `pnpm test:native-gettok`；consumer 配置使用 `GETTOK_NATIVE_REPOSITORY`、`GETTOK_NATIVE_GO`、`GETTOK_NATIVE_BROWSER_COMMAND` 和 `GETTOK_NATIVE_DATABASE_URL`，同时提供 workflow 列出的独立 PostgreSQL、Keycloak 和 TEST client 参数。launcher 先从实际 consumer 源码编译 Go fixture，再启动 Keycloak；预编译 binary 路径由 launcher 自己管理，不接受外部替代。

完整链路包括未绑定 login 拒绝、显式注册、真实浏览器点击进入 Keycloak、callback、刷新页面、CSRF 拒绝、本地 logout，以及 production Identity lifecycle suspend 后原 cookie 被拒绝。测试还要求只在内存保留原 callback 与 transaction cookie，重放一次后返回固定失败，不新增 owner、binding 或 session。关闭并恢复自有 TEST loopback 代理时，未过期 cookie 的 session 和 auth/me 请求必须先返回 `503 CENTRAL_UNAVAILABLE`，恢复后仍是同一 owner 和原截止时间；真实 Identity 进程保持运行，这不是生产 outage 证明。Go 测试只输出有界 stage/result JSON；浏览器和 lifecycle 子进程有超时和退出处理。这个链路通过与否以对应 exact commit 的实际执行结果为准，编译、fixture 代码或 provider-only 测试不能替代 joined E2E 的结果。

跨产品浏览器 TEST 使用同一文件中的 `TestCentralJointBrowserSSO`，与原 native 链路共用真实 BFF、迁移后的数据库和生产 SPA startup。`GETTOK_NATIVE_JOINT_PROVIDER` 缺省为空，保留普通 Keycloak 登录；值为 `github` 或 `google` 时只显示对应入口，其他值会使 TEST setup 失败。该选择由联合 runner 配合独立的本地 broker fixture 提供，不会启用真实 provider 凭据。ReviewRouter 的实际 Web/worker 检查通过并停止各自进程后，联合阶段重新建立隔离的 Keycloak、Identity 和两个产品环境。一个 Chromium context 只完成一次上游认证，随后通过另一产品的真实入口完成 SSO；两端保留各自的 opaque cookie 和本地 owner，并映射到同一中央账户。场景分别检查本地退出的隔离性，再用已有 producer lifecycle owner 执行 suspend，要求两端原 session 在各自原截止时间之前被拒绝。intake 仅在两个 callback 已提交后启动，浏览器 child 的结果和失败只保留固定字段。该入口要求匹配双方 exact commit 的实际联合执行；源码、格式化或编译结果不代表共同浏览器 SSO 已通过，也不覆盖外部 GitHub/Google/GitLab brokerage 或生产激活。

关闭场景先保留已有 suspend 断言，再恢复账户并通过空 provider cookie jar 完成新的真实认证。它确认新 cookie 在关闭前返回 200 且仍在原有效期内，随后执行真实 Identity close、terminal pending → 本地事务 → repair report，并检查该 cookie 返回 401。相同链路检查关闭 tuple、session 撤销、owner 和余额不变、repair page、精确重试，以及延迟的关闭前 `CompleteLogin` 不能插入新 session。此场景同样必须在固定 producer 和 consumer 提交上实际通过，不能把之前的 suspend 拒绝算作关闭证据。

### Provider-native logout 的有限期限

原生 join 还检查 Keycloak 单个 native session 已经结束、GetTok 没有收到通知时的行为。producer 的 compiled TEST command 仅对 loopback `identity-test` realm 内的 `gettok-test-bff` client 临时设置 30 秒 token lifetime，要求原设置继承 realm 的 300 秒值。新的真实 ordinary login 取得签名 token 后立即恢复原设置，并读取完整 client 配置确认；失败清理也必须完成恢复。之前签发的 token 和 session 不受修改。

新 session 的真实 `sid` 通过 Keycloak Admin API 删除，并读取该用户的 session 列表确认只有目标消失。当前 TEST client 没有 back-channel 通知地址，因此这里验证通知缺失，不验证 signed logout token 的处理。GetTok 仍通过 production Connect client 读取 fresh ACTIVE，账户 revision、security epoch、attachment generation 和 cutoffs 保持不变。新的 status deadline 可以晚于旧 human proof，但不能重写原 session 或 proof 的截止时间。

测试在原期限内确认同一 cookie 仍返回 200，在实际原期限之后显式重放同一服务端签发的 cookie，并要求 401。它同时检查本地 session 没有被撤销或改写，Identity 原 receipt、owner 和余额保持不变。手动重放保留的 cookie 避免把 cookie jar 的自动过期误认为 BFF 的拒绝。30 秒只限制这项 TEST 的运行时间，生产 D8 控制范围和数值期限仍未选择。

producer launcher 提供 `GETTOK_NATIVE_PROVIDER_SESSION_COMMAND` 的已编译 argv，使用原生 build 和 `prepareTestRuntime` 产物。consumer 的固定 harness 必须包含该命令及必需的 `nativeGetTokProviderLogout` witness；旧 harness、source review 或编译通过不能替代匹配双方提交的实际 E2E。

<a id="ordinary_lifecycle_delivery"></a>
## 普通 lifecycle 投递与迁移 319

Identity 通过已有 outbox 向预先配置的 JetStream stream 发布普通账户事件。GetTok 使用独立的 broker 凭据接收固定 subject `identity.lifecycle.v1.<consumer_id>`，先校验受信任的 recipient、authority incarnation、合同版本和所有计数器，再在 PostgreSQL 中提交 inbox 及准入下限。无 binding 的账户也保存下限，但不会创建本地用户。账户 revision 对单个 recipient 不保证连续；缺少中间 revision 不构成丢弃后续事件的理由。

首次事件随后通过既有 `identity.status:read` workload 取得真实当前状态。RPC 在数据库事务之外执行，使用单独的 token cache 和 HTTP transport；完成写入时重新检查最新下限和真实 deadline。有效状态与 applied receipt 在同一事务内提交，之后才确认 broker ACK。重复且已经 applied 的同一事件只做 ACK，不再请求状态，不延长原 session、proof 或 status lease。不同内容复用 event ID 会留下冲突，不能覆盖原记录。

状态读取失败、旧状态落后于已见下限或最终事务失败时，事件保持未完成。ACK 不确定时，已经提交的 applied receipt 保留；broker 重投仍走只确认 ACK 的路径。取消、权限拒绝、broker 断开或 poison message 都不能被解释成正常空队列，也不能据此认定本地处理完成或主动确认 ACK。正常有界 pull 未收到消息则返回空结果，不产生失败告警。broker 的 ACK floor 不是本地处理完成证明：达到 `MaxDeliver` 时，JetStream 可以移除 pending delivery 并推进该位置，即使 GetTok 从未确认消息；单纯重启同一 durable 不会恢复这项投递。排查时必须把 delivery-exhaustion advisory 与对应 inbox receipt 一起核对，不能只读取 ACK floor。参见 [JetStream 2.15.3 的投递上限处理](https://github.com/nats-io/nats-server/blob/v2.15.3/server/consumer.go)。

五个 `central_identity.lifecycle_*` 字段必须一起配置：`broker_url`、`broker_user`、`broker_password`、`stream` 和 `durable`；完整字段名见[共享身份配置](../interfaces/configuration.md#shared_identity_configuration)。缺省全部为空，已有共享身份模式不会额外启动连接；只填其中一部分会在启动前失败。这里没有另一个 enable 开关。生产连接使用系统信任的 TLS，明文 NATS 只允许现有 TEST profile 下的 literal loopback 地址。配置不能内嵌凭据、选择其他 recipient，或借用 human、status、terminal secret 作为 broker 密码。

应用只绑定已经存在的 file-backed stream 和 durable，不创建或修改 broker 资源。生产和 TEST 都要求精确 subject/filter、stream 使用 `DiscardNew` 且 `MaxBytes` 为正数、durable 为通过 `Fetch` 读取的 pull consumer，以及 explicit ACK、有界的 `MaxDeliver`、`MaxAckPending` 和消息大小。启动后只有一个有所有者的消费循环；停止时取消并等待它，再关闭 NATS 和状态 HTTP transport，最后才释放共享数据库。当前连接不自动重连；故障会保留可观察的 incomplete 诊断，重建应用资源后使用同一 durable 和 inbox 恢复。空 pull 不能消除之前的失败诊断。

迁移 `319_central_identity_lifecycle_inbox.sql` 增加 `central_identity_lifecycle_floors` 和 `central_identity_lifecycle_inbox`。备份必须包含这两个表及 binding、session、关闭栅栏和本地业务账户。没有自动 inbox 清理、retention 选择或“已经擦除”的结论。TEST broker 使用有限容量和 `DiscardNew`：达到容量会拒绝发布，不能静默删除未解决事件。达到投递次数上限、payload 冲突及未完成的 reconciliation 需要检查 broker 和已有 inbox 诊断；不得通过 ACK poison message、删除下限或跳过 checkpoint 来恢复表面成功。

恢复较早的 PostgreSQL 备份不同于单纯进程重启。正常重启保留相互一致的 durable 与 inbox；旧备份可能缺少 broker 已确认的 receipt 和账户下限。恢复后应保持 lifecycle 消费和业务流量停止，直到核对 broker consumer 的确认位置与恢复后的 inbox。若 broker 已领先，必须先执行部署所有者定义并验证的 broker 侧对账或重放程序，再恢复消费和流量；不能跳过 checkpoint、删除本地下限或把重新启动当作补齐。此约束不选择新的生产恢复或留存政策。

新增 native 场景使用真实 broker、生产 consumer/status adapter 和同一 PostgreSQL。它先读完早期事件，再对真实 suspend 事件观察本地 applied commit；有所有者的 loopback relay 在转发实际 `+ACK` 请求前断开连接。测试要求原 consumer 报告不可用，独立 broker readback 仍显示未 ACK，然后重建独立 adapter/consumer，等待真实 ACK wait 后重投并确认 ACK-only 路径、相同 stream sequence、零次新 status RPC 和原 receipt/session deadline 未变。这里验证 ACK 请求丢失与同一 Go 进程内的 composition 重建，不宣称 broker 已确认 ACK 后响应丢失，也不宣称操作系统进程重启。

这一场景沿用原 native 总预算和独立的 30 秒阶段预算，保留 provider-native logout、浏览器、关闭及资金断言。源码、Go 编译或生成绑定完成都不代表它已经通过；结果只取固定 producer/consumer 提交的实际 joined E2E。生产 PubAck 丢失后的 outbox settlement 另有 producer 侧验证，不能由该 consumer 场景代替。

NATS Go client 使用原生模块解析的 `v1.56.0`，对应[官方源码](https://github.com/nats-io/nats.go/tree/d18c9e7a4d9fb75371669402abaf0c1ca38e0f5a)。Identity 发布侧使用固定的 NATS JavaScript `3.5.0` 与 TEST server `2.15.3`；具体输入和作用域由 producer 的 lifecycle runbook 及 native manifest 记录。
