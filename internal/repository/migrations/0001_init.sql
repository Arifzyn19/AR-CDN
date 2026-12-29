-- Semua waktu disimpan sebagai Unix milidetik.

CREATE TABLE folders (
    id         INTEGER PRIMARY KEY,
    name       TEXT    NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE files (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    public_id  TEXT    NOT NULL UNIQUE,
    name       TEXT    NOT NULL,
    mime       TEXT    NOT NULL,
    size       INTEGER NOT NULL CHECK (size > 0),
    sha256     TEXT    NOT NULL,
    folder_id  INTEGER REFERENCES folders (id) ON DELETE SET NULL,
    status     TEXT    NOT NULL CHECK (status IN ('ready', 'deleting')),
    created_at INTEGER NOT NULL
) STRICT;

-- Hanya file aktif yang harus unik, supaya file yang penghapusannya tertunda
-- tidak menghalangi upload ulang.
CREATE UNIQUE INDEX files_sha256_ready ON files (sha256) WHERE status = 'ready';
CREATE INDEX files_folder ON files (folder_id);

CREATE TABLE replicas (
    id         INTEGER PRIMARY KEY,
    file_id    INTEGER NOT NULL REFERENCES files (id) ON DELETE CASCADE,
    driver     TEXT    NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (file_id, driver)
) STRICT;

CREATE TABLE parts (
    replica_id INTEGER NOT NULL REFERENCES replicas (id) ON DELETE CASCADE,
    part_index INTEGER NOT NULL CHECK (part_index >= 0),
    size       INTEGER NOT NULL CHECK (size > 0),
    sha256     TEXT    NOT NULL,
    metadata   TEXT    NOT NULL CHECK (json_valid(metadata)),
    PRIMARY KEY (replica_id, part_index)
) STRICT;

CREATE TABLE api_tokens (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    name       TEXT    NOT NULL,
    hash       TEXT    NOT NULL UNIQUE,
    created_at INTEGER NOT NULL,
    revoked_at INTEGER
) STRICT;
