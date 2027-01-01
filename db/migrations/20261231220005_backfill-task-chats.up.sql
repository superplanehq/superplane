INSERT INTO task_chats (
    organization_id,
    factory_id,
    work_order_id,
    state,
    wait_state,
    wait_kind,
    created_at,
    updated_at
)
SELECT
    organization_id,
    factory_id,
    id,
    'idle',
    '',
    '',
    now(),
    now()
FROM factory_work_orders
ON CONFLICT (work_order_id) DO NOTHING;
