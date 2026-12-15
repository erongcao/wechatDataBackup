#include <sqlite3.h>
#include <stdio.h>
#include <stdlib.h>

int main(int argc, char **argv) {
    sqlite3 *db = NULL;
    char *error = NULL;
    if (argc != 2 || sqlite3_open(argv[1], &db) != SQLITE_OK) return 2;
    int reserve = 80;
    if (sqlite3_file_control(db, "main", SQLITE_FCNTL_RESERVE_BYTES, &reserve) != SQLITE_OK) return 3;
    if (sqlite3_exec(db, "PRAGMA page_size=4096; CREATE TABLE messages (id INTEGER PRIMARY KEY, content TEXT);", NULL, NULL, &error) != SQLITE_OK) {
        fprintf(stderr, "%s\n", error);
        return 4;
    }
    sqlite3_exec(db, "BEGIN", NULL, NULL, NULL);
    sqlite3_stmt *stmt = NULL;
    sqlite3_prepare_v2(db, "INSERT INTO messages VALUES (?, ?)", -1, &stmt, NULL);
    for (int i = 1; i <= 120; i++) {
        char text[64];
        snprintf(text, sizeof(text), "synthetic-message-%d", i);
        sqlite3_bind_int(stmt, 1, i);
        sqlite3_bind_text(stmt, 2, text, -1, SQLITE_TRANSIENT);
        if (sqlite3_step(stmt) != SQLITE_DONE) return 5;
        sqlite3_reset(stmt);
    }
    sqlite3_finalize(stmt);
    sqlite3_exec(db, "COMMIT", NULL, NULL, NULL);
    return sqlite3_close(db);
}
