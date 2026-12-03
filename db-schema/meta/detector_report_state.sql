-- The state that the degradation detector reported to its health channel in the last run, one row per report.
-- The detector compares it with the current state to report only the changes.
CREATE TABLE detector_report_state
(
  report     VARCHAR(255) PRIMARY KEY,
  state      JSONB     NOT NULL,
  updated_at TIMESTAMP NOT NULL DEFAULT now()
);
