-- Canvases created by the standalone "Add PR feedback" action were saved
-- without the factory app template metadata, so runs on them got no factory
-- context and never showed up in stage run history.
--
-- Part 1 stamps the trigger node of those canvases the way the factory
-- configuration flow always has, so future runs get their context.
-- Part 2 backfills the context of runs created while the stamp was missing,
-- using the same values CanvasRun.BeforeCreate derives for these canvases:
-- stage "verify" from the "pr-feedback:" template, the line's stage name when
-- one matches, and an "Automatic" trigger, which is what their trigger
-- components resolve to.
WITH targets AS (
    SELECT
        canvas_id,
        CASE WHEN source = 'pull-request-checks' THEN 'on-pull-request' ELSE 'on-pr-comment' END AS trigger_node_id,
        CASE WHEN source = 'pull-request-checks' THEN 'pr-feedback:checks' ELSE 'pr-feedback:discussion' END AS template_id
    FROM factory_pr_feedback_handlers
),
repaired AS (
    SELECT
        v.id AS version_id,
        jsonb_agg(
            CASE
                WHEN e.n->>'id' <> t.trigger_node_id THEN
                    e.n
                WHEN e.n->'metadata' IS NULL THEN
                    jsonb_set(
                        e.n,
                        '{metadata}',
                        jsonb_build_object('factoryTemplate', jsonb_build_object('id', t.template_id, 'version', 1))
                    )
                ELSE
                    jsonb_set(
                        e.n,
                        ARRAY['metadata', 'factoryTemplate'],
                        jsonb_build_object('id', t.template_id, 'version', 1)
                    )
            END
            ORDER BY e.ord
        ) AS nodes
    FROM workflow_versions v
    JOIN targets t ON t.canvas_id = v.workflow_id
    CROSS JOIN LATERAL jsonb_array_elements(v.nodes) WITH ORDINALITY AS e(n, ord)
    GROUP BY v.id
)
UPDATE workflow_versions v
SET nodes = r.nodes
FROM repaired r
WHERE v.id = r.version_id;

UPDATE workflow_runs r
SET factory_context = jsonb_build_object(
    'factoryId', w.factory_id::text,
    'stageKey', stage.key,
    'stageName', stage.name,
    'automationName', w.name,
    'templateId', t.template_id,
    'trigger', 'Automatic'
)
FROM targets t
JOIN workflows w ON w.id = t.canvas_id
CROSS JOIN LATERAL (
    SELECT
        COALESCE(NULLIF(w.display_column_key, ''), 'verify') AS key,
        COALESCE(
            (
                SELECT s->>'name'
                FROM factory_lines l
                CROSS JOIN LATERAL jsonb_array_elements(COALESCE(l.stages, '[]'::jsonb)) s
                WHERE l.factory_id = w.factory_id
                  AND s->>'key' = COALESCE(NULLIF(w.display_column_key, ''), 'verify')
                ORDER BY l.created_at DESC, l.id DESC
                LIMIT 1
            ),
            COALESCE(NULLIF(w.display_column_key, ''), 'verify')
        ) AS name
) AS stage
WHERE r.workflow_id = t.canvas_id
  AND w.factory_id IS NOT NULL
  AND r.parent_run_id IS NULL
  AND r.factory_context IS NULL;
