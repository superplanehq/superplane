\set ON_ERROR_STOP on

-- Run only against a disposable development workspace. No credential is seeded.
BEGIN;
SELECT organization_id AS org FROM factories WHERE id = :'factory_id'::uuid AND deleted_at IS NULL \gset
SELECT id AS owner FROM users WHERE id = :'member_id'::uuid AND organization_id = :'org'::uuid AND deleted_at IS NULL \gset
SELECT gen_random_uuid() AS canvas, gen_random_uuid() AS version, gen_random_uuid() AS fleet \gset

UPDATE organizations SET enabled_experimental_features = enabled_experimental_features || '["cursor"]'::jsonb
WHERE id = :'org'::uuid AND NOT enabled_experimental_features ? 'cursor';

INSERT INTO runner_fleets (id, scope_type, slug, enabled, spec, runner_version)
SELECT :'fleet'::uuid, 'installation', 'cursor-pilot-amd64', true, spec, 'dev'
FROM runner_fleets WHERE slug = 'e1-large-amd64' AND scope_type = 'installation' AND deleted_at IS NULL;

INSERT INTO workflows (id, organization_id, name, live_version_id, factory_id, created_by, created_at, updated_at)
VALUES (:'canvas'::uuid, :'org'::uuid, 'Cursor pilot', :'version'::uuid, :'factory_id'::uuid, :'owner'::uuid, now(), now());

INSERT INTO workflow_nodes (workflow_id, node_id, name, state, type, ref, configuration, created_at, updated_at)
VALUES
  (:'canvas'::uuid, 'start', 'Start', 'ready', 'trigger', '{"trigger":{"name":"onRun"}}', '{}', now(), now()),
  (:'canvas'::uuid, 'cursor', 'Run Cursor', 'ready', 'component', '{"component":{"name":"runnerCursor"}}',
   jsonb_build_object('machineType', 'cursor-pilot-amd64', 'workingDirectory', 'repo',
     'skipRepositoryCheckout', true, 'skipSetupCommands', true, 'executionTimeoutSeconds', 300,
     'steps', jsonb_build_array(
       jsonb_build_object('type','bash','name','Create fixture','workingDirectory','.',
         'command',$bash$mkdir -p repo; git -C repo init -q; printf 'before\n' > repo/pilot.txt$bash$),
       jsonb_build_object('type','prompt','name','Edit fixture',
         'prompt','Replace the content of pilot.txt with cursor-pilot. Make the edit in the file.'),
       jsonb_build_object('type','bash','name','Verify edit',
         'command',$bash$test "$(cat pilot.txt)" = cursor-pilot && git status --short && cat pilot.txt$bash$),
       jsonb_build_object('type','prompt','name','Verify continuation',
         'prompt','Read pilot.txt and report its exact contents. Do not change the file.'))), now(), now());

INSERT INTO workflow_versions (id, workflow_id, owner_id, nodes, edges, created_at, updated_at)
SELECT :'version'::uuid, :'canvas'::uuid, :'owner'::uuid,
       jsonb_agg(jsonb_build_object('id', node_id, 'name', name, 'type', type, 'ref', ref,
         'configuration', configuration, 'position', jsonb_build_object('x', 0, 'y', 0))),
       '[{"source_id":"start","target_id":"cursor","channel":"default"}]', now(), now()
FROM workflow_nodes WHERE workflow_id = :'canvas'::uuid;

INSERT INTO factory_lines (organization_id, factory_id, name, steps)
VALUES (:'org'::uuid, :'factory_id'::uuid, 'Cursor pilot',
  jsonb_build_array(jsonb_build_object('type','runApp','app_id',:'canvas','entrypoint','start')));

COMMIT;
SELECT json_build_object('factory_id', :'factory_id', 'fleet_id', :'fleet', 'runner_version', 'dev',
                         'canvas_versions', json_build_array(:'version')) AS cursor_pilot;
