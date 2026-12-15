package wechat

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestWechatV4ExportDecryptsDatabasesAndCopiesMedia(t *testing.T) {
	password := []byte("0123456789abcdef0123456789abcdef")
	encrypted, _ := makeTestEncryptedV4SQLite(t, password)
	account := filepath.Join(t.TempDir(), "wxid_export_ab12")
	for _, name := range []string{"session/session.db", "contact/contact.db"} {
		target := filepath.Join(account, "db_storage", name)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if _, err := copyFile(encrypted, target); err != nil {
			t.Fatal(err)
		}
	}

	media := []byte{0x00, 0x01, 0x7f, 0x80, 0xff}
	mediaPath := filepath.Join(account, "msg", "attach", "a.bin")
	if err := os.MkdirAll(filepath.Dir(mediaPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mediaPath, media, 0600); err != nil {
		t.Fatal(err)
	}

	exportRoot := filepath.Join(t.TempDir(), "exported")
	progress := make(chan string, 8)
	ExportWeChatAllData(WeChatInfo{
		FilePath:       account,
		AcountName:     "wxid_export_ab12",
		DBKey:          hex.EncodeToString(password),
		StorageVersion: 4,
	}, exportRoot, progress)
	var events []struct {
		Status   string `json:"status"`
		Result   string `json:"result"`
		Progress int    `json:"progress"`
	}
	for message := range progress {
		var event struct {
			Status   string `json:"status"`
			Result   string `json:"result"`
			Progress int    `json:"progress"`
		}
		if err := json.Unmarshal([]byte(message), &event); err != nil {
			t.Fatalf("invalid progress event %q: %v", message, err)
		}
		if event.Status == "error" {
			t.Fatalf("export failed: %s", event.Result)
		}
		events = append(events, event)
	}
	if len(events) == 0 || events[len(events)-1].Progress != 100 {
		t.Fatalf("export did not finish: %+v", events)
	}

	for _, name := range []string{"session/session.db", "contact/contact.db"} {
		path := filepath.Join(exportRoot, "db_storage", name)
		if !isPlainSQLiteFile(path) {
			t.Fatalf("%s is not a decrypted SQLite database", name)
		}
		db, err := sql.Open("sqlite3", path+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM messages").Scan(&count); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		if count != 120 {
			t.Fatalf("%s contains %d records, want 120", name, count)
		}
	}

	copiedMedia, err := os.ReadFile(filepath.Join(exportRoot, "msg", "attach", "a.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(copiedMedia, media) {
		t.Fatalf("copied media differs: got %v, want %v", copiedMedia, media)
	}
}
