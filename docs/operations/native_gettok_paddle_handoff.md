# Задание агенту: настроить и проверить Paddle sandbox для GetTok

Подготовлено 6 декабря 2026 года. Основная E2E-ветка продолжает меняться: перед проверками зафиксируй актуальные SHA, а не только приведённые ниже исходные точки.

## 1. Цель и границы

Подготовь разрешённый Paddle sandbox и проверь настоящую тестовую оплату и жизненный цикл подписки через существующий Payments SDK. Когда будет принят профиль конфигурации под конкретный merchant/catalog, проверь выдачу native GetTok allowance по подтверждённым платежным данным.

Работай автономно в уже разрешённом sandbox и отдельном тестовом deployment. Если нет доступа, собери один точный список недостающих входных данных и продолжи независимую подготовку. Не подставляй предположительные merchant, price, сумму, почту или сведения о владельце.

Результат раздели на три границы: **Paddle account/config**, **Payments SDK provider boundary**, **GetTok native payment boundary**. Для каждой нужны фактические PASS/FAIL/BLOCKED/NOT RUN и доказательства. Успешный checkout в Paddle сам по себе не закрывает весь Desktop E2E.

Работа касается sandbox. Live activation, реальные деньги/клиенты, банковские реквизиты и слияние PR в поручение не входят. Не заполняй за владельца юридические сведения и не принимай новые договорные условия без его участия.

## 2. Что прочитать и зафиксировать

