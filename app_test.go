package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"wechatDataBackup/pkg/wechat"
)

func TestFileLoaderSupportsMacPathsAndRanges(t *testing.T) {
	root := t.TempDir()
	filePath := filepath.Join(root, "User", "wxid_test", "FileStorage", "Voice", "1.mp3")
	if err := os.MkdirAll(filepath.Dir(filePath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("abcdef"), 0600); err != nil {
		t.Fatal(err)
	}
	loader := NewFileLoader(root)
	req := httptest.NewRequest(http.MethodGet, "/User/wxid_test/FileStorage/Voice/1.mp3", nil)
	req.Header.Set("Range", "bytes=1-3")
	res := httptest.NewRecorder()
	loader.ServeHTTP(res, req)
	if res.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusPartialContent)
	}
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "bcd" {
		t.Fatalf("body = %q", body)
	}
}

func TestFileLoaderRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	loader := NewFileLoader(root)
	req := httptest.NewRequest(http.MethodGet, "/../../private", nil)
	res := httptest.NewRecorder()
	loader.ServeHTTP(res, req)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}

func TestResolveExportPathAcceptsLegacySeparators(t *testing.T) {
	root := t.TempDir()
	actual := resolveExportPath(root, `\User\wxid_test\FileStorage\a.jpg`)
	expected := filepath.Join(root, "User", "wxid_test", "FileStorage", "a.jpg")
	if actual != expected {
		t.Fatalf("path = %q, want %q", actual, expected)
	}
}

func TestMissingDatabaseKeyMessage(t *testing.T) {
	for _, test := range []struct {
		name    string
		info    wechat.WeChatInfo
		wantMsg bool
	}{
		{name: "valid key", info: wechat.WeChatInfo{StorageVersion: 4, DBKey: "test"}},
		{name: "missing 3.x key", info: wechat.WeChatInfo{StorageVersion: 3}, wantMsg: true},
		{name: "missing 4.x key", info: wechat.WeChatInfo{StorageVersion: 4}, wantMsg: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			message := missingDatabaseKeyMessage(&test.info)
			if (message != "") != test.wantMsg {
				t.Fatalf("message = %q, wantMsg = %t", message, test.wantMsg)
			}
		})
	}
}
