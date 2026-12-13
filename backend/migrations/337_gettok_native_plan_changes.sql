-- A recurring payer can move to another monthly plan in the middle of a paid period.
-- The request is a management request of kind change_plan. It keeps the full catalog
-- snapshot of the target, taken before the payment host is called, and the billing
-- the host chose: prorated_now for an upgrade, next_renewal for a downgrade or for
-- cancelling a scheduled one. confirmed_at is set, together with the succeeded
-- state, when payment evidence confirms the change: the upgrade charge is granted,
-- or the subscription shows Paddle holding the renewal-time price. A request that
-- was not refused and has no confirmed_at blocks new changes for a bounded time.
-- dispatches counts the calls that sent a change_plan request to the payment host;
-- the service stops sending one after a fixed number of calls or once its
-- created_at, which nothing updates, is older than the confirmation window.
ALTER TABLE gettok_native_management_requests
    DROP CONSTRAINT gettok_native_management_requests_kind_check,
    ADD CONSTRAINT gettok_native_management_requests_kind_check
        CHECK (kind IN ('cancel','payment_update','change_plan')),
    ADD COLUMN target_catalog JSONB,
    ADD COLUMN billing TEXT CHECK (billing IN ('prorated_now','next_renewal')),
    ADD COLUMN confirmed_at TIMESTAMPTZ,
    ADD COLUMN dispatches INTEGER NOT NULL DEFAULT 0 CHECK (dispatches >= 0),
    ADD CONSTRAINT gettok_native_management_requests_plan_change
        CHECK ((kind = 'change_plan') = (target_catalog IS NOT NULL) AND (billing IS NULL OR kind = 'change_plan')
           AND (confirmed_at IS NULL OR (kind = 'change_plan' AND state = 'succeeded' AND billing IS NOT NULL)));

-- plan_catalog is the catalog snapshot of the plan paid for now; NULL means the
-- original catalog columns of the purchase. A granted upgrade charge sets it, and
-- so does the renewal that grants the pending plan. The pending columns describe a
-- downgrade that subscription evidence confirmed, which starts at the renewal at
-- pending_effective_at, and name the change_plan request that scheduled it.
ALTER TABLE gettok_native_purchases
    ADD COLUMN plan_catalog JSONB,
    ADD COLUMN pending_catalog JSONB,
    ADD COLUMN pending_effective_at TIMESTAMPTZ,
    ADD COLUMN pending_request_key TEXT,
    ADD CONSTRAINT gettok_native_purchases_pending_plan
        CHECK ((pending_catalog IS NULL) = (pending_effective_at IS NULL)
           AND (pending_catalog IS NULL) = (pending_request_key IS NULL)),
    ADD CONSTRAINT gettok_native_purchases_pending_request
        FOREIGN KEY (id, pending_request_key) REFERENCES gettok_native_management_requests(purchase_id, request_key);

