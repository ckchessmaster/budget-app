-- Security-definer admin helper: deletes a non-demo workspace and cascades all its financial records.
CREATE OR REPLACE FUNCTION admin_delete_workspace(target_workspace_id UUID) RETURNS BOOLEAN AS $$
DECLARE
    deleted_count INT;
BEGIN
    IF NOT is_platform_admin_mode() THEN
        RAISE EXCEPTION 'platform_admin_mode_required';
    END IF;

    DELETE FROM workspaces
    WHERE id = target_workspace_id
      AND is_demo = FALSE;

    GET DIAGNOSTICS deleted_count = ROW_COUNT;
    RETURN deleted_count > 0;
END;
$$ LANGUAGE plpgsql SECURITY DEFINER SET search_path = public;
