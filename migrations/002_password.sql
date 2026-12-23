-- Set only for password-protected files. Lets the link alone show that a password is needed.
ALTER TABLE uploads ADD COLUMN link_hash bytea;
