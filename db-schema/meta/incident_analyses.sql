-- The LLM analyses IJ Perf runs as investigations of Detective's quality incidents: one analysis per investigation,
-- so a redelivered request does not start a second one, and a finished analysis knows whom to report to.
CREATE TABLE IF NOT EXISTS incident_analyses
(
  investigation_id VARCHAR(160) PRIMARY KEY,
  analysis_id      INTEGER      NOT NULL UNIQUE,
  incident_key     VARCHAR(32)  NOT NULL,
  created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW()
);
