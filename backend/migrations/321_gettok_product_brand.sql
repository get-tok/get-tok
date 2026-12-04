-- Rebrand exact legacy defaults without overwriting operator-defined content.
UPDATE settings
SET value = 'GetTok', updated_at = NOW()
WHERE key IN (
    'site_name', 'site_name_zh', 'site_name_en',
    'site_title', 'site_title_zh', 'site_title_en', 'site_subtitle',
    'site_share_title', 'smtp_from_name', 'payment_product_name_prefix',
    'PRODUCT_NAME_PREFIX'
)
AND LOWER(BTRIM(value, E' \t\r\n\f\013')) IN ('tokenrouter', 'sub2api');

-- Grouped site text takes precedence over the legacy settings. Rename exact
-- brand values only in the display fields, retaining custom copy and review
-- status. Advance the edit revision of changed fields to reject stale editors.
DO $$
DECLARE
    original text;
    content jsonb;
    field_name text;
    field_content jsonb;
    next_field jsonb;
    language_code text;
    translation jsonb;
BEGIN
    SELECT value INTO original FROM settings WHERE key = 'site_texts';
    IF original IS NULL THEN
        RETURN;
    END IF;
    BEGIN
        content := original::jsonb;
    EXCEPTION WHEN invalid_text_representation THEN
        RETURN;
    END;
    IF jsonb_typeof(content) IS DISTINCT FROM 'object' THEN
        RETURN;
    END IF;
    FOREACH field_name IN ARRAY ARRAY['site_name', 'site_title', 'site_subtitle', 'site_share_title']
    LOOP
        field_content := content->field_name;
        IF jsonb_typeof(field_content) IS DISTINCT FROM 'object' THEN
            CONTINUE;
        END IF;
        next_field := field_content;
        IF jsonb_typeof(field_content->'source') = 'string'
            AND LOWER(BTRIM(field_content->>'source', E' \t\r\n\f\013')) IN ('tokenrouter', 'sub2api') THEN
            next_field := jsonb_set(next_field, '{source}', '"GetTok"'::jsonb);
        END IF;
        IF jsonb_typeof(field_content->'translations') = 'object' THEN
            FOR language_code, translation IN SELECT key, value FROM jsonb_each(field_content->'translations')
            LOOP
                IF jsonb_typeof(translation->'value') = 'string'
                    AND LOWER(BTRIM(translation->>'value', E' \t\r\n\f\013')) IN ('tokenrouter', 'sub2api') THEN
                    next_field := jsonb_set(next_field, ARRAY['translations', language_code, 'value'], '"GetTok"'::jsonb);
                END IF;
            END LOOP;
        END IF;
        IF next_field IS DISTINCT FROM field_content THEN
            IF jsonb_typeof(next_field->'revision') = 'number'
                AND next_field->>'revision' ~ '^[0-9]+$'
                AND (next_field->>'revision')::numeric < 9223372036854775807 THEN
                next_field := jsonb_set(next_field, '{revision}', to_jsonb((next_field->>'revision')::bigint + 1));
            END IF;
            content := jsonb_set(content, ARRAY[field_name], next_field);
        END IF;
    END LOOP;
    UPDATE settings SET value = content::text, updated_at = NOW()
    WHERE key = 'site_texts' AND value = original AND content IS DISTINCT FROM original::jsonb;
END $$;
