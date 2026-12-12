# Native GetTok refunds and abuse limits

> Parent: [Operations](index.md)

This page records the refund policy for native GetTok plans sold through Paddle,
the parts Paddle controls, the check an operator runs before a refund, and the
most a refund or chargeback can cost per plan. Prices, allowances and request
limits come from [plan terms](native_gettok_paddle_live.md#plan_terms).

## Who decides

Paddle is the merchant of record, so a buyer's refund request can reach Paddle
instead of us, and Paddle applies its own buyer policy. Facts checked on
12 December 2026:

- [Paddle refund policy](https://www.paddle.com/legal/refund-policy) 7.1: "Paddle
  may, at its sole discretion, issue a refund if a request is submitted within 14
  days of your Transaction date." 7.2: "Paddle may approve a refund in full,
  approve a partial refund, or decline the request." 1.3: "Refunds will not be
  issued where there is evidence of fraud, refund abuse, or other manipulative
  behaviour."
- The same policy gives EU and UK consumers a "14-day statutory right to
  withdraw" (2.2.1), which ends "when you have given express consent to waive your
  withdrawal rights" (2.2.4). The
  [checkout buyer terms](https://www.paddle.com/legal/checkout-buyer-terms)
  (section 15) end it once the buyer has started using the product after agreeing
  that it may be supplied before the 14 days end.
- [Paddle pricing](https://www.paddle.com/pricing): the fee is "5% + 50¢" per
  checkout transaction. Paddle does not say whether it returns that fee on a
  refund, so the loss table below assumes it keeps it.
- [Chargebacks with Paddle](https://www.paddle.com/help/manage/risk-prevention/understanding-chargebacks-with-paddle):
  the fee is 20 USD, GBP or EUR (40 CAD or AUD), and "The chargeback fee will not
  be refunded".
- [Saved payment methods](https://developer.paddle.com/api-reference/payment-methods/get-customer-payment-method)
  expose only card type, last four digits, expiry month and year, and cardholder
  name. Paddle has no card fingerprint, so "same card" can only be matched on
  those fields, which both misses and over-matches.
- The [seller handbook](https://www.paddle.com/seller-guides/seller-handbook)
  requires sellers to list their refund policy and "Make sure the buyer accepts
  their terms & conditions and refund policy before they make a purchase", and to
  "notify us of any changes in your refund policy". As a best practice, not a
  rule, it suggests "at least a 30-day money-back guarantee". It also advises
  "refunding unusually risky transactions to avoid the risk of a chargeback".

What we control: our published terms, which refunds we issue from the Paddle
dashboard, and telling Paddle our policy. What we do not control: discretionary or
statutory refunds Paddle grants itself, and chargebacks, which the card network
decides. Our policy is stricter than the 30-day suggestion, so Paddle's website
review may question it; the owner accepts that risk.

## Policy

Owner decisions of 12 December 2026:

1. A refund is possible only within 14 days of the transaction and only when no
   more than 10% of that period's allowance has been used.
2. One refund per payer. A payer is the same GetTok account, the same email
   address after lowercasing and removing `+tags`, the same Paddle customer, or
   the same card (type, last four, expiry and cardholder name).
3. A refund ends the plan: the subscription is cancelled at once and is not
   renewed. Used allowance stays recorded.
4. Renewals follow the same rule from their own transaction date.
5. Payments in cryptocurrency (NOWPayments) are not refundable.

### Terms text for the site and checkout

> **Refunds.** You can ask for a refund within 14 days of a payment if you have
> used no more than 10% of that period's allowance. A refund ends the plan right
> away. Each customer can get one refund. Payments in cryptocurrency are not
> refundable. By starting to use your plan you agree that it begins at once, so
> the 14-day withdrawal period for digital services ends when you first use it.
> Paddle, our reseller, processes all refunds under its
> [refund policy](https://www.paddle.com/legal/refund-policy).

Show this text, with a link to the full terms, where the buyer accepts the terms
before paying, and send it to Paddle seller support before opening checkout, so
its buyer support applies it to requests that reach Paddle first.

## Refund check

Run this before issuing any refund:

1. Disable the GetTok account in the admin console. Native admission requires an
   active account, so this stops new requests at once; cancelling the
   subscription does not, because a cancelled subscription keeps its paid period.
   Wait until the account has no native admission left in state `accepted` or
   `held` in `gettok_native_admissions`, since both can still settle, so the
   usage below is final.
2. Find the transaction (`txn_...`) and its paid cycle. The grant of that cycle
   has `monthly_usage_usd` and `monthly_limit_usd` in `user_subscriptions`,
   linked through `gettok_native_paid_cycles.grant_id`. Refuse when usage is above
   10% of the limit or the transaction is older than 14 days.
3. Look for an earlier refund for the same payer: refund adjustments on any
   purchase of the same GetTok account, and in the Paddle dashboard for the same
   customer, email or card fields. Refuse when one exists.
4. When refusing, enable the account again. Otherwise issue the refund in the
   Paddle dashboard and cancel the subscription immediately (not at period end).
   The refund adjustment reaches GetTok as payment evidence, which puts the grant
   on hold (`refund_hold_operation_id` is set) and keeps its recorded usage. Enable
   the account only after the hold is visible; the hold then keeps native
   requests blocked.
5. Note the decision and the usage figure in the support ticket.

Skipping step 1 leaves the account able to spend until the refund evidence
arrives, up to the rest of the allowance plus the overshoot below.

## Abuse monitoring

Review weekly, and alert when one of these appears:

- more than three refunds in a week, or refunds above 5% of new purchases;
- an account that bought a plan within a day of signing up and asked for a refund
  within two days;
- the same card fields, email pattern or IP range on several accounts with
  refunds or chargebacks;
- any chargeback. Each one is reviewed and the payer is blocked from new
  purchases. A purchase that looks risky but is not yet disputed is cheaper to
  refund than to defend, as the seller handbook advises.

<a id="max_loss"></a>
## Maximum loss per attempt

Upstream cost is billed at the DeepInfra list price. "Overshoot" is the cost of
requests already admitted when a limit is reached: at most `maxAccepted` times
the dearest guarded request (0.77 USD on Lite, 1.45 USD on the other plans).

The within-policy column assumes the account was disabled before the check.

| Plan | Allowance used at 10% | Paddle fee kept | Loss per refund within policy | Loss per chargeback or refund outside policy |
| --- | --- | --- | --- | --- |
| Lite, USD 6 | 0.35 | 0.80 | 1.15 | 25.83 |
| Standard, USD 16 | 1.00 | 1.30 | 2.30 | 37.09 |
| Pro, USD 50 | 3.30 | 3.00 | 6.30 | 67.59 |
| Pro Plus, USD 100 | 6.80 | 5.50 | 12.30 | 110.88 |
| Max, USD 200 | 14.00 | 10.50 | 24.50 | 199.47 |

The last column is the whole allowance, the full overshoot, the Paddle fee and the
20 USD chargeback fee, with the payment returned. That case is outside our
control; the defence there is Paddle's own fraud screening, blocking the payer,
and keeping the chargeback rate low. Within policy, each attempt gives the
abuser at most 10% of one allowance and needs a new account, email, Paddle
customer and in practice a new card, so the gain per new identity stays small.

A stricter option, not adopted: refund the price minus the used allowance at list
cost. A refund within policy would then cost only the Paddle fee.
