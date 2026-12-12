-- A direct crypto checkout names its provider transaction before anything is paid. Adverse
-- evidence for that transaction carries no completion and no purchase key, so the retained
-- reference is how it finds the purchase to hold or release. The link never authorizes a grant.
ALTER TABLE gettok_native_purchases ADD COLUMN checkout_transaction_ref TEXT;
CREATE UNIQUE INDEX gettok_native_purchases_checkout_transaction
    ON gettok_native_purchases(financial_scope, checkout_transaction_ref)
    WHERE checkout_transaction_ref IS NOT NULL;
