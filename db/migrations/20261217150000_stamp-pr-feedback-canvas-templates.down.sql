-- Remove the template stamp the up migration added to PR feedback canvases.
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
                WHEN e.n->>'id' <> t.trigger_node_id
                    OR e.n->'metadata'->'factoryTemplate'->>'id' <> t.template_id THEN
                    e.n
                ELSE
                    jsonb_set(e.n, '{metadata}', COALESCE(e.n->'metadata', '{}'::jsonb) - 'factoryTemplate')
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
