-- Manual sandbox cycles have no external subscription stream. Keep the same
-- native purchase, receipt and grant owners, and enforce one manual grant per purchase.
ALTER TABLE gettok_native_paid_cycles ALTER COLUMN provider_subscription_ref DROP NOT NULL;
ALTER TABLE gettok_native_paid_cycles ADD CONSTRAINT gettok_native_paid_cycles_stream_nonempty
    CHECK (provider_subscription_ref IS NULL OR provider_subscription_ref <> '');
CREATE UNIQUE INDEX gettok_native_paid_cycles_one_manual_purchase
    ON gettok_native_paid_cycles(purchase_id) WHERE provider_subscription_ref IS NULL;

ALTER TABLE gettok_native_purchases ADD COLUMN checkout_transfer JSONB;

ALTER TABLE gettok_native_purchases DROP CONSTRAINT gettok_native_purchases_state_check;
ALTER TABLE gettok_native_purchases ADD CONSTRAINT gettok_native_purchases_state_check
    CHECK (state IN ('pending','unknown','active','cancel_scheduled','past_due','canceled','held','rejected','expired'));
DROP INDEX gettok_native_purchases_one_recurring_payer;
CREATE UNIQUE INDEX gettok_native_purchases_one_recurring_payer
    ON gettok_native_purchases(user_id) WHERE state NOT IN ('canceled','rejected','expired');
