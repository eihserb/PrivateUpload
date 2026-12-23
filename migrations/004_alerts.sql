-- Remembers which reports the operator has been told about, across restarts and failed sends.
ALTER TABLE reports ADD COLUMN alerted boolean NOT NULL DEFAULT false;