-- One row per granted upgrade charge. The unique provider transaction makes a
-- repeated or restored delivery find the retained amendment instead of adding the
-- extra allowance again, and the unique request lets one change_plan request fund
-- at most one charge. extra_usd is the target allowance minus the source
-- allowance, times the proration rate Paddle reported, rounded down to eight
-- decimals; the check recomputes it from the two snapshots and refuses a row
-- whose snapshots lack an allowance. minor_units is the exact collected total of
-- the transaction, tax included, as on a paid cycle; its order records the
-- prorated plan prices without tax added on top, as a cycle order records the plan
-- price. operation_id is the SDK plan change operation the charge reports, kept for
-- reconciliation with the payment host. granted_xact
-- and withdrawn_xact name the transaction that may change the grant for this row;
-- withdrawn_limit_usd is the monthly limit the withdrawal leaves, which makes the
-- withdrawal apply once.
CREATE TABLE gettok_native_plan_changes (
    id TEXT PRIMARY KEY,
    financial_scope TEXT NOT NULL,
    purchase_id TEXT NOT NULL REFERENCES gettok_native_purchases(id),
    request_key TEXT NOT NULL,
    grant_id BIGINT NOT NULL REFERENCES user_subscriptions(id),
    transaction_ref TEXT NOT NULL,
    operation_id TEXT NOT NULL CHECK (operation_id <> '' AND length(operation_id) <= 256),
    order_id BIGINT NOT NULL UNIQUE REFERENCES payment_orders(id),
    minor_units TEXT NOT NULL CHECK (minor_units ~ '^[1-9][0-9]{0,17}$'),
    source_catalog JSONB NOT NULL,
    target_catalog JSONB NOT NULL,
    rate TEXT NOT NULL CHECK (rate ~ '^(0\.[0-9]{1,18}|1(\.0{1,18})?)$' AND rate !~ '^0\.0+$'),
    extra_usd NUMERIC(20,8) NOT NULL CHECK (extra_usd >= 0),
    granted_xact xid8 NOT NULL DEFAULT pg_current_xact_id(),
    withdrawn_usd NUMERIC(20,8) CHECK (withdrawn_usd >= 0 AND withdrawn_usd <= extra_usd),
    withdrawn_limit_usd NUMERIC(20,8) CHECK (withdrawn_limit_usd >= 0),
    withdrawn_at TIMESTAMPTZ,
    withdrawn_xact xid8,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (extra_usd = COALESCE(floor(((target_catalog->>'allowanceUsd')::numeric - (source_catalog->>'allowanceUsd')::numeric)
        * rate::numeric * 100000000) / 100000000, -1)),
    CHECK ((withdrawn_usd IS NULL) = (withdrawn_at IS NULL) AND (withdrawn_usd IS NULL) = (withdrawn_xact IS NULL)
       AND (withdrawn_usd IS NULL) = (withdrawn_limit_usd IS NULL)),
    FOREIGN KEY (purchase_id, request_key) REFERENCES gettok_native_management_requests(purchase_id, request_key),
    UNIQUE (financial_scope, transaction_ref),
    UNIQUE (purchase_id, request_key)
);
CREATE INDEX gettok_native_plan_changes_grant ON gettok_native_plan_changes(grant_id);

-- Native paid grant terms stay immutable with three exceptions, each allowed only
-- under a transaction-local marker set by the native evidence transaction:
--   * gettok.native_grant_end_cycle moves the grant end inside its own paid cycle,
--     unchanged from migration 334;
--   * gettok.native_plan_change naming a plan change row inserted by this same
--     transaction for this grant raises the monthly limit by exactly its extra_usd
--     and switches plan, paid terms and the daily and weekly limits to its target,
--     only while the grant still has the row's source plan and offer, so it applies
--     once;
--   * the same marker naming a row whose withdrawal this same transaction recorded
--     lowers the monthly limit by exactly withdrawn_usd to withdrawn_limit_usd, so
--     it applies once too; withdrawn_usd must equal the extra still unused: the
--     limit never drops below usage rounded up to eight decimals.
-- Every other change, or any change without the matching marker, still fails.
CREATE OR REPLACE FUNCTION gettok_guard_native_paid_grant() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    own gettok_native_paid_cycles%ROWTYPE;
    change gettok_native_plan_changes%ROWTYPE;
    end_change BOOLEAN := false;
    amended BOOLEAN := false;
    withdrawn BOOLEAN := false;
