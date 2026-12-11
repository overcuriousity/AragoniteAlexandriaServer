-- BOOX privacy: per-device allowances for the optional DNS blocker, and the
-- paths tablets request on Alexandria's stand-in for BOOX's data host
-- (method and path only; no query, body or client address).
ALTER TABLE boox_device
  ADD COLUMN allow_firmware boolean NOT NULL DEFAULT false,
  ADD COLUMN allow_shop boolean NOT NULL DEFAULT false;
CREATE TABLE boox_data_path (
  method text NOT NULL CHECK (length(method) BETWEEN 1 AND 10),
  path text NOT NULL CHECK (length(path) <= 200),
  hits bigint NOT NULL DEFAULT 1,
  first_seen timestamptz NOT NULL DEFAULT now(),
  last_seen timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (method, path)
);
