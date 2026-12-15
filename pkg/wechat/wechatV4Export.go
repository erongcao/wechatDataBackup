package wechat

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func exportWeChatV4AllData(info WeChatInfo, expPath string, progress chan<- string) {
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat 4.x DateBase start\", \"progress\": 1}"
	key, err := hex.DecodeString(info.DBKey)
	if err != nil || len(key) != keySize {
		progress <- "{\"status\":\"error\", \"result\":\"invalid WeChat 4.x database key\"}"
		return
	}
	sourceRoot := filepath.Join(info.FilePath, "db_storage")
	err = filepath.WalkDir(sourceRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".db") {
			return nil
		}
		rel, err := filepath.Rel(sourceRoot, path)
		if err != nil {
			return err
		}
		target := filepath.Join(expPath, "db_storage", rel)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		if isPlainSQLiteFile(path) {
			_, err = copyFile(path, target)
		} else {
			err = DecryptDataBaseV4(path, key, target)
		}
		if err != nil {
			return fmt.Errorf("decrypt %s: %w", rel, err)
		}
		return nil
	})
	if err != nil {
		progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":%q}", err.Error())
		return
	}
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat 4.x media\", \"progress\": 70}"
	if err := copyV4Media(info.FilePath, expPath); err != nil {
		progress <- fmt.Sprintf("{\"status\":\"error\", \"result\":%q}", err.Error())
		return
	}
	progress <- "{\"status\":\"processing\", \"result\":\"export WeChat 4.x end\", \"progress\": 100}"
}

func isPlainSQLiteFile(path string) bool {
	fp, err := os.Open(path)
	if err != nil {
		return false
	}
	defer fp.Close()
	header := make([]byte, 16)
	if _, err := fp.Read(header); err != nil {
		return false
	}
	return string(header) == "SQLite format 3\x00"
}

func copyV4Media(sourceAccount, exportAccount string) error {
	sourceRoot := filepath.Join(sourceAccount, "msg")
	if _, err := os.Stat(sourceRoot); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return filepath.WalkDir(sourceRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(sourceAccount, path)
		if err != nil {
			return err
		}
		target := filepath.Join(exportAccount, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		_, err = copyFile(path, target)
		return err
	})
}
