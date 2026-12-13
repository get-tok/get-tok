# 版本升级说明

本文记录跨版本升级中需要特别注意的停机窗口、配置迁移、验证项与回退限制。迁移执行机制和通用兼容规则见[部署与数据库迁移](deployment_and_migrations.md)；当前生效的认证缓存版本与调度缓存命名空间以[提供商调度与缓存一致性](../architecture/provider_scheduling_and_cache.md)为准，本文历史条目中提到的缓存版本仅代表当时迁移的值。

## 迁移 317：共享身份与账户认证栅栏

迁移增加默认 false 的 `users.central_managed` 和中央 binding、session、login transaction 表，现有用户不会自动迁移。前后端整体升级后，共享登录仍需显式配置启用；先验证原有用户登录、刷新和 API Key，再验证新的中央注册与退出。

一旦账户被中央管理，回退版本必须继续识别该字段，否则旧 human 凭据可能重新获得登录能力。保留 bindings 和认证栅栏，不能通过删除它们恢复旧登录。部署密钥、恢复限制和验证入口见[共享身份部署与恢复](shared_identity_deployment.md)。


## 章节导航

- [通用升级与回退规则](#通用升级与回退规则)：所有跨版本升级的共同步骤与停机边界。
- [未发布与近期升级](#未发布与近期升级)：当前待发布变更及迁移 292 到 337 的详细步骤。
- [关键破坏性历史升级](#关键破坏性历史升级)：迁移 282 到 291 中涉及停机或结构大改的专题。
- [更早历史迁移速查表](#更早历史迁移速查表)：迁移 234 到 281 的快速索引与已取代状态。

## 通用升级与回退规则

1. 单实例前后端始终作为同一版本整体切换；升级前停止接收新流量，按关闭流程停止旧后端，确认在途请求与后台任务结束。
2. 停机迁移前必须备份并验证 PostgreSQL（涉及缓存或文件结构变更时一并备份 Redis、配置和 `pages/`、`plugins.dir`）。
3. 由目标版本后端执行前向迁移并完成抽样验证后，再恢复外部流量。
4. 需要撤销数据库变更的回退必须停止新版本并恢复升级前备份（含对应的 Redis、配置与前端资源）；仅回退二进制或删除迁移记录不会撤销表结构变更。

## 未发布与近期升级

### 未发布：支付宿主固定 Payments SDK 0.8.0，新增套餐变更路由与 `planRank`

1. 支付宿主固定 Payments SDK `0.8.0`（发布 `v0.8.0`，提交 `9b0c4bb2bf7e0ac594c88bcd05ccf314a3c700d8`）。由该提交源码构建的三个公开包与发布附件逐字节一致（见发布的 `SHA256SUMS`），也与 npm 上已发布包的完整性校验值一致；私有 NOWPayments 包由同一提交构建。0.8 新增月付套餐中途变更（`changePlan`：`prorated_now` 立即按比例收取差价，`next_renewal` 在下次续费按新价格收费）、`plan_change` 完成事实和套餐排序 `planRank`。解码器 `paddle-supported-profile/5` 读取 Paddle `subscription_update` 收费，每行仍带税额拆分，GetTok 对它的核对与 `/4` 相同。解码器版本属于 API 回执的标识，所以升级后对每个对象的第一次认证读取会生成新回执，并可能多发布一个证据修订；周期标识不含金额，GetTok 只授予一次。SDK 不修改数据库结构，其他变更见 SDK 变更日志和 0.8 迁移指南。
2. 支付宿主新增私有路由 `/v1/subscriptions/change-plan`，计费方式由宿主按目录 `planRank` 决定，不接受调用方传入（见[支付宿主说明](../../integrations/payments-host/README.md#private-rest-boundary)）。该路由默认关闭：宿主配置不写 `planChanges: true` 时一律返回 `unsupported`，不会向 Paddle 发出任何套餐变更。在 GetTok 能为 `plan_change` 授予额度之前不要打开它。GetTok 只在其配置 `native_payments.plan_changes` 打开时调用该路由（见[迁移 337](#迁移-337原生月付套餐中途变更)），该配置默认关闭；关闭时 GetTok 不因 `plan_change` 完成事实授予或修改额度：这类事实既不是 `initial` 也不是 `renewal`，继续被持有，用户中心的升级、降级按钮保持不可用。
3. 月付套餐可选 `planRank`（非负整数，越高越贵，同价套餐同级）。原生目录的 `offer` 与支付宿主 `offers` 必须带相同的值或都不带；只有一边设置时，该套餐的新结账以 `catalog_mismatch` 拒绝。为现有套餐补充 `planRank` 不需要新版本或数据迁移，已有订单保留不带排序的快照。步骤见[原生订阅运维](native_gettok_subscriptions.md)中的套餐替换说明：关闭结账，同时修改两个文件，重启两个服务。值不在 0 到 2^53-1 之间时两个服务都拒绝启动。
4. 升级顺序：带 `planRank` 的目录（包括 Paddle 285500 生产示例，其排序为 10 到 50）只用于本版本的 GetTok 和支付宿主。先部署两个服务的新版本，再换上带 `planRank` 的目录，或在同一次关闭结账的切换中一起更换。旧版 GetTok 读取目录时拒绝未知字段，带 `planRank` 的原生目录会使其无法启动；旧版 GetTok 也不会把 `planRank` 发给支付宿主，宿主目录带排序时新结账会被拒绝。
5. 回退 GetTok：先关闭结账，并等所有已有 SDK 意图、仍处于待支付或结果未知的原生订单结束（已支付或已拒绝），再从两个目录删除 `planRank`，然后回退。原因：目录带排序期间创建的订单在支付宿主中保存了带 `planRank` 的报价快照，旧版 GetTok 读取订单时会丢掉该字段，重试结账时宿主因快照不一致返回 `catalog_mismatch`，GetTok 会把订单标为已拒绝，而 Paddle 结账可能已经打开甚至已付款。若无法等到这些订单结束，回退后逐个在 Paddle 中核对它们的交易，已付款的订单按人工补发处理。
6. 回退支付宿主：可以回退到 SDK 0.7.0，前提是 `/v1/subscriptions/change-plan` 从未被调用过（`planChanges` 未打开时即是如此）：只有该路由会写入 `plan_change` 操作、绑定上的套餐变更记录和 `plan_change` 完成事实，0.7 不认识这些数据。在 Paddle 后台手动改套餐产生的 `subscription_update` 交易没有对应记录，SDK 将其持有，不会写成 `plan_change` 完成事实。路由被调用过后，不支持回退到 0.7，只能向前修复：SDK 0.8 迁移指南明确要求接受过套餐变更的存储不要回滚。不要用升级前的支付数据库备份恢复，它会丢失升级后的全部购买、续费和回调记录，而且不能撤销 Paddle 中已经生效的套餐变更。确实必须恢复时，按[支付宿主说明](../../integrations/payments-host/README.md#independent-restore)中的独立恢复流程操作，并逐个核对 Paddle 中订阅的当前价格与支付宿主记录。

### 未发布：原生订阅额度用尽的拒绝码

1. 原生密钥在 `POST /v1/chat/completions` 上额度用尽时仍返回 402 与 `insufficient_quota`，但 `error.code` 由 `USAGE_LIMIT_EXCEEDED` 改为 `native_subscription_allowance_exhausted`，并新增 `error.gettok` 对象与 `X-GetTok-Error-Code` 响应头，格式见[原生订阅运维](native_gettok_subscriptions.md#native_allowance_refusal)。按旧代码统计或告警的看板需同时匹配新代码；Ops 错误分类已把新代码视为本地订阅限额。
2. 拒绝响应会重复套餐名称和 `native_client.origin`。启用 `native_payments` 且 `checkout_enabled: true` 时，若可售套餐的 `terms.planName` 含有 OpenCode 会自动重试或视为上下文超长的文字（如 `500`、`rate limit`、`overloaded`、`too many tokens`），服务停止启动并给出套餐 ID；`native_client.origin` 含此类文字（如端口 `5000`）时只记录警告。升级前核对 `catalog_file` 中的套餐名称。
3. 普通（非原生）订阅的 429 `USAGE_LIMIT_EXCEEDED` 响应不变。该变更不修改数据库结构，回退二进制即可恢复旧响应。

### 迁移 337：原生月付套餐中途变更

- 变更要点：
  - `337_gettok_native_plan_changes.sql`：
    - `gettok_native_management_requests` 允许新类型 `change_plan`，新增可空列 `target_catalog`（发送给支付宿主之前保存的目标套餐目录快照）、`billing`（支付宿主选择的 `prorated_now` 或 `next_renewal`）和 `confirmed_at`（付款证据确认该变更的时间，只能出现在已成功的 `change_plan` 请求上），以及默认 0 的 `dispatches`（该请求发送给支付宿主的次数）。
    - `gettok_native_purchases` 新增可空列 `plan_catalog`（升级授予后，或按降级后的套餐续费后，当前付费的套餐）、`pending_catalog`、`pending_effective_at` 和 `pending_request_key`（生命周期观察已确认、在下次续费生效的降级及安排它的请求）。
    - 新表 `gettok_native_plan_changes`：每笔已授予的升级收费一行，`(financial_scope, transaction_ref)` 唯一，`(purchase_id, request_key)` 也唯一，所以一个 `change_plan` 请求最多资助一笔收费；额外额度由检查约束按两个套餐快照和比例重新计算。`minor_units` 保存该交易实收的含税合计（与 `gettok_native_paid_cycles.minor_units` 相同），其订单只记录按比例计算的套餐价格；`operation_id` 保存该收费的 SDK 套餐变更操作，用于与支付宿主对账；`withdrawn_limit_usd` 保存撤回后留下的月度额度。
    - 替换 `gettok_guard_native_paid_grant()`：保留迁移 334 的结束时间例外，新增两个例外。只有事务级标记 `gettok.native_plan_change` 指向同一事务写入的套餐变更行、且授权仍是该行的来源套餐和来源条款时，才允许把月度额度精确提高该行的额外额度并切换套餐、条款和日、周限额，因此同一行只能生效一次；或在同一事务记录撤回时，把月度额度精确降低仍未使用的额外额度、降到该行记录的 `withdrawn_limit_usd`，同样只能生效一次。其他修改仍然失败。
    - 文件编号与上游 `337_group_claude_code_allowed_clients.sql` 相同。迁移执行器按完整文件名记录 `schema_migrations` 并按文件名排序执行，两个文件是两条独立记录（`check_fork.py` 允许同一编号前缀）；`337_gettok_*` 排在 `337_group_*` 之前，两者修改的对象互不相关，所以合并上游时无需改名。
    - `ALTER TABLE` 对 `gettok_native_management_requests` 和 `gettok_native_purchases` 加排他锁并校验新约束，本迁移没有设置 `lock_timeout`。两张表都很小，校验很快，但如果有长事务持有这两张表的锁，迁移会一直等待，其间结账、管理请求和付款证据的读写都会排队。请在流量低时部署，并确认没有长时间运行的事务（`pg_stat_activity`）。
  - 新配置 `native_payments.plan_changes`，默认 `false`。关闭时 `POST /api/v1/subscriptions/native/change-plan` 与结账关闭时一样返回 503，`GET /api/v1/subscriptions/native/offers` 返回 `planChanges: false`，GetTok 不调用支付宿主的套餐变更路由，`plan_change` 完成事实继续被持有。付款人能发起套餐变更还需要 `checkout_enabled: true` 和支付宿主的 `planChanges: true`。
  - 打开 `plan_changes` 时，GetTok 为升级收费授予额度。`plan_change` 完成事实必须对应本购买的一个 `change_plan` 请求：未被拒绝、未按 `next_renewal` 计费、尚未资助其他收费，目标套餐与请求保存的快照一致（宿主响应丢失、请求仍为 `unknown` 或 `pending` 时也算）；来源套餐必须是当前付费的套餐。收费行和抵扣行必须等于两个套餐的目录价格乘以 Paddle 报告的比例，每行在税前小计或含税金额上最多相差 1 个最小货币单位，不允许折扣，合计为正。不匹配时分别以 `plan_change_unrecorded`、`plan_change_amount_mismatch` 持有；按比例区间不在当前付费周期结束时结束，或下一周期已经授予时，以 `plan_change_period_mismatch` 持有。同一笔交易不能既支付付费周期又支付升级收费：任一方向的重复都以 `paid_cycle_conflict` 持有，并冻结该交易先资助的授权。已保存的请求重试时，支付宿主返回 `unsupported`（例如宿主或 Paddle 的套餐变更在其间被关闭）或 SDK 返回 `unavailable` 并不说明第一次调用是否已发出，所以请求保持 `unknown`，其收费仍可授予；对新的请求键，这两种应答仍是最终的 `unavailable`。每次调用支付宿主之前先在请求上计数：同一请求最多发送 8 次（含第一次），只在保存后 72 小时内发送，购买变为 `unavailable`（已安排取消、被冻结或没有付费周期）后不再发送；这些情况下直接返回已保存的结果。计数不改变请求的状态和最后应答时间。
  - 授予在收据事务中、付款人和购买的锁之下完成：为按比例计算的套餐价格创建已完成订单（收费行减去抵扣行，各取与目录价格吻合的税前小计或含税金额，因此与付费周期订单记录套餐价格一样，不含另外加收的税），写入套餐变更行，把当前授权的月度额度提高 `floor((目标额度 - 来源额度) × 比例, 8 位小数)`，把套餐、条款和日、周限额切换为目标，已用额度、结束时间和付费周期不变；购买的 `plan_catalog` 设为目标，之后的续费按该套餐核对价格并授予。同一交易重复投递或新修订不再改变额度。
  - 升级交易被退款或拒付时，撤回仍未使用的额外额度（月度额度不低于向上取整到 8 位小数的已用额度），并像其他退款交易一样冻结该授权待人工审核；部分退款也撤回全部未使用的额外额度。已批准的 `proration` 抵扣（Paddle 为旧套餐未使用部分记在支付旧套餐的交易上）只有在能对应一笔已授予且未撤回的升级时才不视为不利证据：被抵扣的交易必须支付了该升级的来源套餐（本期付费周期，或同一授权上更早的升级），抵扣合计不超过来源价格乘以比例、按本期实付税额放大后再加 1 个最小货币单位。先于升级收费到达的抵扣以 `plan_change_credit_awaiting_upgrade` 持有，不冻结授权，前提是：回执带本购买的请求键且没有标志，只含本交易已批准、仅有 `proration` 分配的抵扣；该交易在当前未过期、之后没有新周期的本期支付了当前付费的套餐（本期付费周期且其套餐仍是当前付费套餐，或升级到该套餐的已授予且未撤回的升级收费；支付了已被更早升级替换的套餐的交易不等待，因为待收费的升级只能从当前付费套餐开始）；抵扣不超过该套餐全价按本期实付税额放大后加 1 个最小货币单位；购买有一个支付宿主已接受为立即升级（`succeeded` 且 `prorated_now`）或对升级仍为 `pending`（目标排序高于当前付费套餐；任一方没有排序时目标更贵）、尚未资助收费、且创建不到 72 小时的 `change_plan` 请求（仍为 `pending` 的降级不会产生抵扣；宿主响应丢失的 `unknown` 请求不算，因为无法证明它已到达 Paddle）；该抵扣的首次回执不到 72 小时。两个期限都固定：请求的 `created_at` 不会因重试而改变，首次回执时间也不变，付款人无法通过反复重试延长等待。升级收费的回执会重放它，并按上面的上限核对；任一期限过后，重放把它作为 `adverse_evidence` 持有并冻结授权。启用原生支付时，新的后台任务每 5 分钟重放首次回执已超过 72 小时的此类回执，所以即使之后没有该购买的其他回执，冻结也会在期限后几分钟内发生；每次最多 32 条，按最近一次尝试的时间从早到晚；某条重放失败不影响其他回执，并记为刚刚尝试，下次运行排在其他回执之后重试，所以持续失败的回执不会占满每次运行而阻止较新的抵扣到期。该任务不论 `plan_changes` 是否打开都运行：关闭 `plan_changes` 后，已在等待的抵扣在期限前不被普通重放处理，期限后照常作为 `adverse_evidence` 持有并冻结授权，即使对应的升级收费已经到达（关闭时它以 `paid_profile_mismatch` 持有，不再释放抵扣），所以回退时先等这些抵扣结束再关闭（见下面的回退步骤）；关闭期间新到达、无法对应已授予升级的抵扣立即视为不利证据。已被升级收费释放的抵扣出现新修订时，只能等待另一个尚未资助收费的请求，且不超过该请求自己的 72 小时。其他调整仍按不利证据持有并冻结授权。没有使用可重试的 503：SDK 对一次投递最多重试 8 次、约一小时后即隔离，短于 Paddle 投递升级收费所需的时间。
  - 降级和取消降级只在 Paddle 中替换价格（`do_not_bill`），宿主返回成功不证明 Paddle 之后持有哪个价格，因此 GetTok 不据此安排任何变更。打开 `plan_changes` 时，只有订阅生命周期观察才安排降级：SDK 绑定的 `planChanges` 中最后一条已确认（带 `confirmedVersion`）且按 `next_renewal` 计费的变更，其周期结束时间必须等于当前付费周期的结束时间。目标是当前付费的套餐时清除待生效套餐（取消降级）；目标是某个未被拒绝的请求所保存的套餐时，把该快照设为待生效套餐，生效时间为当前周期结束。被确认的请求记录 `confirmed_at`，宿主响应丢失时同时改为成功。最后一条已确认变更在其他订阅流上或周期结束时间无法读取时，该观察以 `subscription_plan_change_invalid` 持有待人工处理，不安排任何变更，但其状态、取消时间和版本照常生效：之后的每个观察都会重复这一条目，若整体持有，逾期或已取消的订阅会一直显示为有效。两个后果都偏向安全：逾期或取消照常生效，该购买不能再发起套餐变更；降级没有被安排或取消，所以按该条目确认的价格续费时以 `plan_change_unconfirmed`（取消降级时为 `plan_change_pending_mismatch`）持有，不授予新周期，直到人工处理。
  - 续费按一个套餐核对：从 `pending_effective_at` 开始、按待生效套餐收费的续费，按该套餐的额度、限额、条款和套餐 ID 授予，并在同一事务中把它设为当前付费的套餐、清除待生效列；有待生效降级时按当前套餐收费、且不早于生效时间的续费以 `plan_change_pending_mismatch` 持有；按某个请求目标价格收费、但该变更尚未被升级收费或生命周期观察确认的续费以 `plan_change_unconfirmed` 持有；按待生效套餐收费、但早于 `pending_effective_at` 开始的续费以 `plan_change_period_mismatch` 持有，需人工处理，因为之后的证据不会改变该时间；晚于该时间开始的续费以 `plan_change_unconfirmed` 持有，等待生效时间处的续费先被授予。其他价格以 `plan_change_unrecorded_price` 持有，需人工处理。第二笔升级收费先于第一笔到达、且其来源套餐是第一笔尚未授予的升级目标时，以 `plan_change_awaiting_source` 持有。`plan_change_unconfirmed`、`plan_change_pending_mismatch`、`plan_change_awaiting_source` 和 `plan_change_credit_awaiting_upgrade` 像 `awaiting_initial_cycle` 一样，在同一购买的下一个已应用或已观察回执之后重放，每次重放都从头核对。除抵扣外，这些重放没有期限：等不到相应证据的回执一直持有，并在该购买之后的每个回执后再次重放；每次最多重放 32 条、从最早的开始，某条失败不影响其他，但同一购买有超过 32 条永远无法解决的此类回执时，较新的回执要等人工处理旧回执后才会重放。每条都需要 Paddle 侧的异常（例如在 Paddle 后台手动改套餐或通知丢失），实际中不应出现。降级后续费被退款或拒付时按普通续费处理：冻结该续费资助的授权并保留已用额度，较低的套餐仍是当前付费的套餐。
  - 任何未被拒绝、尚未确认的 `change_plan` 请求（包括结果为 `unknown` 或 `pending` 的请求）存在时，新的请求键以 `change_pending` 拒绝，`GET /api/v1/subscriptions/native/current` 的 `planChangeBlocked` 也返回 `change_pending`；同一请求键的重试不受影响。该限制在请求最后一次应答后 72 小时结束：Paddle 正式环境的通知最多在约两天内重试 60 次，第三天留给支付宿主自身的投递。购买不再处于 `active`（例如已安排取消）或没有付费周期时，新请求以 `unavailable` 拒绝，`planChangeBlocked` 也返回 `unavailable`。
  - 购买快照不带 `planRank`、目录后来才加上排序的旧购买：取消降级时，SDK 确认的目标是带排序的目录套餐，与购买快照不完全相同，GetTok 会把它作为待生效套餐，而不是清除待生效套餐。续费按该套餐收费并授予，金额正确；在续费之前，用户中心把同一套餐显示为已计划，升级需等到续费之后。
  - 生产中打开 `plan_changes` 之前，需在 Paddle 沙盒中实际完成一次升级、一次降级及其续费和一次取消降级，并确认确认降级的生命周期观察确实到达；同时核对 Paddle 为升级记录的 `proration` 抵扣：它记在哪笔交易上、分配类型，以及能否先于升级收费到达。关闭 `plan_changes` 后，尚未授予的升级收费以及按其他价格收费的续费以 `paid_profile_mismatch` 持有，生命周期观察不再安排降级，重新打开不会自动重放关闭期间持有的回执；关闭前已在等待升级收费的抵扣仍由后台任务在首次回执 72 小时后冻结，即使对应的升级收费随后到达。
  - 已有行保持 `NULL`，新表为空；无数据迁移，无需停机。
- 回退：
  1. 先只关闭支付宿主的 `planChanges`，本版本的 `plan_changes` 暂时保持 `true`。此后付款人不能再发起套餐变更（新的请求以 `unavailable` 拒绝），已被 Paddle 接受的升级收费仍照常授予，并释放等待它的抵扣。
  2. 用下列查询统计本版本写入的数据：

     ```sql
     SELECT (SELECT count(*) FROM gettok_native_management_requests WHERE kind = 'change_plan' AND state <> 'rejected') AS requests,
            (SELECT count(*) FROM gettok_native_purchases WHERE plan_catalog IS NOT NULL OR pending_catalog IS NOT NULL) AS purchases,
            (SELECT count(*) FROM gettok_native_plan_changes) AS amendments,
            (SELECT count(*) FROM gettok_native_payment_receipts WHERE disposition = 'held' AND reason = 'plan_change_credit_awaiting_upgrade') AS credit_waits;
     ```

     `credit_waits` 不为 0 时，仍有抵扣在等待升级收费：旧版本既不重放也不冻结它们，抵扣会一直不受约束。保持本版本运行、`plan_changes` 仍为 `true`，直到该项为 0：对应的升级收费到达时被授予并释放抵扣，否则后台任务在抵扣首次回执 72 小时后把它作为不利证据持有。关闭支付宿主的 `planChanges` 后最晚约 144 小时（最后一个请求的 72 小时窗口，加上抵扣自身的 72 小时）该项为 0；超过后仍不为 0，说明有回执重放失败，查看日志 `native plan change credit sweep failed`。不要提前关闭 `plan_changes`：关闭后升级收费以 `paid_profile_mismatch` 持有，不再释放等待它的抵扣，期限后该抵扣被当作不利证据，冻结付款人已正常付款的授权。
  3. `credit_waits` 为 0 后，把本版本的 `plan_changes` 设为 `false` 并重启，再运行一次上面的查询；关闭后新到达的抵扣立即作为不利证据持有，不再等待，所以该项保持为 0。四项都为 0 时可以直接部署旧版本：旧版本不读取新列，新守卫函数在没有标记时与迁移 334 相同。`requests` 中的请求可能已在 Paddle 中生效，逐个在 Paddle 核对订阅的当前价格。`purchases` 或 `amendments` 不为 0，或核对发现价格已变化时，不支持回退，只能向前修复：这些订阅在 Paddle 中已使用新价格，旧版本按购买时的套餐核对续费，会持有它们之后的每次续费。
  4. 如需同时恢复表结构，前提是上面四项都为 0。删除新表后必须恢复迁移 334 的守卫函数，否则新函数引用已删除的表，所有原生付费授权的更新都会失败。在 `backend` 目录用 psql 执行：

     ```sql
     BEGIN;
     DROP TABLE gettok_native_plan_changes;
     ALTER TABLE gettok_native_purchases DROP COLUMN pending_request_key, DROP COLUMN pending_effective_at,
         DROP COLUMN pending_catalog, DROP COLUMN plan_catalog;
     DELETE FROM gettok_native_management_requests WHERE kind = 'change_plan';
     ALTER TABLE gettok_native_management_requests DROP COLUMN dispatches, DROP COLUMN confirmed_at, DROP COLUMN billing, DROP COLUMN target_catalog,
         DROP CONSTRAINT gettok_native_management_requests_kind_check,
         ADD CONSTRAINT gettok_native_management_requests_kind_check CHECK (kind IN ('cancel','payment_update'));
     \i migrations/334_gettok_native_early_renewal.sql
     DELETE FROM schema_migrations WHERE filename = '337_gettok_native_plan_changes.sql';
     COMMIT;
     ```

### 迁移 336：原生一次性周期提前付费

- 变更要点：
  - `336_gettok_native_advance_renewal.sql` 新增可空列 `gettok_native_purchases.renews_purchase_id`。在付款人当前一次性周期的最后七天内购买的一次性购买记录它续费的购买，其付费周期从当前周期结束时开始，日历月从该续费链的第一个周期起算。
  - 唯一索引保证每个购买最多只有一个进行中的后继；「每个付款人只有一个进行中购买」的索引改为只覆盖不续费其他购买的购买。
  - 已有行保持 `NULL`；无数据迁移，无需停机。
- 回退：
  1. 在本版本上把 `native_payments` 的 `checkout_enabled` 设为 `false` 并重启。付款人不能再发起新的提前付费，收款证据的保管和恢复照常运行。
  2. 处理还没付款的后继。旧版本把它当作普通的进行中购买：面板继续显示它的转账信息，周期从收款时间开始计算。前一周期还在进行时，这笔付款与前一周期重叠，收款凭证被持有（`overlapping_paid_period`），后继仍停在等待付款，付款人得不到付费周期，只能退款。前一周期结束后才到账的付款从收款时间开始发放周期。下列查询列出这些后继：

     ```sql
     SELECT p.id, p.user_id, p.renews_purchase_id, p.state, p.created_at FROM gettok_native_purchases p
     WHERE p.renews_purchase_id IS NOT NULL AND p.state IN ('pending', 'unknown', 'held')
       AND NOT EXISTS (SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id = p.id)
     ORDER BY p.created_at;
     ```

     在提供商后台确认没有收到款项后，用本版本构建的 `backend/cmd/native-payments-release` 逐个释放。收到了款项的后继先与付款人结清再释放，`held` 状态的后继通常属于这种情况。已记录 `checkout_transaction_ref` 的 `pending` 或 `unknown` 后继也可以等提供商报告付款过期，本版本会把没有收到款项的后继自动标记为 `expired`。没有该列的 `unknown` 后继（结账响应丢失）收不到过期证据，也不会被刷新，必须释放。
  3. 上述查询没有结果后，停止本版本并部署旧版本。旧版本不提供提前付费，并拒绝付款人的第二个进行中购买。
  4. 再恢复表结构。旧索引只允许每个付款人有一个进行中购买。下面事务的第一条语句先把周期已结束、没有退款冻结或待审核收款凭证的一次性购买标记为 `expired`，与新版本在付款人下次购买时的处理相同，所以预检排除这些购买。下列查询必须没有结果：

     ```sql
     SELECT p.user_id FROM gettok_native_purchases p
     WHERE p.state NOT IN ('canceled', 'rejected', 'expired')
     AND (p.state = 'active' AND p.offer->>'profile' = 'one_time'
       AND EXISTS (SELECT 1 FROM gettok_native_paid_cycles c JOIN user_subscriptions g ON g.id = c.grant_id
         WHERE c.purchase_id = p.id AND c.provider_subscription_ref IS NULL AND c.ends_at <= clock_timestamp()
         AND g.native_paid_cycle_id = c.id AND g.expires_at = c.ends_at AND g.refund_hold_operation_id IS NULL)
       AND NOT EXISTS (SELECT 1 FROM gettok_native_payment_receipts r
         WHERE r.financial_scope = p.financial_scope AND r.purchase_key = p.request_key AND r.disposition = 'held')) IS NOT TRUE
     GROUP BY p.user_id HAVING count(*) > 1;
     ```

     列出的付款人通常有一个正在运行的周期和它已付款的后继，前一周期结束后就不再列出。前一购买处于 `held` 状态（例如超出成本上限后被冻结），或前一周期带退款冻结或待审核收款凭证时，它不会被自动标记为 `expired`，该付款人会一直被列出；`native-payments-release` 也不释放已付款的购买。这种情况先由运维结清冻结的收款或审核原因，再用 SQL 把已结束的前一购买设为 `expired`，在此之前不能恢复表结构。付费周期和授权保持原有区间，只删除购买之间的关联。如果付款人仍有两个进行中购买，创建索引会失败，整个事务回滚。删除该列时，使用它的两个索引一并删除：

     ```sql
     BEGIN;
     UPDATE gettok_native_purchases p SET state = 'expired', updated_at = clock_timestamp()
     WHERE p.state = 'active' AND p.offer->>'profile' = 'one_time'
     AND EXISTS (SELECT 1 FROM gettok_native_paid_cycles c JOIN user_subscriptions g ON g.id = c.grant_id
       WHERE c.purchase_id = p.id AND c.provider_subscription_ref IS NULL AND c.ends_at <= clock_timestamp()
       AND g.native_paid_cycle_id = c.id AND g.expires_at = c.ends_at AND g.refund_hold_operation_id IS NULL)
     AND NOT EXISTS (SELECT 1 FROM gettok_native_payment_receipts r
       WHERE r.financial_scope = p.financial_scope AND r.purchase_key = p.request_key AND r.disposition = 'held');
     ALTER TABLE gettok_native_purchases DROP COLUMN renews_purchase_id;
     CREATE UNIQUE INDEX gettok_native_purchases_one_recurring_payer
         ON gettok_native_purchases(user_id) WHERE state NOT IN ('canceled','rejected','expired');
     DELETE FROM schema_migrations WHERE filename = '336_gettok_native_advance_renewal.sql';
     COMMIT;
     ```

### 迁移 335：原生加密货币结账记录提供商交易

- 变更要点：
  - `335_gettok_native_checkout_transaction.sql` 新增可空列 `gettok_native_purchases.checkout_transaction_ref`，并在每个财务范围内对其建立唯一索引。NOWPayments 结账会保存它创建的支付，因此没有完成事实的不利证据（过期、失败或少付）也能找到对应的一次性购买：
    - 未收到任何款项就过期：购买变为 `expired`，付款人可以重新购买。
    - 其他情况：购买变为 `held`，由运维人员核对后用 `backend/cmd/native-payments-release` 释放。
  - 该关联只用于持有和释放，从不授予付费周期。
  - 已有行保持 `NULL`；无数据迁移，无需停机。升级前已结账的购买保持旧行为：其不利证据被持有，购买状态不变；只有付款人恢复购买、结账重新保存了该交易时，才按下一条处理。
  - 结账响应丢失、报价在付款人恢复购买前已经过期时，不带购买键的过期证据先被持有；付款人恢复购买、结账保存交易时，系统按同样规则处理这些已持有的证据（未收到款项则释放，否则持有）。
- 升级后检查：升级前结账、没有 `checkout_transaction_ref` 的一次性购买如果被付款人放弃，会一直占用付款人的购买名额，直到人工释放。下列查询列出超过两天仍未付款的此类购买，因此要在升级两天以后执行；升级后立即执行会漏掉升级前两天内创建的购买。结账响应丢失、付款人一直没有恢复的购买在升级后同样没有该列，所以建议把它保留为定期检查。在提供商后台确认没有收到款项后，逐个用 `native-payments-release` 释放：

  ```sql
  SELECT p.id, p.user_id, p.state, p.created_at FROM gettok_native_purchases p
  WHERE p.offer->>'profile' = 'one_time' AND p.checkout_transaction_ref IS NULL
    AND p.state IN ('pending', 'unknown', 'held') AND p.created_at < NOW() - INTERVAL '2 days'
    AND NOT EXISTS (SELECT 1 FROM gettok_native_paid_cycles c WHERE c.purchase_id = p.id)
  ORDER BY p.created_at;
  ```

- 回退：
  1. 旧版本不读取该列，因此先部署旧版本。本版本标记为过期或由运维释放的购买保持 `expired`，旧版本同样视为已结束。旧版本的不利证据检查不认识本版本的 `adverse_unfunded` 原因，但已释放的购买保持 `expired`，所以之后对该交易的完成事实在旧版本中仍以 `late_one_time_payment` 被持有，不会授予付费周期。支付宿主（`integrations/payments-host`）保留本版本：它的 SDK 会把 `unfunded_terminal` 标志写入 SDK 存储，升级前的 SDK 不认识该值，处理过不利输入后不能再用旧 SDK 读取这些数据（见 Payments SDK 0.6 迁移指南的回退说明）。旧 GetTok 把带 `pending_adverse` 的消息视为不利证据，并且只从不带任何标志的消息授予周期；`unfunded_terminal` 总是与 `pending_adverse` 同时出现，所以带该标志的消息被持有，不会授予付费周期。如果必须同时回退支付宿主，按通用规则恢复升级前的支付数据库备份。
  2. 如需同时回退表结构，删除该列（其索引随之删除）：

     ```sql
     BEGIN;
     ALTER TABLE gettok_native_purchases DROP COLUMN checkout_transaction_ref;
     DELETE FROM schema_migrations WHERE filename = '335_gettok_native_checkout_transaction.sql';
     COMMIT;
     ```

### 未发布：支付宿主的 NOWPayments 收款策略默认值

1. 支付宿主配置启用 `manual` 块（NOWPayments 沙盒范围）时，`feePaidByUser` 不再必填，省略时默认 `true`：NOWPayments 手续费加在付款人应付金额之上，商户到账约为套餐价格。显式写 `false` 表示手续费从到账金额中扣除。已有配置中写明的值保持不变。
2. `underpaymentToleranceBps` 可以省略，默认 `100`，即付款人少付不超过报价加密货币金额的 1% 时仍算付清并标记复核；上限 `500`，超过时宿主启动失败。需要精确收款时显式写 `0`。依据与运维后果见[收款策略](native_gettok_subscriptions.md#native_collection_policy)。
   - 注意：旧版本没有该字段，SDK 按精确金额收款。没有写该字段的现有 `manual` 配置升级后会从精确收款变为 1% 容差，少付不超过 1% 的付款会授予付费周期并标记复核。要保持升级前的行为，升级前在配置中显式写 `0`。
3. 两个字段写成其他类型（包括 `null`）时宿主拒绝启动，错误为「Invalid manual payment fee or collection policy」。只影响配置了 `manual` 块的宿主；Paddle 范围不受影响。容差属于收款凭证的判定策略，修改它时不要有正在等待付款的一次性购买。
4. 该变更不修改数据库结构。

### 未发布：原生订阅新结账校验模型输出上限

1. 启用 `native_payments` 且 `checkout_enabled: true` 时，服务在模型目录加载后检查每个可售套餐：`terms.models` 中任一模型在模型目录中没有已知输出上限（未收录或目录未能加载），或 `terms.maxOutputTokens` 超过该模型的输出上限，服务即停止启动，错误中给出套餐 ID、模型与上限。升级前用目标版本核对 `catalog_file` 中的每个套餐。
2. 修复时发布新的套餐版本，把 `maxOutputTokens` 降到模型输出上限以内（例如 `gpt-4o-mini` 为 16384），并按[原生订阅运维](native_gettok_subscriptions.md)中的替换步骤同步更新支付宿主的 `offers`；也可以先把 `checkout_enabled` 设为 false 再启动。关闭新结账时不做该检查，已有订单、付款凭证与续费仍按购买时保存的条款处理。
3. 该变更不修改数据库结构，回退二进制即可撤销该检查。

### 未发布：Paddle 月付按税前价格核对套餐价，支付宿主固定 Payments SDK 0.7.0

1. 支付宿主固定 Payments SDK `0.7.0`（发布 `v0.7.0`，提交 `b6eb7318fe9ea9dae87384a63fc715dcba68cc2b`）。由该提交源码构建的三个公开包与发布附件逐字节一致（见发布的 `SHA256SUMS`），也与 npm 上已发布包的完整性校验值一致；私有 NOWPayments 包由同一提交构建。解码器 `paddle-supported-profile/4` 为每行报告税额拆分（`breakdown`：`subtotal`、`discount`、`tax`）。NOWPayments 行为变化：读取结果带有 `payin_hash` 的过期付款不再标记为未到账，GetTok 将其作为 `adverse_evidence` 持有，等待人工核对。0.6 与 0.7 的其他变更见 SDK 变更日志和迁移指南；SDK 不修改数据库结构。
2. 带拆分的 Paddle 证据按税前价格核对：价外税时 `subtotal` 等于套餐价，价内税时实付总额等于套餐价。存在任何折扣、`subtotal` 与 `tax` 之和不等于实付总额，或 `subtotal` 与实付总额都不等于套餐价时继续持有（`paid_profile_mismatch`）。付费周期仍记录实付总额，额度只来自套餐条款，税额不会增加额度。被固定的 Paddle 价格必须以美元收取套餐价，且 `unit_price_overrides` 中没有美元覆盖。
3. 只有 `paddle-supported-profile/1` 到 `/3` 的证据可以没有拆分，并继续按实付总额精确等于套餐价核对。这是永久规则，`nativeSplitlessPaddleDecoders` 不计划删除：SDK 不修改已保存的完成记录，升级前由旧 SDK 记录的交易在之后的每个修订（发件箱、API 恢复、续费、定期补扫）中仍带旧解码器且没有拆分。其中价外税付款继续持有，不会自动重放，需由运维退款（必要时同时取消订阅）。其他解码器缺少拆分时以单独的原因 `paid_split_missing` 持有（例如解码器 `/4` 无法读取 Paddle 的行金额时会省略拆分）。这种持有的价格未经核对，可能是真实的少付或折扣；它也是永久的，因为已保存的完成记录不会改变，之后的修订也不会带拆分。运维需在 Paddle 中核对该交易行的 `totals`（`subtotal`、`discount`、`tax`、`total`），与上面的旧解码器价外税付款一样人工处理或退款。
4. 升级顺序：
   1. 先把支付宿主升级到 SDK 0.7.0。旧版 GetTok 忽略 `breakdown`，仍按实付总额精确核对，行为与升级前相同；此后新记录的完成由解码器 `/4` 记录，能读取 Paddle 行金额时带拆分。
   2. 再部署 GetTok。顺序相反时，支付宿主升级前新记录的价外税付款会永久带旧解码器，只能退款。
   3. 部署 GetTok 后，为两次部署之间的区间准入一次事件扫描（定期补扫只与最近的窗口重叠，不会回到更早的区间）：调用 `reconcile(scanId,epoch,query)`，`query` 为 `{"kind":"events","eventType":"transaction.completed","from":"<支付宿主升级时间>","to":"<GetTok 部署时间>","perPage":100,"purpose":"retention_sweep","queryVersion":"paddle-events/1"}`，`scanId` 与 `epoch` 使用新的值，不得与定期补扫的 `catch-up-<事件类型>-<to>` 和 `periodic-catch-up-v2` 相同。该区间内因价外税以 `paid_profile_mismatch` 持有的交易会收到新修订，并按新规则只授予一次额度。下列查询列出该区间内仍没有付费周期的持有交易；扫描前为候选列表，扫描后剩下的是真实的价格不符或其他原因的持有（列表也可能包含 NOWPayments 一次性付款），需逐笔核对：

      ```sql
      SELECT r.aggregate_id, MAX(r.revision) AS last_revision
      FROM gettok_native_payment_receipts r
      WHERE r.aggregate_type = 'transaction' AND r.reason = 'paid_profile_mismatch'
        AND r.created_at >= '<支付宿主升级时间>' AND r.created_at < '<GetTok 部署时间>'
        AND NOT EXISTS (SELECT 1 FROM gettok_native_paid_cycles c
                        WHERE c.financial_scope = r.financial_scope AND c.transaction_ref = r.aggregate_id)
      GROUP BY r.aggregate_id;
      ```

5. 该变更不修改数据库结构。回退 GetTok 二进制即恢复按实付总额精确核对（价外税付款再次以 `paid_profile_mismatch` 持有，已保存的 `paid_split_missing` 回执保持持有）；支付宿主回退到旧 SDK 时按 SDK 0.7 迁移指南的回退说明处理，已保存的拆分无需数据变更。

### 迁移 334：原生订阅提前续费结束当前付费授权

- 变更要点：
  - `334_gettok_native_early_renewal.sql` 替换 `gettok_guard_native_paid_grant()`。原生付费授权的条款仍不可修改，唯一例外是授权结束时间：只有证据事务把事务级标记 `gettok.native_grant_end_cycle` 设为该授权自身的付费周期，且新的结束时间仍在该周期之内时才允许修改。
    - 提前结束：同一购买、同一提供商订阅的后继付费周期必须已经保存，恰好从新的结束时间开始，并在旧结束时间之后结束。代码看不到 Paddle 的 `proration_billing_mode`：同一购买与订阅、在当前未持有授权内开始并在其后结束的全价续费都会被接受。经过验证的运维操作只有以 `do_not_bill` 提前账单日；其他按比例计费模式预计（未验证）会带来单独的扣款或抵扣，并进入持有。
    - 延后结束：后继续费被退款、争议或冲突持有时，前一授权恢复到其付费周期的结束时间，但不得与付款人其他可用原生授权重叠。
    - 其他任何修改，或没有该标记的修改，仍然失败。
  - 修改结束时间时同步 `status`：结束时间已到的 `active` / `pending` 授权立即变为 `expired`；恢复后结束时间仍在未来、且已被定时过期任务标记为 `expired` 的授权重新变为 `active`，否则准入与资金切换会继续拒绝它。
  - 结算改为按不可变的付费周期（`gettok_native_paid_cycles`）而不是授权结束时间校验已接受请求的时间，因此提前续费生效前已经接受的请求仍可结算。
  - 无数据迁移，无需停机。
- 回退：
  1. 旧版本按授权结束时间校验已接受的请求，会把等待在已缩短授权上的请求持有。回退前下列查询必须没有结果：

     ```sql
     SELECT a.id FROM gettok_native_admissions a JOIN user_subscriptions s ON s.id = a.grant_id
     WHERE a.state IN ('accepted', 'held') AND a.accepted_at >= s.expires_at;
     ```

  2. 部署旧版本，并在同一事务中恢复旧守卫函数、删除迁移记录：

     ```sql
     BEGIN;
     CREATE OR REPLACE FUNCTION gettok_guard_native_paid_grant() RETURNS trigger LANGUAGE plpgsql AS $$
     BEGIN
         IF OLD.native_paid_cycle_id IS NOT NULL AND
            (NEW.native_paid_cycle_id IS DISTINCT FROM OLD.native_paid_cycle_id OR
             NEW.user_id IS DISTINCT FROM OLD.user_id OR NEW.plan_id IS DISTINCT FROM OLD.plan_id OR
             NEW.source_order_id IS DISTINCT FROM OLD.source_order_id OR
             NEW.starts_at IS DISTINCT FROM OLD.starts_at OR NEW.expires_at IS DISTINCT FROM OLD.expires_at OR
             NEW.funding_policy IS DISTINCT FROM OLD.funding_policy OR NEW.paid_terms IS DISTINCT FROM OLD.paid_terms OR
             NEW.monthly_limit_usd IS DISTINCT FROM OLD.monthly_limit_usd OR
             NEW.daily_limit_usd IS DISTINCT FROM OLD.daily_limit_usd OR
             NEW.weekly_limit_usd IS DISTINCT FROM OLD.weekly_limit_usd OR
             NEW.monthly_window_start IS DISTINCT FROM OLD.monthly_window_start) THEN
             RAISE EXCEPTION 'externally paid grant terms are immutable';
         END IF;
         RETURN NEW;
     END;
     $$;
     DELETE FROM schema_migrations WHERE filename = '334_gettok_native_early_renewal.sql';
     COMMIT;
     ```

  3. 已缩短的授权保留较短的结束时间，后继授权也保留。回退后后继被退款不会再自动恢复前一授权，需要人工恢复：先确认恢复后的结束时间不晚于前一授权付费周期的 `ends_at`，且不与付款人其他可用授权重叠，然后在 psql 中设置变量 `restored_end` 与 `predecessor_grant_id` 并执行下列语句。`ALTER TABLE` 的锁会阻塞该表其他写入直到事务结束，请立即提交：

     ```sql
     BEGIN;
     ALTER TABLE user_subscriptions DISABLE TRIGGER gettok_guard_native_paid_grant;
     UPDATE user_subscriptions
        SET expires_at = :'restored_end',
            status = CASE WHEN status = 'expired' AND :'restored_end'::timestamptz > NOW() THEN 'active' ELSE status END,
            updated_at = NOW()
      WHERE id = :predecessor_grant_id;
     ALTER TABLE user_subscriptions ENABLE TRIGGER gettok_guard_native_paid_grant;
     COMMIT;
     ```

### 未发布：插件调用方用量票据的签发范围

1. 按单实例规则整体切换前后端。新宿主要求 `usage.self` 票据包含签发时获准的用量范围；升级前签发的普通票据仍可用于其他既有能力，调用方用量查询需通过正常鉴权的插件 HTTP 请求取得新票据。插件新增权限不会扩大旧票据的范围。
2. 票据沿用原有有效期。移除插件当前权限会拒绝对应调用；恢复权限不会重置已有票据的到期时间。签发范围与当前能力检查同时生效，具体范围见[只读能力与字段范围](../architecture/plugin_system.md#read_capabilities)。
3. 旧宿主的严格解析器会拒绝带签发范围的新票据。回退到未验证签发范围的版本前，停用具有 `usage.self` 的插件；不能通过删除范围字段或接受无范围票据恢复该能力。该变更不修改数据库结构、插件 SDK 或金融操作的幂等键。

### 迁移 333：分组级 Anthropic 提示词缓存策略并移除全局与提供商 TTL 覆写

- 变更要点：
  - `333_group_anthropic_cache_policy.sql` 为 `groups` 新增 `anthropic_cache_breakpoint_policy`（`VARCHAR(24) NOT NULL DEFAULT 'passthrough'`，允许 `passthrough` / `converted_only` / `inject_if_missing` / `rewrite`）、`anthropic_cache_breakpoint_mode`（`VARCHAR(16) NOT NULL DEFAULT 'explicit'`，允许 `explicit` / `top_level`）与 `anthropic_cache_ttl_policy`（`VARCHAR(20) NOT NULL DEFAULT 'follow_request'`，允许 `follow_request` / `5m` / `1h`），并删除系统设置表中的 `enable_anthropic_cache_ttl_1h_injection`、`rewrite_message_cache_control`，同时清理 `providers.extra` 中的 `cache_ttl_override_enabled` 与 `cache_ttl_override_target`。
  - 网关移除响应侧与完成器侧的 5m/1h 计费分档覆写，新请求按上游实际返回的 5m/1h 缓存写入桶结算。`usage_logs.cache_ttl_overridden` 列保留用于只读展示历史记录，新请求固定为 `false`。
  - API Key 认证缓存快照版本提升至 `51`，升级后旧快照自动回源重建。
- 升级与回退：原有全局 `enable_anthropic_cache_ttl_1h_injection`、`rewrite_message_cache_control` 与提供商 `cache_ttl_override_*` 不会自动折算为分组策略。升级后所有分组默认 `passthrough` / `explicit` / `follow_request`，需按需在「分组编辑 -> 请求策略 -> Anthropic 特性策略」中配置（例如为 OpenAI Responses/Chat 转 Claude 启用 `converted_only`）。如需对强制 1h 写入按 5m 费率计费，请为对应分组关联的共享价格配置显式设置 `cache_write_1h_price`。若需撤销表结构或恢复已清理的旧配置键，按通用规则停止新版本并恢复升级前数据库备份。

### 迁移 330 与 331：价格配置 Ultrafast 倍率、移除 Flex 档位与分组级 Anthropic 策略

- 变更要点：
  - `330_pricing_ultrafast_replace_flex.sql` 移除 `pricing_config_model_pricing.flex_multiplier`（含历史检查约束）并新增正数可空列 `ultrafast_multiplier`。价格配置编辑页、默认价格查询与模型广场同步将 Flex 替换为 Ultrafast；OpenAI 网关拒绝客户端提交 `service_tier: "flex"`（返回 400），历史 `usage_logs` 中已记录的 `flex` 字符串仍可安全展示。
  - `331_group_anthropic_policy_remove_global_tier_policies.sql` 为 `groups` 新增 `anthropic_fast_policy`（`VARCHAR(20) NOT NULL DEFAULT 'filter'`，允许 `follow_request` / `force_fast` / `filter` / `block`）与 `anthropic_context_1m_policy`（`VARCHAR(20) NOT NULL DEFAULT 'pass'`，允许 `pass` / `filter` / `block`），并删除系统设置表中的全局 `openai_fast_policy_settings` 与 `beta_policy_settings` 记录。管理端移除全局 `/api/v1/admin/settings/beta-policy` 接口与设置页对应卡片，OpenAI 与 Anthropic 的加速/Beta 策略统一在「分组编辑 -> 请求策略」配置。
  - API Key 认证缓存快照版本提升至 `50`，升级后旧快照自动回源重建。
- 升级与回退：原有全局 `openai_fast_policy_settings` 与 `beta_policy_settings` 不会自动转换到各分组；升级后所有分组默认对 Anthropic Fast Mode 执行 `filter`、对 1M 上下文执行 `pass`，需按需在分组「请求策略」中调整。若需撤销表结构或恢复已删除的全局策略记录，按通用规则停止新版本并恢复升级前数据库备份。

### 迁移 329：分组 OpenAI 加速档位白名单与禁用动作

- 变更要点：`329_group_openai_fast_tiers.sql` 为 `groups` 新增 `openai_fast_allowed_tiers`（`JSONB NOT NULL DEFAULT '["priority"]'`，仅在首次创建列时为既有 `openai_fast_policy = 'force_ultrafast'` 的分组回填 `["priority","ultrafast"]`）与 `openai_fast_disallowed_action`（`VARCHAR(20) NOT NULL DEFAULT 'downgrade'`，含枚举检查约束）。新老分组默认仅开放 `priority`（Fast）并在命中 `ultrafast` 时自动降级为 `priority`，需要开放 `ultrafast` 的分组可在「请求策略 -> OpenAI Fast」中手动开启；API Key 认证缓存快照版本随本次结构扩展提升至 `49`，升级后旧快照自动回源重建。
- 升级与回退：新增列带默认值且为 `force_ultrafast` 分组自动补齐允许集合，升级无需额外停机操作；若需撤销表结构变更，按通用规则恢复升级前数据库备份。

### 迁移 327：DeepSeek 独立 OCR / TTS / ASR 端点与计费配置

- 变更要点：`327_deepseek_ocr_tts_asr_support.sql` 为 `pricing_configs` 新增 `deepseek_ocr_price_per_1k_pages`（默认继承目录 `$0.225/千页`）、`deepseek_tts_price_per_10k_chars`（默认继承目录 `$0.45/万字符`）与 `deepseek_asr_price_per_hour`（默认继承目录 `$0.116/小时`）三项可空单价列，并为存量活跃且 `upstream_protocols` 已包含 `deepseek_search` 或 `deepseek_fetch` 的 DeepSeek API Key 提供商回填 `deepseek_ocr`、`deepseek_tts` 与 `deepseek_asr`（仅开启文本协议的第三方兼容中转保持原状）。迁移不修改已有分组的 `allowed_protocols`，管理员可按需在分组协议控制中放行 `POST /v1/tools/ocr`、`POST /v1/tools/tts` 或 `POST /v1/tools/asr`，放行且组内存在对应可调度提供商时模型广场自动展示对应工具计费卡片。
- 升级与回退：新增列均可空且保持向后兼容，未写入新配置前支持单版本二进制回退；若需撤销表结构或提供商协议回填，按通用规则恢复升级前数据库备份。

### 迁移 325：支付金额列精度收敛至 `DECIMAL(22,4)`

- 变更要点：`325_widen_payment_monetary_precision.sql` 将 `payment_orders`（`amount`、`pay_amount`、`fee_fixed`、`fee_rate_amount`、`fee_amount`、`refund_amount`）和 `subscription_plans`（`price`、`original_price`）中精度低于 `22` 或小数位低于 `4` 的列扩宽至 `DECIMAL(22,4)`。该迁移让已执行过 `v0.8.2` 版 `DECIMAL(20,4)` 迁移 `323` 的实例收敛到统一列类型，对已由新版 `323` 或手工调整为 `DECIMAL(22,4)` 的实例为空操作。
- 升级与回退：迁移 runner 已为 `323_payment_currency_exchange_rates.sql` 登记 `v0.8.2` 与新版双校验和兼容，已升级至 `v0.8.2` 的实例可直接前向升级，无需修改 `schema_migrations`。`DECIMAL(22,4)` 保留原 `DECIMAL(20,2)` 的全部 18 位整数范围并兼容旧二进制读取；若需回退列类型，按通用规则恢复升级前数据库备份。

### 迁移 324：DeepSeek 独立 Search/Fetch、Alpha Search 与计费配置

- 变更要点：`324_deepseek_search_fetch_support.sql` 为 `pricing_configs` 新增 `deepseek_search_price_per_1k`、`deepseek_fetch_price_per_1k`（可空，默认继承目录 `$0.75/1K`）与 `deepseek_model_tool_billing_enabled`（默认 `false`），并为存量活跃且原 `upstream_protocols` 非空的 DeepSeek API Key 提供商回填 `openai_alpha_search`、`deepseek_search` 与 `deepseek_fetch`。迁移不修改已有分组的 `allowed_protocols`，管理员可按需在分组协议控制中放行 `POST /v1/tools/search`、`POST /v1/tools/fetch` 或 `POST /v1/alpha/search`。
- 升级与回退：升级后若需要对 DeepSeek 模型 API 内的服务端联网工具叠加按次费用，可在管理后台「价格管理 -> 计费设置 -> DeepSeek」中开启开关并调整单价。新增列具备默认值且保持向后兼容，未写入新配置前支持单版本二进制回退；若需撤销表结构或提供商协议回填，按通用规则恢复升级前数据库备份。

### 迁移 323：支付计价基准币种与多币种结算汇率

- 变更要点：`323_payment_currency_exchange_rates.sql` 将 `payment_orders` 与 `subscription_plans` 的金额和费用列从 `DECIMAL(20,2)` 扩展至 `DECIMAL(22,4)`（适配 `KWD` 等三位小数 ISO 币种并保留原有 18 位整数范围），并向 `settings` 幂等写入默认 `PAYMENT_BASE_CURRENCY = 'CNY'`。当基准币种为 `CNY`、存量库配有正数 `SUBSCRIPTION_USD_TO_CNY_RATE` 且尚无 `PAYMENT_EXCHANGE_RATES` 时，自动将该汇率迁入 `PAYMENT_EXCHANGE_RATES` 的 `USD` 项，并将 `subscription_plans` 中未填写 `currency` 的历史套餐回填为 `USD`。未启用旧汇率项的站点保持原套餐币种留空（继承 `PAYMENT_BASE_CURRENCY`）。
- 升级与回退：升级后若站点同时启用异币种收款实例（如 `CNY` 基准站接入 `USD` 结算的 Infini、Stripe 或 Airwallex），需在管理后台「系统设置 -> 支付设置 -> 多币种结算汇率」补充对应外币汇率，否则异币种支付方式会在结账页置灰并拦截下单（见[多币种计价与渠道结算](../domains/payments_and_entitlements.md#multi_currency_pricing)）。迁移保留原 `SUBSCRIPTION_USD_TO_CNY_RATE` 键值，且后端所有配置写入口（综合设置、支付配置 API 与 MCP）在更新基准币种或汇率表时自动同步或清空该键，扩展后的 `DECIMAL(22,4)` 列兼容旧二进制 `float64` 读取，未写入三位小数金额时支持单版本二进制回退；已跑过 `v0.8.2` 版 `DECIMAL(20,4)` 迁移的站点由 runner 校验和兼容放行并由迁移 `325` 收敛至 `DECIMAL(22,4)`。若需回退列类型或已写入三位小数数据，按通用规则恢复升级前数据库备份。

### 迁移 322：使用记录来源归属约束校验

- 变更要点：`322_validate_usage_source_attribution.sql` 执行 `ALTER TABLE usage_logs VALIDATE CONSTRAINT usage_logs_source_attribution_check`，以 `SHARE UPDATE EXCLUSIVE` 锁校验迁移 304 新增的来源归属约束，供全局峰值查询仅按 `user_id IS NOT NULL` 走覆盖索引扫描。存量大表升级时需预留全表扫描耗时。
- 验证与回退：升级完成后确认 `pg_constraint.convalidated=true`；若存量库存在历史脏数据导致校验失败，对照 `backend/migrations/304_system_model_usage.sql` 中 `usage_logs_source_attribution_check` 的完整 `CHECK` 谓词排查并修正异常行（包含 `request_source`、`user_id`、`billing_user_id`、`api_key_id`、`system_usage`，以及系统记录要求为空或为零的 `team_id`、`subscription_id` 和用户扣费字段）后重新启动迁移即可，已通过校验的表结构兼容旧二进制回退。

### 迁移 320：价格配置免费 Fast 开关下线

- 变更要点：`320_drop_pricing_config_free_openai_fast.sql` 删除 `pricing_configs.free_openai_fast` 列，管理端价格配置 API、MCP 操作与计费设置面板移除该字段；模型广场同步改为按分组内候选路由能力与 `openai_fast_policy` 裁剪 `Fast`、`Flex`、`Ultrafast` 展示档位（见[服务档位展示](../interfaces/model_catalog_and_marketplace.md#marketplace_service_tiers)）。
- 升级与回退：升级前若开启过 `free_openai_fast`，升级后 OpenAI `priority` / `fast` 请求按价卡或目录的生效 Fast 费率结算；如需为特定分组免除 Fast 加价，可在关联的价格配置中为对应型号显式设置 `fast_multiplier: 1`。回退旧二进制前须恢复升级前数据库备份。

### 迁移 318、319：Ops 错误状态码

- 318 保存实际发给客户端的 HTTP 状态，319 区分旧记录的逻辑码回退与新记录中缺失的 HTTP 状态。两步均保留原有数据，升级和回退都可读取旧版本写入的记录。
- 历史流式错误的实际 HTTP 响应无法从逻辑错误码还原。查询和筛选口径见[运维监控与告警](ops_monitoring_and_alerting.md#实时与历史查询)。

<a id="ir_protocol_conversion"></a>
### 未发布：协议转换引擎统一为 IR 管线（无数据库迁移）

- 转换引擎替换：四个文本协议跨协议转换、Antigravity 与 Qoder 转换，以及同协议 Responses 客户端工具轻量适配（OpenAI API Key、Grok、DeepSeek 与 WS HTTP 桥）统一切换至 `internal/protocol/convert` 与 `internal/protocol/codec/*`（见[协议转换与中间表示](../architecture/protocol_conversion.md)）。
- 无运行时回退开关：旧 `internal/protocol/bridge` 与成对串联转换代码随同一版本删除；不设运行时配置项、环境变量或请求头引擎开关，升级与回退均按单实例前后端同版本整体切换执行。
- 旧会话裸签名边界：升级前旧引擎写入客户端历史的裸签名或密文（如曾写入 Messages `thinking.signature` 的 Grok 或 OpenAI `encrypted_content`）不含 `trc1:` 前缀，升级后首轮跨协议请求将其标为 `unknown` 并在本地丢弃、补齐合法消息结构，请求正常完成但不延续该段历史推理（同协议透传路径继续原样转发裸令牌）。
- 旧会话推理缓存与直连边界：升级前生成且仅含 `encrypted_content`（`summary` 为空）的历史 Responses 推理条目，升级后转往 Chat 上游时不再从 Redis 取回旧明文推理，表现等同于此前缓存未命中（新无令牌推理改由 `trc1:plain` 信封携带）。包含 `trc1:` 信封的会话历史若绕过网关直连官方 API 会被拒绝校验，与此前含异源裸令牌时的边界一致。
- 首轮提示缓存命中：存量长会话在升级后的首轮请求中，若遇到降级工具名变化、消息块原序保留或确定性 JSON 成员序列化差异，上游前缀可能出现一次提示缓存未命中；后续轮次对相同输入生成逐字节确定的请求体，恢复稳定命中。
- 数据库、Redis 与进程内状态：无 PostgreSQL schema 迁移，`config.yaml` 版本和字段以及 `TokenUsage`、`usage_logs` 各缓存分档计费口径不变；Redis 存量 `reasoning_content:` 前缀旧键停止读写并随原有 7 天 TTL 自然过期，无需手工清理；进程内 `GeminiToolCalls`（1 小时 TTL）与 WS 连接内 `ToolMap` 重启后清空并随新请求自动建立。
- 回退限制：停止新进程并切回上一版前后端二进制即可回退。旧版二进制不识别 `trc1:` 信封；升级期间已写入 `trc1:` 信封的活跃跨协议或混合分组会话在回退后会被当作无法校验的裸签名或密文处理，按各上游既有容错触发一次签名剥离重试或需由客户端新开会话，不会损坏数据库或 Redis 数据。

客户端与运维可感知的行为差异摘要如下：

| 类别 | 行为变化 | 客户端与运维影响 |
| --- | --- | --- |
| `D6` | 跨协议转换统一在客户端不透明令牌字段（Messages 的 `thinking.signature` 与 `redacted_thinking.data`、Responses 的 `reasoning.encrypted_content`）写入无填充 `base64url` 编码的 `trc1:<scheme>:<payload>` 信封（方案为 `anthropic`、`antigravity_claude`、`openai`、`xai`、`gemini`、`plain`）；Gemini 推理签名与无令牌明文推理同样封装写出 | 客户端可见正文、工具调用与计费用量不变；Claude Code、Codex 与 `pi` 原样保存并在下一轮带回信封，Messages 客户端不再收到空串 `signature` |
| `D7` | 出站令牌不按 `gAAAA` 前缀猜测归属，也不把 Messages 历史裸签名写进 Responses `encrypted_content`；`openai` 与 `xai` 信封携带签发提供商 ID `p`，同分组切到其他账号时在网关本地剥离；`passback` Messages 上游在工具轮回传无签名明文 `thinking` 块 | 消除跨账号切换时必败的上游 `400 invalid_encrypted_content` 往返，同方案同账号续聊完整保留上游推理状态 |
| `D8` | `custom`、`namespace`、`tool_search` 降级函数名及非法起始字符、超长工具名的清洗结果在跨版本升级时可能变化一次 | 同版本内相同工具声明与历史生成的名字确定稳定，响应侧始终按 `ToolMap` 向客户端还原原始工具名与工具类型 |
| `D9` | Responses 客户端转 Chat 上游时直接从 `reasoning.encrypted_content` 中的 `trc1:plain` 信封恢复历史 `reasoning_content` | 取消服务端 Redis 推理文本存取依赖，直接满足强制工具轮携带 `reasoning_content` 的 Chat 上游 |
| `D10` | 原生 Messages 路径（含各认证类型、Bedrock、Vertex、兼容端点与 `/v1/messages/count_tokens`）和原生 Responses 路径（HTTP、`/v1/responses/input_tokens` 与三类 WS 链路）在协议令牌路径含 `trc1:` 信封时执行 `PrepareNativeReplay` | 混合分组在转换路径与原生路径之间切号时无需客户端干预即可续聊；协议令牌路径不含 `trc1:` 的原生请求（含正文字面量 `"trc1:"`）保持逐字节不变 |
| `D11` | Messages 显式关闭思考转往 Responses 或 Chat 时按目标模型推理能力裁决（支持 `"none"` 发 `effort="none"` 且省略 `summary`，支持 `"minimal"` 回退 `"minimal"`，纯推理模型取最低档位，仅开关、非推理或未知目录模型直接省略努力度）；Chat 转往 `HistoryNone` 上游时丢弃无令牌历史 `reasoning_content` | 避免向不支持禁用思考或努力度参数的上游误发 `effort` 引发 400 或意外开启思考，也不向历史助手正文拼接 `<thinking>` 标签 |
| `D13` | 跨协议发往不接受客户端计费头的上游（Gemini、Antigravity、OpenAI 兼容平台；Qoder 保留并归一化 `cch=<cch>;`）时统一剥离 `x-anthropic-billing-header:` 系统提示块 | 避免 Claude Code 内部计费遥测头泄漏进非 Anthropic 上游的 `systemInstruction` 或 `developer` 指令 |
| `D14` | Antigravity 将 Messages、Responses、Chat 合并为单跳 `v1internal` 管线：两模型族统一生效自定义 `identity_patch_prompt` 与 `CleanAntigravitySchema`，按显式 `tool_choice` 与 `stop_sequences` 映射，省略未传 `maxOutputTokens` 与 `request.sessionId` 并固定 `requestType: "agent"`，OpenAI 兼容入口保持原工具名直发，拆分 `trc1:antigravity_claude` 与 `trc1:gemini` 方案 | 消除双管线参数膨胀、强制 `VALIDATED` 工具模式与停止词覆盖差异；同分组下 Antigravity `gemini-*` 与标准 Gemini 可安全互通重放签名，并与 `claude-*` 隔离 |

<a id="qoder_account_catalog"></a>
### 未发布：Qoder 桌面账号目录

- 变更要点：Qoder 模型改为按账号手动同步；首次成功查询用量后保存带账号身份的额度快照，后续查询失败时可查看上次成功额度。Responses 调用方需关闭响应存储并提交完整历史，工具结果须携带原函数调用。未传推理参数时改用模型默认推理设置，可能影响 Credits 消耗。
- 升级动作：升级后如无身份匹配快照或切换账号，在提供商「模型」页点击「同步上游支持的模型」建立目录（如需空白名单可取消保存白名单草稿，模型属性仍保留），并检查映射是否指向已退役型号。
- 回退限制：旧 COSY/PAT 刷新保留，新桌面授权使用 `device_token`；回退旧版需重新配置旧凭据，切勿直接修改 `refresh_mode`。

### 迁移 316：5m 缓存写入独立字段与畸形用量诊断

- 变更要点：`316_cache_write_5m_and_anomaly.sql` 为四张价格配置表新增可空 `cache_write_5m_price`，并为 `usage_logs` 新增可空 `cache_write_anomaly` JSONB 列。存量 `cache_write_price` 保持统一写入价语义（同时填了 `cache_write_price` 与 `cache_write_1h_price` 的旧价卡行为不变）。
- 验证与回退：前后端整体升级后，核对价卡编辑器的 `统一 / 5m & 1h / 30m & 12h` 模式与使用记录 TTL 标签展示。回退旧版前先将使用了 `cache_write_5m_price` 的条目改回统一价或恢复升级前数据库备份，规则见[缓存写入分档](../domains/routing_and_billing.md#cache_write_pricing)。

### 迁移 315：API Key 强制开启 Ultrafast

- 变更要点：`315_api_key_force_ultrafast.sql` 扩展 Key Fast 策略约束，存量记录保持原值。
- 验证与回退：前后端整体升级后，用声明了 Ultrafast 定价的 OpenAI 模型核对出站档位。旧后端会把 `force_ultrafast` 当作跟随请求，回退前先在管理端改回旧策略。

<a id="config_version_2"></a>
### 迁移 314 与配置文件版本 2、models.dev v2

- models.dev v2 与 GPT 缓存分档：目录在线源、磁盘缓存（`models_dev_catalog_v2.json`，旧缓存保留供回退）与离线快照统一升至 v2，旧官方地址自动映射，自定义镜像需先同步 v2 结构。`314_gpt_cache_write_lifetimes.sql` 添加可空分档字段，历史金额保留，旧后端可继续读写原有列。
- 配置文件自动升 v2：缺少 `config_version` 的旧文件视为 v1，首次启动按旧优先级导入当时环境变量，将敏感值和 `DATABASE_HOST`/`REDIS_HOST` 写为 `${VAR}` 引用，保留注释和原顺序，原文件以 `0600` 权限备份为 `config.yaml.v1.bak`（冲突时加 UTC 时间戳）。
- 只读挂载离线迁移：配置目录只读时启动失败，使用原部署环境变量执行：

```bash
./tokenrouter -migrate-config -config /path/config.yaml -out /writable/config.v2.yaml
```

- 升级核对要点：
  - 保留配置中所有 `${VAR}` 所需的容器变量；未被文件引用的旧应用变量不再覆盖配置，启动时告警；v2 中的未知/旧键会直接阻断启动。
  - 新安装改用代码连接池默认值（DB 最大连接 256/最大空闲 128、Redis 最小空闲 128、compact-model 覆盖为空）；存量升级首次导入当时值。
  - 已生成 v2 的 Apple Container 部署如 `database.host`/`redis.host` 仍为旧 IP，需备份后改为 `${DATABASE_HOST}`/`${REDIS_HOST}` 再重启；若此前升级误将留空 `server.mode` 写成 `debug` 或改变了微信登录模式，对照 v1 备份修正。
  - `ALIPAY_MOBILE_PRECREATE_DEEP_LINK` 与 `GEMINI_CLI_OAUTH_CLIENT_SECRET` 已删除；完整键名见 [config.example.yaml](../../deploy/config.example.yaml)，升级与引用规则见[配置版本](../interfaces/configuration.md#config_versioning)。
- 回退限制：停止新进程，用 `config.yaml.v1.bak` 恢复旧配置并保留旧环境变量后再启动旧二进制（旧版不认识 v2 键和 `${VAR}`）。

### 迁移 311：订阅退款暂停

- 变更要点：`user_subscriptions` 新增可空 `refund_hold_operation_id`，旧订阅为 NULL。
- 验证与回退：整体升级后在测试环境验证退款待确认暂停、成功撤销、失败恢复及排队续订时间；回退前须先处理完仍带暂停标记的退款，保留新增列与退款审计。详见[支付与权益](../domains/payments_and_entitlements.md#退款)。

### 迁移 310：MCP 工具结果脱敏

- 变更要点：手工令牌与 OAuth 应用授权新增 `redact_tool_results`（存量默认关闭）。
- 验证与回退：升级后可按凭据开启并复用连接核对结果；回退支持 MCP 的旧版可保留新增列（工具结果恢复额外脱敏）。详见 [MCP 管理接口](../interfaces/mcp_management.md#tool_execution)。

<a id="gif_frame_billing"></a>
### 迁移 309：GIF 参数与帧计费

- 变更要点：`309_image_gif_frames.sql` 新增创作任务帧数/间隔、输出实际帧数及使用记录动画帧数和图片缓存 token 细分列（默认零值，不回填历史记录）。
- 验证与回退：不支持动画的上游应在提供商设置关闭 GIF 开关（仅流式 API Key 端点自动排除）；回退旧二进制前须排空未完成的 GIF 任务，避免旧 worker 按静态图片结算。

### 迁移 308：用户专属余额充值倍率

- 变更要点：`users` 新增可空 `balance_recharge_multiplier`（约束为有限正数，存量 NULL 沿用全局倍率）。
- 验证与回退：前后端整体更新后再配置专属倍率；旧二进制会忽略专属覆盖并回退全局倍率，回退前需先停止充值入口并核对展示条款。

### 迁移 305 到 307：插件系统、兑换固定天数与归档目录

- 迁移 305 创建 `plugin_indexes`、`plugin_installations`、`plugin_kv`、`plugin_ledger`；部署需保持单后端实例、持久化 `plugins.dir` 并配置固定加密密钥，详见[插件运维](plugin_operations.md)。
- 迁移 306 为 `redeem_codes` 增加可空 `validity_days`（NULL 沿用兑换时套餐时长，插件签发固定天数码不受后续套餐改长影响）；签发固定天数码后切勿用旧二进制处理兑换。
- 迁移 307 为当前/上一包增加 `ignore_host_version`，新包改用归档摘要目录（旧版本目录继续可读，备份保留整个 `plugins.dir/installed`）；回退旧宿主前保留数据库与目录备份，业务 KV 与台账不会因回退删除。

### 迁移 304：系统模型使用记录

- 停机要求：必须先停旧后端再迁移。迁移允许 `usage_logs` 的用户/Key 列为空（旧扫描器无法读取系统记录），新增 `NOT VALID` 归属 CHECK 与系统记录部分索引，并重建小时/日聚合主键（需预留停机窗口）。
- 验证与回退：上线抽检分组探针和手动测试的归属与提供商限额累计（确认用户资金不变）；升级跨过迁移 322 时会自动执行 `ALTER TABLE usage_logs VALIDATE CONSTRAINT usage_logs_source_attribution_check`，停留在早于 322 的版本可按需手工执行。回退需恢复升级前备份或先切兼容版本。

### 迁移 303：模型配置引用

- 变更要点：`303_model_price_references.sql` 增加 `reference_model`，属性引用存入 rules JSONB。
- 回退限制：前后端需配套升级；旧编辑器保存可能清除引用，回退前需将引用展开为完整配置或移除并备份。

<a id="batch_image_protocol_admission"></a>
### 批量图片配置统一与用户页面移除（无数据库迁移）

- 变更要点：移除 `/batch-image` 与 `/docs/batch-image` 用户页，保留全部 `/v1/images/batches` API 与历史任务。`batch_image.enabled`、`queue_enabled`、`vertex_enabled` 及对应环境变量退役，改由分组 `allowed_protocols` 的 `image_batches` 与提供商原生协议控制新建准入（详见[已退役和改名的键](../interfaces/configuration.md#retired_and_renamed_keys)）。
- 升级注意：此前仅靠全局开关关闭但协议已开放的部署，升级前需在协议配置中关闭该许可；自动选择合并两类后端按优先级升序、ID 升序排列。回退旧版需恢复旧启用开关。

<a id="custom_video_pricing"></a>
### 迁移 299：自定义视频分辨率与长视频计费

- 变更要点：`usage_logs.video_resolution` 扩至 50 字符（DDL 锁等待 3 秒，冲突回滚重试），按完成响应的实际正数秒数结算，不再把未知分辨率回退为 480p 或截断超过 15 秒时长。
- 升级与回退：升级前暂停新视频任务并结算旧任务，为自定义分辨率配置单价或显式默认价；回退旧二进制前先停止自定义分辨率和长视频创建与结算。

<a id="usage_performance"></a>
### 迁移 298：性能指标集中到使用记录

- 停机要求：停旧后端与后台写入后再迁移，不能直接回退旧二进制（已删旧首 token 列与 Ops 错误表副本）。
- 变更要点：`usage_logs` 新增 `timings JSONB`（锁等待 2 秒、语句上限 30 秒，不回填历史），旧 `openai_ttft_mode` 的 `visible`/`semantic` 分别迁至全局 `first_output`/`first_event` 后删除旧键。

### 图片能力显式声明、模型属性运行时与目录候选收窄（无数据库迁移）

<a id="unified_model_attributes"></a>
<a id="finite_model_catalogue"></a>
- 图片能力：不再凭模型名含 `image` 推断资格，私有型号或别名需在属性档案显式声明 `output_modalities` 含 `image`。
- 运行时属性：模型属性档案开始影响采样、推理和媒体参数（缺失字段继续继承目录与平台值）；回退前请先导出配置，防止旧界面保存丢失新增字段。
- 目录候选收窄：对外模型列表仅由已保存白名单、映射、自定义列表及平台可枚举型号生成；仅配空白名单或通配规则的提供商可能返回空目录并在模型广场隐藏，需手动填写具体型号或同步上游。`gateway.models_list_cache_ttl_seconds` 仅保留配置解析兼容。

<a id="request_lookup_performance"></a>
### 迁移 295 到 296：请求查询分阶段与审计索引

- 迁移 295 更新 `request_lookup_ids` 分阶段查本地 ID 与外部别名；迁移 296 并发创建审计表 `(request_id, created_at DESC)` 索引（中断留下的无效索引在下次启动自动清理重建）。
- 如需缩短停机等待，可在旧实例运行期间提前执行 `296_audit_request_id_index_notx.sql` 并确认 `pg_index.indisvalid=true` 后再升级。

<a id="request_id_unification"></a>
### 迁移 293 到 294：请求 ID 与使用记录去重

- 迁移 293 新增请求摘要表、`usage_logs.billing_key` 及去重唯一索引；迁移 294 更新查询函数使父请求可关联升级前子记录费用。
- 升级后确认 `idx_usage_logs_billing_key_api_key` 有效、响应头 ID 与用量 ID 一致且任务重放不重复计费，完整规则见[请求 ID 与请求查询](request_lookup.md)。

### 迁移 292：Responses WS 设置与在线调参

- 停机要求：前后端一起升级，停旧实例后迁移；回退须恢复数据库备份。
- 变更要点：连接模式统一为 `responses_ws_connection_mode`（透传转 `per_session`，其余转 `pooled`）；旧 WS 关闭字段退出运行时，需禁用客户端 WS 的分组应在升级前取消协议许可；旧 HTTP 桥接/强制 HTTP 移除上游 WS 能力，改按 HTTP 能力与分组转换路由。
- 升级前排查旧 HTTP 桥接分组（缺少 `openai_responses` 或 `protocol_fallbacks.openai_responses_websocket` 为 `[]` 时需手工调整）：

```sql
SELECT p.id AS provider_id, g.id AS group_id, g.name AS group_name,
       p.credentials->'upstream_protocols' AS upstream_protocols,
       g.allowed_protocols, g.protocol_fallbacks
FROM providers p
JOIN provider_groups pg ON pg.provider_id = p.id
JOIN groups g ON g.id = pg.group_id
WHERE p.platform = 'openai'
  AND (p.extra->>'openai_oauth_responses_websockets_v2_mode' = 'http_bridge'
    OR p.extra->>'openai_apikey_responses_websockets_v2_mode' = 'http_bridge'
    OR p.extra->'openai_ws_force_http' = 'true'::jsonb);
```

## 关键破坏性历史升级

<a id="openai_oauth_import_defaults_removal"></a>
### 迁移 291：OpenAI OAuth 导入模板下线

`291_remove_openai_oauth_import_defaults.sql` 删除 `openai_oauth_import_defaults` 设置及编辑接口，存量提供商保持现状。前后端同升；回退依赖升级前备份。

<a id="user_localization_migration"></a>
### 迁移 290：用户可见内容多语言

- 停机要求：停全服务并备份数据库、settings 与 `pages/` 文件；前后端同升，旧 `_zh`/`_en` 字段写入会被拒绝；回退须恢复数据库备份。
- 变更要点：新增账户语言偏好与公告/套餐/分组多语言 JSONB，`zh` 转为 `zh-Hans`，无法判断的历史内容置 `source_locale=null`；网关错误保持英文单文本。完整规则见[用户侧国际化](../interfaces/user_localization.md)。

<a id="user_activity_migration"></a>
### 迁移 289：用户活动汇总

- 停机要求：创建 `usage_user_activity`、安装触发器并回填最近使用时间（持用量表写锁，发布前建议在备份库实测耗时）。
- 恢复与回退：当前备份包含该表；恢复早于 289 的备份后重启由迁移重建。回退应用可保留表结构，再次升级前或在回退期间删分区后须在维护事务内执行 `SELECT usage_rebuild_user_activity()`；分区清理使用 `usage_drop_partition_with_activity`。

<a id="antigravity_static_retirement"></a>
### 迁移 286：Antigravity 静态提供商停用

停旧后端备份后升级。迁移将未删除的 Antigravity `apikey`/`upstream` 设为 `status=inactive`、`schedulable=false` 并写调度 outbox，保留 ID、凭据和历史用量。需继续接中转网关时，改建对应协议的 Anthropic 或 Gemini API Key 提供商（Base URL 填完整前缀如 `https://gateway.example/antigravity`）。

<a id="provider_name_migration"></a>
### 迁移 282：提供商名称统一（Account -> Provider）

- 停机要求：等待在途结束并停旧后端，备份 PostgreSQL、Redis 与配置；回退需同时恢复三者与旧前端。
- SQL 迁移：`282_rename_accounts_to_providers.sql` 原地改名表、列、索引与序列（锁等待 10 秒、语句上限 120 秒，冲突全回滚；不回填 `usage_logs` 或重建索引）。管理端 API 切至 `/api/v1/admin/providers`（无旧接口兼容），启动配置自动兼容旧键名。JSON 导出标识仍为 `tokenrouter-data` v2，集合名改为 `providers`（拒绝旧 `accounts` 集合）。
- Redis 键迁移：新实例开放流量前分批迁移并发、会话、限流、停调与窗口键（保留类型与剩余 TTL），中断后按 `migration:provider-names:v1` 续跑；目标键冲突会停止启动并保留双方数据。

## 更早历史迁移速查表

从早于迁移 282 的旧版本跨多代升级时，均须停机、完整备份 PostgreSQL/Redis/配置并前后端整体切换；下表记录 234 到 284 期间的重要迁移与当前有效状态。

<a id="api_key_billing_cache_invalidation"></a>

| 迁移 | 专题 | 停机与关键操作 | 当前状态 |
| --- | --- | --- | --- |
| 284 | 模型属性档案与统一目录 | 整体升级；目录切至 models.dev（后在 v2 再升级），旧缓存独立保留 | 有效 |
| 无 | 文件价格覆盖退役 | `pricing.override_file` 退出构建；升级前需手工把售价迁入价格配置，提供商成本另配成本规则 | 有效 |
| 283 | 产品名称兼容 | 整体升级；详见[产品名称兼容](deployment_and_migrations.md#product_name_compatibility) | 有效 |
| 281 | 分组价格设置归入价格配置 | 停机；删除分组价格列与覆盖价，需在价格配置重新设置（不可直接回退旧二进制） | 有效 |
| 280 | Messages 专用模型覆盖下线 | 前后端同升；删除旧列，规则不自动复制，旧字段请求返回 400 | 有效 |
| 279 | Messages 系列默认映射下线 | 前后端同升；删除 Opus/Sonnet/Haiku 系列目标字段 | 被 280 取代 |
| 276–278 | 分组跨平台与统一价格配置 | 停机；删除分组/价格平台与默认分组，冲突价卡会阻断迁移，无分组 Key 需手工选组；旧策略归档至 `platform_independent_*_archive`；278 为创作台补 `provider` 快照 | 有效 |
| 275 | 移除重复价格和图片设置 | 停机；删除 `apply_pricing_to_provider_stats` 和旧图片桥接开关 | 有效 |
| 274 | 价格配置与分组策略拆分 | 停机；`channels` 改名 `pricing_configs`，非价格策略迁至 `groups.routing_policy`，旧渠道 API 下线 | 有效 |
| 273 | 统一协议能力 | 停机；旧文本路由/工作负载迁至 `credentials.upstream_protocols` 与 `allowed_protocols` | 有效 |
| 272 | 独立媒体定价下线 | 停机；删除分组 11 个独立媒体价格/倍率列，统一改用价格配置价卡或目录默认价 | 有效 |
| 270–271 | OpenAI 能力探测下线 | 整体升级；压缩与协议探测固定为显式开关，清理历史探测字段 | 有效 |
| 269 | 分组 Fast 与 Ultra Fast 策略 | 整体升级；新增四值 `openai_fast_policy`，旧布尔列保留兼容镜像 | 有效 |
| 265 | 数据共享功能下线 | 停机；删除共享表、列、索引与 9 项设置，`/api/v1/data-sharing/*` 返回 404；旧对象存储文件与配置需人工清理 | 有效 |
| 264 | 分组 OpenAI Fast 按 Standard 计费 | 整体升级；新增 `free_openai_fast` | 经 281 迁入价格配置后由 320 删除 |
| 263 | 分组推理强度超限动作 | 整体升级；新增 `max_reasoning_effort_over_limit`（默认 `downgrade`） | 平台限制已由 277 取消 |
| 262 | 分组 OpenAI Fast 强制策略 | 整体升级；新增 `force_openai_fast` | 被 269 取代 |
| 261 | 缓存写入 1 小时分档 | 整体升级；价卡与区间新增可空 `cache_write_1h_price`（NULL 沿用旧价、0 免费） | 有效（表已由 274 改名） |
| 258 | API Key 结算字段缓存失效 | 整体升级；扩展 auth cache outbox 触发器纳入 `billing_mode` 与 `preferred_subscription_id`（仅存哈希） | 有效 |
| 257 | 创作台持久状态与 outbox | 整体升级；新增 `creative_run_outbox` 与结算恢复字段，托管 Key 建部分唯一索引 | 有效 |
| 248 | 国产供应商用户平台额度 | 整体升级；扩展平台 CHECK 约束 | 被 277 删除 |
| 246 | 分组逐模型定价 | 整体升级；分组新增 `model_pricing` 与长上下文开关 | 被 281 删除 |
| 242–245 | Grok 媒体/搜索/Voice 定价 | 整体升级；245 备份并清理非 Grok 视频配置至 `groups_video_price_backup_245` | 分组媒体价被 272/281 删除 |
| 241 | OpenAI 提供商级长上下文开关下线 | 停机；删除触发器、函数与 `extra.openai_long_context_billing_enabled` | 有效 |
| 238–240 | 通用高级调度器与优先级统一 | 停机；`scheduler_type` + `advanced_scheduler_overrides` 取代旧实验开关；240 删除 `provider_groups.priority`，统一用 `providers.priority` | 有效 |
| 237 | API Key 结算模式与批量图片快照 | 整体升级；新增 `billing_mode`（默认 `auto`）与 `preferred_subscription_id` | 有效 |
| 236 | 上游声明倍率探测下线 | 停机；删除探测字段与设置，`/v1/sub2api/billing` 等路由返回 404 | 有效 |
| 235 | 分组客户端协议 | 一次性切换；新增 `allowed_client_protocols`（库默认空数组 fail-closed） | 字段已由 273 改名 |
| 234 | 自研异步图片任务下线 | 停机；删除自研异步图片路由与 `image_storage_config`，历史 S3/R2 对象需人工盘点清理 | 有效 |

相关文档：[部署与数据库迁移](deployment_and_migrations.md)、[开发、验证与上游同步](development_workflow.md)、[运维目录](index.md)。
