-- A payer may buy the next one-time period while the running one ends soon.
-- The advance purchase names the purchase it follows, and its paid period starts
-- where that purchase's period ends. Each purchase has at most one live follower,
-- and the one-live-purchase rule keeps applying to every purchase that follows none.
ALTER TABLE gettok_native_purchases ADD COLUMN renews_purchase_id TEXT REFERENCES gettok_native_purchases(id);
ALTER TABLE gettok_native_purchases ADD CONSTRAINT gettok_native_purchases_renews_other
    CHECK (renews_purchase_id IS NULL OR renews_purchase_id <> id);
CREATE UNIQUE INDEX gettok_native_purchases_one_renewal
    ON gettok_native_purchases(renews_purchase_id)
    WHERE renews_purchase_id IS NOT NULL AND state NOT IN ('canceled','rejected','expired');
DROP INDEX gettok_native_purchases_one_recurring_payer;
CREATE UNIQUE INDEX gettok_native_purchases_one_recurring_payer
    ON gettok_native_purchases(user_id)
    WHERE state NOT IN ('canceled','rejected','expired') AND renews_purchase_id IS NULL;
