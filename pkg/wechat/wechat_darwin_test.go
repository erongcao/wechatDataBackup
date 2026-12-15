//go:build darwin

package wechat

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoverDarwinV4Accounts(t *testing.T) {
	root := t.TempDir()
	accountPath := filepath.Join(root, "wxid_test_ab12")
	for _, name := range []string{"session/session.db", "contact/contact.db", "message/message_0.db"} {
		path := filepath.Join(accountPath, "db_storage", name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("encrypted"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	list := &WeChatInfoList{Info: make([]WeChatInfo, 0)}
	discoverDarwinV4Accounts(root, make(map[string]bool), list)
	if len(list.Info) != 1 {
		t.Fatalf("found %d accounts, want 1", len(list.Info))
	}
	if list.Info[0].StorageVersion != 4 || list.Info[0].FilePath != accountPath {
		t.Fatalf("unexpected account: %+v", list.Info[0])
	}
}

func TestGetWeChatKeyV4DoesNotPrompt(t *testing.T) {
	t.Setenv("WECHAT_DB_KEY", "")
	info := &WeChatInfo{StorageVersion: 4}
	if key := GetWeChatKey(info); key != "" {
		t.Fatalf("key = %q, want empty", key)
	}
}

func TestDiscoverDarwinAccounts(t *testing.T) {
	root := t.TempDir()
	msgPath := filepath.Join(root, "2.0b4.0.9", "wxid_test", "Msg")
	if err := os.MkdirAll(msgPath, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(msgPath, "MicroMsg.db"), []byte("encrypted"), 0600); err != nil {
		t.Fatal(err)
	}
	list := &WeChatInfoList{Info: make([]WeChatInfo, 0)}
	discoverDarwinAccounts(root, make(map[string]bool), list)
	if len(list.Info) != 1 {
		t.Fatalf("found %d accounts, want 1", len(list.Info))
	}
	if list.Info[0].AcountName != "wxid_test" {
		t.Fatalf("account = %q", list.Info[0].AcountName)
	}
	if list.Info[0].FilePath != filepath.Dir(msgPath) {
		t.Fatalf("path = %q", list.Info[0].FilePath)
	}

	// A second scan must not create a duplicate account.
	discoverDarwinAccounts(root, map[string]bool{filepath.Dir(msgPath): true}, list)
	if len(list.Info) != 1 {
		t.Fatal("duplicate account discovered")
	}
}
