//go:build darwin

package wechat

import (
	"encoding/hex"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/shirou/gopsutil/v3/process"
)

var darwinKeyCache = struct {
	sync.Mutex
	keys map[string]string
}{keys: make(map[string]string)}

// GetWeChatAllInfo discovers WeChat 3.x account directories on macOS. WeChat 4.x
// uses the incompatible db_storage schema and is intentionally not misreported
// as a legacy account.
func GetWeChatAllInfo() *WeChatInfoList {
	list := &WeChatInfoList{Info: make([]WeChatInfo, 0)}
	home, err := os.UserHomeDir()
	if err != nil {
		log.Println("UserHomeDir:", err)
		return list
	}

	containerData := filepath.Join(home, "Library", "Containers", "com.tencent.xinWeChat", "Data")
	roots := []string{
		filepath.Join(containerData, "Library", "Application Support", "com.tencent.xinWeChat"),
		filepath.Join(home, "Library", "Application Support", "com.tencent.xinWeChat"),
	}
	seen := make(map[string]bool)
	for _, root := range roots {
		discoverDarwinAccounts(root, seen, list)
	}

	pid := darwinWeChatPID()
	version := darwinWeChatVersion()
	for i := range list.Info {
		list.Info[i].ProcessID = pid
		list.Info[i].Version = version
		list.Info[i].Is64Bits = runtime.GOARCH == "arm64" || runtime.GOARCH == "amd64"
		list.Info[i].DBKey = GetWeChatKey(&list.Info[i])
	}
	sort.Slice(list.Info, func(i, j int) bool { return list.Info[i].AcountName < list.Info[j].AcountName })
	list.Total = len(list.Info)
	return list
}

func discoverDarwinAccounts(root string, seen map[string]bool, list *WeChatInfoList) {
	if _, err := os.Stat(root); err != nil {
		return
	}
	root = filepath.Clean(root)
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		depth := 0
		if rel != "." {
			depth = len(strings.Split(rel, string(filepath.Separator)))
		}
		if depth > 4 {
			return filepath.SkipDir
		}
		if entry.Name() != "Msg" {
			return nil
		}
		accountPath := filepath.Dir(path)
		if _, err := os.Stat(filepath.Join(path, "MicroMsg.db")); err != nil {
			return filepath.SkipDir
		}
		accountPath, _ = filepath.Abs(accountPath)
		if !seen[accountPath] {
			seen[accountPath] = true
			list.Info = append(list.Info, WeChatInfo{
				FilePath:   accountPath,
				AcountName: filepath.Base(accountPath),
			})
		}
		return filepath.SkipDir
	})
}

func darwinWeChatPID() uint32 {
	processes, err := process.Processes()
	if err != nil {
		return 0
	}
	for _, item := range processes {
		name, err := item.Name()
		if err == nil && (name == "WeChat" || name == "Weixin") {
			return uint32(item.Pid)
		}
	}
	return 0
}

func darwinWeChatVersion() string {
	for _, app := range []string{"/Applications/WeChat.app", "/Applications/Weixin.app"} {
		plist := filepath.Join(app, "Contents", "Info.plist")
		if _, err := os.Stat(plist); err != nil {
			continue
		}
		output, err := exec.Command("defaults", "read", plist, "CFBundleShortVersionString").Output()
		if err == nil {
			return strings.TrimSpace(string(output))
		}
	}
	return "3.x"
}

// GetWeChatKey accepts WECHAT_DB_KEY for automation and otherwise displays a
// native macOS password prompt. Keys remain in memory and are never persisted.
func GetWeChatKey(info *WeChatInfo) string {
	darwinKeyCache.Lock()
	key := darwinKeyCache.keys[info.FilePath]
	darwinKeyCache.Unlock()
	if key != "" {
		return key
	}

	key = strings.TrimSpace(os.Getenv("WECHAT_DB_KEY"))
	if key == "" {
		script := `on run argv
set accountName to item 1 of argv
set promptText to "账号 " & accountName & " 的 64 位数据库密钥。密钥仅保存在本次运行内存中。"
set dialogResult to display dialog promptText default answer "" with hidden answer buttons {"取消", "使用此密钥"} default button "使用此密钥" with title "wechatDataBackup for macOS"
return text returned of dialogResult
end run`
		output, err := exec.Command("osascript", "-e", script, info.AcountName).Output()
		if err != nil {
			log.Println("database key prompt cancelled:", err)
			return ""
		}
		key = strings.TrimSpace(string(output))
	}
	rawKey, err := hex.DecodeString(key)
	if err != nil || len(rawKey) != keySize {
		log.Println("invalid database key: expected 64 hexadecimal characters")
		return ""
	}
	mediaDB := filepath.Join(info.FilePath, "Msg", "Media.db")
	if _, err := os.Stat(mediaDB); err != nil {
		mediaDB = filepath.Join(info.FilePath, "Msg", "MicroMsg.db")
	}
	if !ValidateDataBaseKey(mediaDB, rawKey) {
		log.Println("database key validation failed:", mediaDB)
		return ""
	}

	darwinKeyCache.Lock()
	darwinKeyCache.keys[info.FilePath] = key
	darwinKeyCache.Unlock()
	return key
}
