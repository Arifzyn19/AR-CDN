-- Part yang masih ada di storage padahal file-nya sudah tidak tercatat, karena
-- penghapusannya gagal. Baris dihapus setelah part-nya beres.
CREATE TABLE storage_leftovers (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    driver     TEXT    NOT NULL,
    size       INTEGER NOT NULL,
    sha256     TEXT    NOT NULL,
    metadata   TEXT    NOT NULL CHECK (json_valid(metadata)),
    reason     TEXT    NOT NULL,
    created_at INTEGER NOT NULL
) STRICT;
