-- Antrean penyalinan file ke storage kedua. Baris dihapus setelah salinannya
-- tercatat di replicas.
CREATE TABLE copy_jobs (
    file_id    INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    driver     TEXT    NOT NULL,
    attempts   INTEGER NOT NULL DEFAULT 0,
    last_error TEXT    NOT NULL DEFAULT '',
    next_at    INTEGER NOT NULL,
    PRIMARY KEY (file_id, driver)
) STRICT, WITHOUT ROWID;

CREATE INDEX copy_jobs_due ON copy_jobs (driver, next_at);
