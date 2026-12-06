-- +goose Up
CREATE TABLE app.worker_heartbeats (
  id      text PRIMARY KEY,                  -- worker instance id
  beat_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE app.worker_heartbeats;
