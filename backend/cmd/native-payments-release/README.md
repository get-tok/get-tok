# Native one-time purchase release

A one-time crypto purchase that received a payment it can never complete, such
as a short amount, is held. Its payer cannot start another purchase until an
operator decides. After settling the funds with the payer outside GetTok (for
example a refund in the provider dashboard), release the purchase:

```sh
go run ./cmd/native-payments-release --purchase <purchase id> --operator <name> --reason "refunded short payment"
```

The purchase becomes `expired`, and the release is recorded in
`payment_audit_logs` with action `NATIVE_PURCHASE_RELEASED`. Receipts and
transaction holds stay, so a later deposit for the released purchase is held and
never granted. Only a pending, unknown or held one-time purchase without a paid
period can be released. A payment that expired with nothing received is released
automatically and needs no command. See
[native GetTok subscriptions](../../../docs/operations/native_gettok_subscriptions.md).
