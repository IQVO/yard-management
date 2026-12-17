DROP INDEX IF EXISTS idx_trailers_displaced;
ALTER TABLE trailers
    DROP COLUMN displaced_from,
    DROP COLUMN displaced_at;
