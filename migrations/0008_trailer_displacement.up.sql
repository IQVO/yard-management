-- ADR 0022: the last TrailerDisplacementUnresolved of a trailer, so a repeated
-- closure or retirement pass flags a trailer once per place.
ALTER TABLE trailers
    ADD COLUMN displaced_at TIMESTAMPTZ,
    ADD COLUMN displaced_from TEXT NOT NULL DEFAULT '';
