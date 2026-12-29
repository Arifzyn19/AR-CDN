-- Sesi panel. credential adalah sidik jari hash password saat login, supaya
-- semua sesi gugur begitu password diganti.
CREATE TABLE sessions (
    hash       TEXT    PRIMARY KEY,
    credential TEXT    NOT NULL,
    expires_at INTEGER NOT NULL
) STRICT, WITHOUT ROWID;