| Источник | Исходная точка и обязательное чтение |
| --- | --- |
| [Platform PR #78](https://github.com/agent-teams-ai/agent-teams-platform/pull/78) | `51a25eb6bbd2cb921ed421c2609947a60271272f`; пять документов `docs/architecture/gettok-native-subscription-*.md`, особенно payments и validation-and-operations, сценарии P01–P32 |
| [GetTok PR #13](https://github.com/get-tok/get-tok/pull/13) | Ветка `feat/native-gettok-subscriptions`; head при подготовке `018fff761d1ed8dc9f4b6ffe0963498b3b9fee90`. Прочитать `AGENTS.md`, `gettok/NATIVE_SUBSCRIPTIONS.md`, `docs/operations/native_gettok_subscriptions.md`, `integrations/payments-host/README.md`, `contract.json`, конфигурацию и публичную композицию host |
| [Desktop PR #1362](https://github.com/777genius/agent-teams-ai/pull/1362) | Ветка `feat/gettok-native-subscriptions`; head при подготовке `76d2cdbdf9c1decbb4cebacb9915c6384ef6347d`. Зафиксировать согласованную пару Desktop/GetTok и состояние qualification |
| [Payments SDK](https://github.com/agent-teams-ai/payments-sdk/tree/83d8a68fb6b65d4f745368021a374b38e9c311e0) | `83d8a68fb6b65d4f745368021a374b38e9c311e0`; публичные роли, Paddle adapter, обязательные события и recovery. Сверить архивы с `integrations/payments-host/vendor/source.json` |

Владелец отдельно разрешил обновить SDK и исправить Desktop launch для завершения E2E. Текущий источник SDK и SHA256 архивов задаёт `integrations/payments-host/vendor/source.json`; непубликованный source candidate нельзя называть выпущенной npm-версией. Читай правила репозитория и локальные навыки перед правками. Работай в отдельном checkout/ветке и сохраняй согласованное владение native gateway/transport, Desktop E2E и runtime diagnostics. Подтягивай изменения PR #982 только при подтверждённой зависимости сценария.

## 3. Текущая зависимость: внешний профиль checkout

Native GetTok допускает отдельный профиль `paddle_sandbox_evaluation_47300_v1` только для sandbox, application `gettok` и merchant `47300`. Его точные условия и утверждённый каталог описаны в [Paddle sandbox evaluation](native_gettok_subscriptions.md#paddle_sandbox_evaluation). Внешний Paddle profile ещё не квалифицирован. До review конфигурации native deployment и каталога сохраняй `checkout_enabled:false`.

Уже можно готовить аккаунт, каталог, endpoint, секреты, отдельный host и проверять публичную границу Payments SDK. Для полного GetTok checkout передай основному агенту параметры и минимальный конфигурационный diff для review. Нельзя назвать внешний профиль synthetic, удалить guard или добавить обходной платежный путь.

Loopback-only fixture полного synthetic E2E не является external-provider runner. Настоящие sandbox credentials в него не передавай.

## 4. Необходимые входные данные

| Вход | Требование |
| --- | --- |
| Paddle доступ | Разрешённый sandbox merchant, права на тестовый каталог/notifications, подтверждённый canonical account ID |
| Каталог | Согласованный monthly USD offer: положительная фиксированная цена без USD override, quantity 1, без trial, discount и zero payment; точные product/price IDs. Налог может быть включён в цену или добавлен сверху: проверяется цена до налога |
| Покупатель | Принадлежащая владельцу тестовая почта и отдельный синтетический GetTok buyer |
| Checkout | Рабочий sandbox checkout destination/default payment link и тестовый origin; sandbox client-side token только если нужен существующему browser flow |
| Webhook | Доступный Paddle публичный HTTPS URL до host `/webhooks/paddle`, notification destination ID, его signing secret и точный event set |
| Deployment | Отдельные native/SDK PostgreSQL базы, отдельная migration role, приватная связь GetTok↔host и host↔callback, TLS и безопасные журналы |
| Secrets | Sandbox API key, webhook secret, разные service/callback bearers через secret references |
| Reproducibility | Exact source SHA, archive SHA256, pinned toolchain, redacted configuration и timestamp |

Если сумма/offer не утверждены, не выбирай коммерческую цену самостоятельно. Синтетические USD 10 allowance в E2E не являются утверждённой ценой подписки.

Секреты и платёжные данные не вставляй в чат, PR, screenshots или артефакты. В отчёте используй имена secret references и безопасные object IDs. Server credentials не должны попадать в Desktop/browser/inference environment.

## 5. Настройка на сайте Paddle

1. Открой [sandbox dashboard](https://sandbox-vendors.paddle.com/) и проверь merchant/environment. Sandbox и live имеют разные данные и credentials. Серверный API — `https://sandbox-api.paddle.com`; если участвует Paddle.js, environment и client token также должны быть sandbox.
2. Сначала проверь существующие product, price, checkout settings и notification destinations. Переиспользуй подходящие объекты. Не отключай чужие endpoints и не ротируй общий ключ ради своего теста.
3. Создай недостающие тестовые product/price только по согласованному native offer. Сверь currency, `unit_price` (равна цене плана в USD), отсутствие USD override в `unit_price_overrides`, tax mode, quantity, billing interval, offer version, policy version, benefit slot и allowance policy. Изменение каталога не должно менять сохранённые purchase terms.
4. Настрой checkout destination и HTTPS notification destination. Публичный Paddle URL заканчивается на `/webhooks/paddle` у payment host. Приватный GetTok `/internal/payments/evidence` не является Paddle webhook endpoint.
5. Выведи полный требуемый набор transaction/subscription/adjustment событий из pinned SDK adapter. Запиши и настрой именно этот набор и API version. Общий пример из Paddle docs не заменяет требования нашего adapter.
6. Проверь доступность и доставку официального test notification. Зафиксируй notification/destination IDs, результат и время. Simulator traffic и реальные sandbox transactions помечай отдельно; не смешивай их как доказательство оплаты одного purchase.

## 6. Подготовка существующего host

Архитектура сохраняется: Payments SDK — единственный программный владелец Paddle mutations и их повторов. GetTok владеет purchase, receipt, cycle, grant, allowance и settlement. Не создавай прямой Go/Desktop Paddle client, второй ledger, billing backend или queue framework.

1. Подготовь точные public SDK artifacts по `vendor/source.json`, выполни предписанные host/installed-consumer проверки. Укажи skipped lanes; package-only PASS не означает PostgreSQL PASS.
2. Примени полный native migration set и `pnpm migrate` в `integrations/payments-host` с отдельной migration role. Native и SDK базы должны быть изолированы от других задач.
3. Настрой `GETTOK_PAYMENTS_CONFIG`: `scope`, стабильные `producerNamespace`/`consumerId`, отдельные `paymentSchema`/`jobSchema`, `callbackUrl`, `webhookEndpointId`, immutable `offers`. При рестарте не создавай новые namespace/consumer IDs.
4. Согласуй GetTok `native_payments.application_id`, `payment_account_id`, `environment`, `producer_namespace` с host `scope`/`producerNamespace`. Environment — sandbox. Native `host_url` ведёт к приватному host, host `callbackUrl` — к точному приватному `/internal/payments/evidence`.
5. Подключи `GETTOK_PAYMENTS_DATABASE_URL`, `GETTOK_PAYMENTS_MIGRATION_DATABASE_URL`, `GETTOK_PAYMENTS_SERVICE_SECRET`, `GETTOK_PAYMENTS_CALLBACK_SECRET`, `GETTOK_PAYMENTS_PADDLE_API_KEY`, `GETTOK_PAYMENTS_WEBHOOK_SECRET`. Service/callback bearers должны различаться.
6. После проверки конфигурации запусти host с `GETTOK_PAYMENTS_ENABLE=true` и `pnpm start`. Проверь schema qualification, durable intake подписанных raw webhook bytes и delivery workers.
7. Передай основному агенту конкретные merchant/catalog/endpoint references, минимальный sandbox profile diff и результаты SDK qualification. Native checkout включать только после review этого изменения.

## 7. Обязательные сценарии и приемка

Для каждого case фиксируй исходное состояние, действие, результат Paddle, результат SDK и независимое состояние GetTok. Используй существующие публичные owners, официальный dashboard и recovery. Ручные SQL-вставки paid grants или повторная оплата для устранения unknown outcome недопустимы.

| Сценарий | Требуемый результат |
| --- | --- |
| Первая реальная sandbox оплата | Покупка через existing GetTok UI после открытия reviewed profile; одна transaction → один исходный purchase → один exact paid cycle/grant; buyer, цена до налога, offer и provider interval совпадают |
| Browser return раньше webhook | UI pending до retained paid evidence; redirect/query/HTTP 200 сами не дают allowance |
| Повтор notification | Официальный replay сохраняет identity; financial effect и grant остаются единственными |
| Потерянный checkout-create ответ | Восстановлен исходный intent/request key; второго payable checkout/charge нет |
| Потерянный ACK после native commit | Повторяется тот же message ID/digest; возвращается сохранённый receipt, второго grant нет |
| Рестарт каждого владельца | Pending work продолжается в исходных namespace/consumer, завершённый эффект не дублируется |
| Подпись и scope | Неверный secret/неподходящее окружение или scope отвергаются до бизнес-эффекта в изолированном собственном test deployment |
| Несовпадение buyer/price/money/period | Противоречивое или неподдерживаемое evidence удержано с причиной, исходные facts не перезаписаны |
| События не по порядку | Сохранены исходные transaction/cycle identities; arrival order не определяет оплаченный период |
| Настоящее sandbox продление | Один новый paid cycle с точными границами Paddle; usable не раньше interval start и native commit; старый period/usage сохранены |
| Неуспешное/unknown продление | Нет выдуманного paid month, allowance, лишнего charge или wallet debit; retained uncertainty видна |
| Created/billed/lifecycle без оплаты | Само создание transaction/обновление subscription не даёт paid allowance |
| Period-end cancellation | Через существующий GetTok management action; доступ сохраняется до paid end, scheduled cancellation подтверждена, старые события не восстанавливают renewal |
| Payment method update | Только SDK-owned разрешённая ссылка нужного buyer/subscription; неподдерживаемый широкий portal не выдаётся |
| Refund/dispute старого периода | На своих разрешённых sandbox данных: исходный usage сохранён, более поздний paid grant не удалён; неподдерживаемый adjustment удержан |
| Пропущенное notification | Existing public SDK reconcile/recovery восстанавливает исходный факт и единственный effect без смены operation/namespace |
| Host недоступен | Оплаченный native usage следует состоянию GetTok, новая оплата recoverable/pending, прямого Go→Paddle fallback нет |

Нельзя объявлять настоящий renewal пройденным после правки часов/БД. Используй поддержанный Paddle test lifecycle; если нет способа получить фактическое событие в рамках проверки, укажи `ACTUAL PROVIDER NOT RUN`.

Webhook simulator проверяется отдельно: он посылает события без совершения транзакции. Для такого case допустимо `SIMULATED PASS`, но не actual payment PASS. Не обещай мгновенное реальное месячное продление без проверенного механизма Paddle.

Refund/adverse commands не входят в обычный buyer HTTP host. Не расширяй API ради теста. Если событие создаёт оператор через разрешённый sandbox dashboard, явно отметь этот источник. Программные payment mutations по-прежнему принадлежат SDK; simulator-only case сохраняет ограниченную доказательность.

## 8. Какие доказательства вернуть

Сопоставь четыре уровня:

1. **Paddle:** transaction/subscription IDs, фактические statuses, currency/money, exact paid interval, notification/delivery IDs.
2. **SDK:** исходные intent/request key, canonical merchant/environment, durable intake, evidence identity/digest, delivery/ACK либо retained pending/held reason.
3. **GetTok PostgreSQL:** исходный purchase/terms, один receipt, cycle, grant и точные границы; read-only выборки до/после без customer data.
4. **Продукт:** native status/allowance и management outcome, сохранённые после рестарта. Полный Desktop/inference/exhaustion E2E закрывает основной агент на согласованной паре SHA.

Webhook ACK подтверждает SDK custody. Native callback ACK следует за транзакцией receipt плюс effect либо durable held obligation. Отдельный ACK не доказывает оплаченный grant.

В итоговый отчёт включи:

- Tested SHA каждого repo, toolchain, package/configuration digests без secrets, timestamp.
- Что уже было в sandbox и что изменено тобой; object IDs и способ отката собственных изменений.
- Canonical merchant, product/price/offer references, API version, полный event set, HTTPS origin/path; для secrets — только reference names.
- Таблицу `case / ACTUAL SANDBOX или SIMULATED или LOCAL / PASS-FAIL-BLOCKED-NOT RUN / шаги / ожидаемое / фактическое / evidence`.
- Найденные дефекты и минимальные fixes; необходимые shared-code изменения согласовать с владельцем основной ветки.
- Отдельно: готовность account/config, SDK provider boundary, native payment boundary; недостающие входы и непроверенные live условия.

Не ставь READY FOR PRODUCTION и не мержи PR. Sandbox не квалифицирует live merchant, все payment methods, PITR/HA или DeepInfra.

## 9. Очистка и передача

Останови новые test checkout, сохрани evidence/recovery на время drain. Отмени только свою тестовую подписку через существующего владельца, дождись завершения retained work и сохрани результат. После drain убери только принадлежащий тесту deployment/credentials по принятой процедуре. Не удаляй receipts/history и не делай второй charge/refund ради unknown outcome.

Если shared sandbox должен остаться для следующего агента, передай перечень оставшихся объектов и назначение вместо автоматического удаления.

## 10. Официальные источники

- [Sandbox и тестовые карты](https://developer.paddle.com/sdks/sandbox/).
- [Notification destinations](https://developer.paddle.com/webhooks/about/notification-destinations/).
- [Проверка webhook signatures](https://developer.paddle.com/webhooks/about/signature-verification/).
- [Доставка, retries и replay](https://developer.paddle.com/webhooks/about/respond-to-webhooks/).
- [Webhook simulator](https://developer.paddle.com/webhooks/simulator/).

Сверяй актуальные документы и pinned adapter перед действием. Требования к financial effects определяют наш platform plan и SDK/GetTok. Общий пример Paddle с выдачей доступа по subscription status не заменяет правило нашего продукта: grant только по подтверждённому оплаченному периоду.
