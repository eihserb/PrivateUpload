CREATE TABLE uploads (
  id              text PRIMARY KEY,
  state           text NOT NULL DEFAULT 'uploading' CHECK (state IN ('uploading', 'ready', 'deleting')),
  size            bigint NOT NULL CHECK (size >= 0),
  chunks          integer NOT NULL CHECK (chunks > 0),
  meta            bytea NOT NULL,
  access_hash     bytea NOT NULL,
  delete_hash     bytea NOT NULL,
  upload_hash     bytea,
  downloads_left  integer NOT NULL CHECK (downloads_left >= 0),
  ttl_seconds     integer NOT NULL CHECK (ttl_seconds BETWEEN 60 AND 604800),
  -- While uploading this is the deadline to finish; once ready, the end of life.
  expires_at      timestamptz NOT NULL,
  -- Latest end of any open download session.
  sessions_until  timestamptz NOT NULL DEFAULT '-infinity'
);
CREATE INDEX uploads_expiry ON uploads (expires_at);

CREATE TABLE sessions (
  token_hash  bytea PRIMARY KEY,
  upload_id   text NOT NULL REFERENCES uploads (id) ON DELETE CASCADE,
  expires_at  timestamptz NOT NULL
);
CREATE INDEX sessions_upload ON sessions (upload_id);
