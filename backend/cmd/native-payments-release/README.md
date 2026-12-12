# Native one-time purchase release

A one-time crypto purchase that received a payment it can never complete, such
as a short amount, is held. Its payer cannot start another purchase until an
operator decides. After settling the funds with the payer outside GetTok (for
example a refund in the provider dashboard), release the purchase:

```sh
go build -o native-payments-release ./cmd/native-payments-release
./native-payments-release --purchase <purchase id> --operator <name> --reason "refunded short payment"
```

Build it from the same backend release as the deployed server and run it with that
server's configuration (the same `config.yaml` or environment). The command only
opens the database: it never applies migrations or bootstrap secrets, and it
refuses a database that does not have migration
`335_gettok_native_checkout_transaction.sql` yet, so it stops instead of
changing the schema under a running server.

The command loads its configuration with the server's bootstrap loader. Like the
server, that loader upgrades a configuration file written for an older config
version in place, after saving a backup of the original. A binary from the same
release as the server finds the file already current and leaves it unchanged.

`--operator` is free text written to the audit row as given. The command does not
authenticate who runs it: anyone who can read the configuration and reach the
database can release a purchase, so keep both restricted to the operators allowed
to do it.

The purchase becomes `expired`, and the release is recorded in
`payment_audit_logs` with action `NATIVE_PURCHASE_RELEASED`. Receipts and
transaction holds stay, so a later deposit for the released purchase is held and
never granted. Only a pending, unknown or held one-time purchase without a paid
period can be released, and only once: a purchase whose order already has a
`NATIVE_PURCHASE_RELEASED` row is refused without changes. A payment that expired with nothing received is released
automatically and needs no command. See
[native GetTok subscriptions](../../../docs/operations/native_gettok_subscriptions.md).
