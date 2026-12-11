-- Native paid grant terms stay immutable, with one exception: an early renewal of
-- the same provider subscription may end the current grant earlier, exactly at
-- the renewal period start. The native evidence transaction sets the
-- transaction-local marker to the grant's paid cycle before that update; any
-- other change, a later end, or an end at or before the grant start still fails.
CREATE OR REPLACE FUNCTION gettok_guard_native_paid_grant() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    early_renewal BOOLEAN;
BEGIN
    IF OLD.native_paid_cycle_id IS NOT NULL THEN
        early_renewal := current_setting('gettok.native_early_renewal_cycle', true) = OLD.native_paid_cycle_id
            AND NEW.expires_at < OLD.expires_at AND NEW.expires_at > OLD.starts_at;
        IF NEW.native_paid_cycle_id IS DISTINCT FROM OLD.native_paid_cycle_id OR
           NEW.user_id IS DISTINCT FROM OLD.user_id OR NEW.plan_id IS DISTINCT FROM OLD.plan_id OR
           NEW.source_order_id IS DISTINCT FROM OLD.source_order_id OR
           NEW.starts_at IS DISTINCT FROM OLD.starts_at OR
           (NEW.expires_at IS DISTINCT FROM OLD.expires_at AND NOT COALESCE(early_renewal, false)) OR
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
