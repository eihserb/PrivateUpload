CREATE TABLE reports (
  id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  -- No foreign key: a report outlives its file so the operator can see it was dealt with.
  upload_id   text NOT NULL,
  reason      text NOT NULL,
  details     text NOT NULL CHECK (length(details) <= 1000),
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX reports_upload ON reports (upload_id);

CREATE TABLE settings (
  only_row        boolean PRIMARY KEY DEFAULT true CHECK (only_row),
  uploads_paused  boolean NOT NULL DEFAULT false
);
INSERT INTO settings DEFAULT VALUES;
