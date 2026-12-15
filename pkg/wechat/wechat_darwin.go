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

// GetWeChatAllInfo discovers WeChat 3.x and 4.x account directories on macOS.
// StorageVersion is kept internal so the exporter and data provider can select
// the appropriate SQLCipher profile and schema.
func GetWeChatAllInfo() *WeChatInfoList {
	log.Println("Discover WeChat accounts")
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
	v4Root := filepath.Join(containerData, "Documents", "xwechat_files")
	if err := discoverDarwinV4Accounts(v4Root, seen, list); err != nil {
		log.Println("WeChat 4.x account root unavailable:", err)
		if os.IsPermission(err) {
			list.Error = "macOS 未授权读取微信数据。请在“系统设置 → 隐私与安全性 → 完全磁盘访问权限”中允许 wechatDataBackup，然后重新打开应用。"
		} else if !os.IsNotExist(err) {
			list.Error = "读取微信 4.x 数据目录失败：" + err.Error()
		}
	}
	for _, root := range roots {
		discoverDarwinAccounts(root, seen, list)
	}

	pid := darwinWeChatPID()
	version := darwinWeChatVersion()
	log.Printf("WeChat discovery: %d account directories, pid=%d, version=%s", len(list.Info), pid, version)
	v4KeyMissing := false
	for i := range list.Info {
		list.Info[i].ProcessID = pid
		list.Info[i].Version = version
		list.Info[i].Is64Bits = runtime.GOARCH == "arm64" || runtime.GOARCH == "amd64"
		list.Info[i].DBKey = GetWeChatKey(&list.Info[i])
		if list.Info[i].StorageVersion == 4 && list.Info[i].DBKey == "" {
			v4KeyMissing = true
		}
	}
	if v4KeyMissing {
		list.Error = "已发现微信 4.x 账号，但当前版本无法自动获取数据库密钥，真实解密导出尚未支持。无需输入微信密码；微信 3.x 仍可使用手工密钥。"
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

func discoverDarwinV4Accounts(root string, seen map[string]bool, list *WeChatInfoList) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	candidates, missingSession, missingContact := 0, 0, 0
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		candidates++
		accountPath, err := filepath.Abs(filepath.Join(root, entry.Name()))
		if err != nil || seen[accountPath] {
			continue
		}
		storagePath := filepath.Join(accountPath, "db_storage")
		if _, err := os.Stat(filepath.Join(storagePath, "session", "session.db")); err != nil {
			missingSession++
			continue
		}
		if _, err := os.Stat(filepath.Join(storagePath, "contact", "contact.db")); err != nil {
			missingContact++
			continue
		}
		seen[accountPath] = true
		list.Info = append(list.Info, WeChatInfo{
			FilePath:       accountPath,
			AcountName:     entry.Name(),
			StorageVersion: 4,
		})
	}
	log.Printf("WeChat 4.x discovery: %d directories, %d without session, %d without contact", candidates, missingSession, missingContact)
	return nil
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

// GetWeChatKey accepts WECHAT_DB_KEY for automation. WeChat 3.x otherwise uses
// a native macOS password prompt. WeChat 4.x never prompts for a single account
// key because current versions may use independently encrypted databases.
// Keys remain in memory and are never persisted.
func GetWeChatKey(info *WeChatInfo) string {
	darwinKeyCache.Lock()
	key := darwinKeyCache.keys[info.FilePath]
	darwinKeyCache.Unlock()
	if key != "" {
		return key
	}

	key = strings.TrimSpace(os.Getenv("WECHAT_DB_KEY"))
	if key == "" && info.StorageVersion == 4 {
		return ""
	}
	if key == "" {
		key = strings.TrimSpace(promptDarwinKey(info.AcountName))
		if key == "" {
			log.Println("database key prompt cancelled or empty")
			return ""
		}
	}
	rawKey, err := hex.DecodeString(key)
	if err != nil || len(rawKey) != keySize {
		log.Println("invalid database key: expected 64 hexadecimal characters")
		return ""
	}
	mediaDB := filepath.Join(info.FilePath, "Msg", "Media.db")
	valid := false
	if info.StorageVersion == 4 {
		mediaDB = filepath.Join(info.FilePath, "db_storage", "session", "session.db")
		if _, err := os.Stat(mediaDB); err != nil {
			mediaDB = filepath.Join(info.FilePath, "db_storage", "contact", "contact.db")
		}
		valid = ValidateDataBaseKeyV4(mediaDB, rawKey)
	} else {
		if _, err := os.Stat(mediaDB); err != nil {
			mediaDB = filepath.Join(info.FilePath, "Msg", "MicroMsg.db")
		}
		valid = ValidateDataBaseKey(mediaDB, rawKey)
	}
	if !valid {
		log.Println("database key validation failed")
		return ""
	}

	darwinKeyCache.Lock()
	darwinKeyCache.keys[info.FilePath] = key
	darwinKeyCache.Unlock()
	return key
}
