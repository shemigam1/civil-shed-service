-- Baseline: intentionally empty. It gives goose a starting version and keeps
-- the //go:embed pattern in migrations.go matching at least one file.
-- Put the real schema in the next migration (make migrations/new name=...).

-- +goose Up

-- +goose Down
