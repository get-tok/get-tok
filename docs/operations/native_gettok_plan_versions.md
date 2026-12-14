# Native plan versions

> Parent: [Operations](index.md)

This page says where each part of a native plan lives, what a change reaches,
and how to change prices, limits, models or the upstream provider without
taking paid value from subscribers. The current values are in
[plan terms](native_gettok_paddle_live.md#plan_terms).

## Layers

| Layer | Source | Read by | A change reaches |
| --- | --- | --- | --- |
| Plan terms: models, input and output limits, parallel requests, request ceiling, allowance, daily and weekly caps, tax mode | Native catalog offer, identified by `offerId`, `version` and `policyVersion` | Checkout, the portal through `GET /api/v1/subscriptions/native/offers`, each new grant | New purchases only. Every purchase saves its terms and keeps them on all renewals |
| Price | Paddle price ID in the offer line and `expectedMinorUnits` | Checkout, paid evidence check | Bound to the offer version; existing Paddle subscriptions keep their price |
| Upstream tariff: price per token and output limit per model | Model catalog supplement, or a group price configuration that overrides it | Request cost guard, usage charge, startup output-limit check | Every subscriber at once |
| Routing: group, channels, upstream account | GetTok groups and channels | Gateway | Every subscriber at once |

Only the catalog holds the plan numbers GetTok enforces. The portal reads price,
allowance and caps from the API, and the landing page should do the same instead
of repeating them. The offers endpoint needs a signed-in user and does not return
models or request limits yet, so a public read of the full terms is still to be
added.

## Changes that need no new version

- **Upstream price change.** Edit the tariff supplement. The allowance is in USD
  of upstream cost, so a higher price means fewer tokens for the same allowance,
  for everyone at once. Each sold ceiling is 1.5 times the dearest request when it
  was sold. `TestNativeLivePlanTermsMatchTheTariff` fails when a price rise eats
  that headroom. Requests whose guarded cost passes a subscriber's saved ceiling
  are refused for that subscriber, and since existing subscribers cannot be moved
  yet, a rise that pushes a model's guarded cost past that ceiling (about 50%
  on the dearest model, more on cheaper ones) takes the model away from them
  until they buy the new version.
- **Timing of a tariff edit.** Native pricing assumes the tariff stays put while
  accepted requests finish. A request that completes under the new tariff and
  costs more than the ceiling it was admitted with puts the purchase on hold, so
  edit the tariff when no native requests are in flight, or keep the rise well
  inside the headroom.
- **Routing change with the same model IDs.** Channels can move between upstream
  accounts freely. The final request must still use the exact model ID in the
  terms, because native requests do not allow model mapping.
- **First plan rank.** Adding `planRank` to an offer that has none, in the native
  catalog and the host offers alike, needs no new version; see the
  [catalog rules](native_gettok_subscriptions.md).

## Changes that need a new version

New limits, models, allowance, ceiling, tax mode, price or a changed plan rank.
A rank never changes so that two existing plans swap order, because the Payments
SDK judges every subscription, including older ones, by the current ranks:

1. Copy the offer, raise `version` and `policyVersion`, and set the new terms.
   A new price needs a new Paddle price ID and `expectedMinorUnits`.
2. Follow the replacement steps in
   [native subscription operations](native_gettok_subscriptions.md): the new
   version replaces the old one in the native catalog and in the host offers,
   with checkout closed during the switch.
3. Existing subscribers keep their saved terms until they cancel. Nothing is
   taken from a paid period.

## Moving existing subscribers

GetTok cannot move a subscriber to new terms yet. Today a subscriber changes
version only by cancelling at period end and buying again after the paid period
ends. That matters most for a provider switch: if the new provider uses other
model IDs, the old route has to stay up for as long as old-version subscribers
renew. Moving between plans in the middle of a paid period is a separate design,
[Native plan changes](native_gettok_plan_changes.md).

The intended design, not implemented:

1. A new catalog version may name the versions it replaces at renewal. Only a
   change with the same price, currency and billing period qualifies; a price
   change also needs a Paddle subscription update with `do_not_bill`, which is a
   separate change.
2. GetTok records one pending change per affected purchase and emails the
   subscriber the new terms, the date they apply and how to cancel. The change
   takes effect at the first renewal at least 30 days after that email.
3. That renewal's grant uses the new terms. The paid evidence is still checked
   against the purchase's original offer and price, so money checks do not move.
   A replayed renewal finds the same pending change and creates no second grant.
4. A subscriber who cancels before that date keeps the old terms until the paid
   period ends, as today.
5. Without a sent notice nothing changes, so a failed email keeps the old terms.

This touches the renewal grant in `backend/internal/payment/postgres/native_evidence.go`,
which the planned advance renewal work also changes, so it should come after that
work lands.
