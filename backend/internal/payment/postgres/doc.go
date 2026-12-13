// Package postgres persists payment orders, provider instances and the native
// GetTok subscription ledger. Ent-backed stores keep local orders, checkout
// progress, refunds, rebates and provider instance configuration. The native
// store records Payments SDK purchases, verified evidence, paid cycles and
// grants inside one PostgreSQL transaction per receipt, under the payer lock.
//
// Reading entry points:
//   - orders.go, order_lifecycle.go, order_transitions.go: local order reads,
//     timeouts and fulfillment transitions.
//   - checkout.go, refund.go, rebate.go: checkout initiation, refund recovery and
//     rebate replay claims.
//   - instances.go, management.go: provider instance selection and management.
//   - native_recurring.go: native purchases, checkout results and the current view.
//   - native_plan_change.go: change_plan management requests and the pending
//     downgrade they schedule on a recurring purchase.
//   - native_plan_change_grant.go: verified upgrade charges amending the current
//     grant, and the withdrawal of their unused extra on refund.
//   - native_evidence.go, native_lifecycle.go, native_early_renewal.go: verified
//     SDK evidence, paid cycles, lifecycle versions and early renewal.
//   - native_release.go: operator release of an unpaid one-time purchase.
package postgres
