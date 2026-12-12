-- Native paid grant terms stay immutable, with one exception for the grant end.
-- The native evidence transaction sets the transaction-local marker
-- gettok.native_grant_end_cycle to the grant's paid cycle before changing it, and
-- the new end must stay inside the grant's own paid cycle. Two changes pass:
--   * an earlier end for an early renewal: a successor paid cycle of the same
--     purchase and provider subscription must already start exactly at the new
--     end and run past the old end;
--   * a later end that restores the paid period after that successor is held:
--     no other usable native grant of the payer may overlap the restored time.
-- Every other change, an end at or before the grant start, or any change
-- without the marker still fails.
CREATE OR REPLACE FUNCTION gettok_guard_native_paid_grant() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    own gettok_native_paid_cycles%ROWTYPE;
    end_change BOOLEAN := false;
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
        IF NEW.native_paid_cycle_id IS DISTINCT FROM OLD.native_paid_cycle_id OR
           NEW.user_id IS DISTINCT FROM OLD.user_id OR NEW.plan_id IS DISTINCT FROM OLD.plan_id OR
           NEW.source_order_id IS DISTINCT FROM OLD.source_order_id OR
           NEW.starts_at IS DISTINCT FROM OLD.starts_at OR
           (NEW.expires_at IS DISTINCT FROM OLD.expires_at AND NOT end_change) OR
           NEW.funding_policy IS DISTINCT FROM OLD.funding_policy OR NEW.paid_terms IS DISTINCT FROM OLD.paid_terms OR
           NEW.monthly_limit_usd IS DISTINCT FROM OLD.monthly_limit_usd OR
           NEW.daily_limit_usd IS DISTINCT FROM OLD.daily_limit_usd OR
           NEW.weekly_limit_usd IS DISTINCT FROM OLD.weekly_limit_usd OR
           NEW.monthly_window_start IS DISTINCT FROM OLD.monthly_window_start THEN
            RAISE EXCEPTION 'externally paid grant terms are immutable';
        END IF;
    END IF;
    RETURN NEW;
END;
$$;