BEGIN
    IF OLD.native_paid_cycle_id IS NOT NULL THEN
        IF NEW.expires_at IS DISTINCT FROM OLD.expires_at AND
           current_setting('gettok.native_grant_end_cycle', true) = OLD.native_paid_cycle_id THEN
            SELECT * INTO own FROM gettok_native_paid_cycles WHERE id = OLD.native_paid_cycle_id;
            end_change := COALESCE(FOUND AND NEW.expires_at > OLD.starts_at AND NEW.expires_at <= own.ends_at AND (
                (NEW.expires_at < OLD.expires_at AND own.provider_subscription_ref IS NOT NULL AND EXISTS (
                    SELECT 1 FROM gettok_native_paid_cycles successor
                    WHERE successor.purchase_id = own.purchase_id
                      AND successor.provider_subscription_ref = own.provider_subscription_ref
                      AND successor.id <> own.id
                      AND successor.starts_at = NEW.expires_at
                      AND successor.ends_at > OLD.expires_at))
                OR
                (NEW.expires_at > OLD.expires_at AND NOT EXISTS (
                    SELECT 1 FROM user_subscriptions other
                    WHERE other.user_id = OLD.user_id AND other.id <> OLD.id
                      AND other.native_paid_cycle_id IS NOT NULL
                      AND other.refund_hold_operation_id IS NULL AND other.deleted_at IS NULL
                      AND other.starts_at < NEW.expires_at AND other.expires_at > OLD.expires_at))), false);
        END IF;
        -- An upgrade between plans with the same allowance changes the plan but not
        -- the monthly limit, so the marker alone selects the plan change row.
        IF current_setting('gettok.native_plan_change', true) <> '' THEN
            SELECT * INTO change FROM gettok_native_plan_changes
            WHERE id = current_setting('gettok.native_plan_change', true) AND grant_id = OLD.id;
            IF FOUND AND change.withdrawn_xact = pg_current_xact_id() THEN
                withdrawn := COALESCE(NEW.monthly_limit_usd = OLD.monthly_limit_usd - change.withdrawn_usd AND
                    NEW.monthly_limit_usd = change.withdrawn_limit_usd AND
                    change.withdrawn_usd = LEAST(change.extra_usd, GREATEST(0::numeric,
                        OLD.monthly_limit_usd - ceil(OLD.monthly_usage_usd * 100000000) / 100000000)), false);
            ELSIF FOUND AND change.granted_xact = pg_current_xact_id() AND change.withdrawn_xact IS NULL THEN
                amended := COALESCE(OLD.plan_id = (change.source_catalog->>'planId')::bigint AND
                    OLD.paid_terms->>'offerId' = change.source_catalog->'terms'->>'offerId' AND
                    NEW.monthly_limit_usd = OLD.monthly_limit_usd + change.extra_usd AND
                    NEW.plan_id = (change.target_catalog->>'planId')::bigint AND
                    NEW.paid_terms = change.target_catalog->'terms' AND
                    NEW.daily_limit_usd IS NOT DISTINCT FROM round((change.target_catalog->>'dailyLimitUsd')::numeric, 8) AND
                    NEW.weekly_limit_usd IS NOT DISTINCT FROM round((change.target_catalog->>'weeklyLimitUsd')::numeric, 8), false);
            END IF;
        END IF;
        IF NEW.native_paid_cycle_id IS DISTINCT FROM OLD.native_paid_cycle_id OR
           NEW.user_id IS DISTINCT FROM OLD.user_id OR
           NEW.source_order_id IS DISTINCT FROM OLD.source_order_id OR
           NEW.starts_at IS DISTINCT FROM OLD.starts_at OR
           (NEW.expires_at IS DISTINCT FROM OLD.expires_at AND NOT end_change) OR
           NEW.funding_policy IS DISTINCT FROM OLD.funding_policy OR
           NEW.monthly_window_start IS DISTINCT FROM OLD.monthly_window_start OR
           (NOT amended AND (NEW.plan_id IS DISTINCT FROM OLD.plan_id OR
                             NEW.paid_terms IS DISTINCT FROM OLD.paid_terms OR
                             NEW.daily_limit_usd IS DISTINCT FROM OLD.daily_limit_usd OR
                             NEW.weekly_limit_usd IS DISTINCT FROM OLD.weekly_limit_usd)) OR
           (NOT amended AND NOT withdrawn AND NEW.monthly_limit_usd IS DISTINCT FROM OLD.monthly_limit_usd) THEN
            RAISE EXCEPTION 'externally paid grant terms are immutable';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
