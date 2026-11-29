-- Fix admin_delete_workspace under FORCE ROW LEVEL SECURITY by scoping
-- app.current_user_id / app.current_workspace_id (and temporarily demo_mode_enabled)
-- to a member of the target non-demo workspace, and grant execute to budget_app_user.
CREATE OR REPLACE FUNCTION admin_delete_workspace(target_workspace_id UUID) RETURNS BOOLEAN AS $$
DECLARE
    deleted_count INT := 0;
    ws_is_demo BOOLEAN;
    member_uid UUID;
    prev_user_id TEXT;
    prev_ws_id TEXT;
    prev_demo_mode BOOLEAN := FALSE;
    had_prefs BOOLEAN := FALSE;
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    SELECT is_demo
    INTO ws_is_demo
    FROM platform_workspace_metadata
    WHERE workspace_id = target_workspace_id;

    IF NOT FOUND OR ws_is_demo THEN
        RETURN FALSE;
    END IF;

    SELECT pwm.user_id
    INTO member_uid
    FROM platform_workspace_members pwm
    WHERE pwm.workspace_id = target_workspace_id
    ORDER BY (pwm.role = 'owner') DESC, pwm.user_id ASC
    LIMIT 1;

    IF member_uid IS NULL THEN
        RETURN FALSE;
    END IF;

    prev_user_id := current_setting('app.current_user_id', true);
    prev_ws_id := current_setting('app.current_workspace_id', true);

    BEGIN
        PERFORM set_config('app.current_user_id', member_uid::text, true);
        PERFORM set_config('app.current_workspace_id', '', true);

        SELECT demo_mode_enabled
        INTO prev_demo_mode
        FROM user_preferences
        WHERE user_id = member_uid;
        had_prefs := FOUND;

        IF had_prefs AND prev_demo_mode THEN
            UPDATE user_preferences
            SET demo_mode_enabled = FALSE
            WHERE user_id = member_uid;
        END IF;

        DELETE FROM workspaces
        WHERE id = target_workspace_id
          AND is_demo = FALSE;

        GET DIAGNOSTICS deleted_count = ROW_COUNT;

        IF had_prefs AND prev_demo_mode THEN
            UPDATE user_preferences
            SET demo_mode_enabled = TRUE
            WHERE user_id = member_uid;
        END IF;

        PERFORM set_config('app.current_user_id', COALESCE(prev_user_id, ''), true);
        PERFORM set_config('app.current_workspace_id', COALESCE(prev_ws_id, ''), true);
    EXCEPTION WHEN OTHERS THEN
        PERFORM set_config('app.current_user_id', COALESCE(prev_user_id, ''), true);
        PERFORM set_config('app.current_workspace_id', COALESCE(prev_ws_id, ''), true);
        RAISE;
    END;

    RETURN deleted_count > 0;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'budget_app_user') THEN
        GRANT EXECUTE ON FUNCTION admin_delete_workspace(UUID) TO budget_app_user;
    END IF;
END
$$;
