CREATE TABLE merge_confidence_publications (
  run_id uuid NOT NULL REFERENCES workflow_runs(id) ON DELETE CASCADE,
  pull_request_id uuid NOT NULL REFERENCES factory_pull_requests(id) ON DELETE CASCADE,
  overall_score double precision NOT NULL,
  overall_level text NOT NULL,
  PRIMARY KEY (run_id, pull_request_id)
);

CREATE INDEX idx_merge_confidence_publications_pull_request_id
  ON merge_confidence_publications (pull_request_id);
