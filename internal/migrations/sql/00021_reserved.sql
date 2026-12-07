-- +goose Up
-- Reserved: kept so migration versions stay contiguous (the email outbox
-- needed only 00020).
SELECT 1;

-- +goose Down
SELECT 1;
