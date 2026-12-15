package wechat

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/pbkdf2"
)

const (
	wechatV4PageSize = 4096
	wechatV4Iter     = 256000
	wechatV4SaltSize = 16
	wechatV4IVSize   = 16
	wechatV4MACSize  = 64
	wechatV4Reserve  = wechatV4IVSize + wechatV4MACSize
)

var errInvalidV4Key = errors.New("incorrect WeChat 4.x key or unsupported SQLCipher 4 layout")

// ValidateDataBaseKeyV4 accepts either a 32-byte account password or an
// already-derived 32-byte SQLCipher encryption key. It only reads page one.
func ValidateDataBaseKeyV4(path string, password []byte) bool {
	firstPage, err := readV4FirstPage(path)
	if err != nil {
		return false
	}
	for _, key := range v4KeyCandidates(firstPage[:wechatV4SaltSize], password) {
		if validateV4Page(firstPage, 1, key, firstPage[:wechatV4SaltSize]) == nil {
			return true
		}
	}
	return false
}

// DecryptDataBaseV4 converts a WeChat 4.x SQLCipher 4 database to ordinary
// SQLite without modifying the source. Every page is authenticated before the
// completed output atomically replaces expPath.
func DecryptDataBaseV4(path string, password []byte, expPath string) error {
	firstPage, err := readV4FirstPage(path)
	if err != nil {
		return err
	}
	var lastErr error
	for _, key := range v4KeyCandidates(firstPage[:wechatV4SaltSize], password) {
		if err := validateV4Page(firstPage, 1, key, firstPage[:wechatV4SaltSize]); err != nil {
			lastErr = err
			continue
		}
		if err := decryptV4WithKey(path, key, firstPage[:wechatV4SaltSize], expPath); err != nil {
			return err
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errInvalidV4Key
	}
	return lastErr
}

func v4KeyCandidates(salt, password []byte) [][]byte {
	if len(password) != keySize || len(salt) != wechatV4SaltSize {
		return nil
	}
	// Raw encryption keys are common in WeChat 4.x key manifests. If that does
	// not authenticate, interpret the input as the account password instead.
	return [][]byte{
		password,
		pbkdf2.Key(password, salt, wechatV4Iter, keySize, sha512.New),
	}
}

func readV4FirstPage(path string) ([]byte, error) {
	fp, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer fp.Close()
	page := make([]byte, wechatV4PageSize)
	if _, err := io.ReadFull(fp, page); err != nil {
		return nil, fmt.Errorf("read WeChat 4.x database header: %w", err)
	}
	if string(page[:15]) == "SQLite format 3" {
		return nil, fmt.Errorf("%s is already a plain SQLite database", path)
	}
	return page, nil
}

func validateV4Page(page []byte, pageNumber int, key, salt []byte) error {
	if len(page) != wechatV4PageSize || len(key) != keySize || pageNumber < 1 {
		return errInvalidV4Key
	}
	contentStart := 0
	if pageNumber == 1 {
		contentStart = wechatV4SaltSize
	}
	reserveStart := wechatV4PageSize - wechatV4Reserve
	macKey := pbkdf2.Key(key, xorBytes(salt, 0x3a), 2, keySize, sha512.New)
	mac := hmac.New(sha512.New, macKey)
	_, _ = mac.Write(page[contentStart : reserveStart+wechatV4IVSize])
	var number [4]byte
	binary.LittleEndian.PutUint32(number[:], uint32(pageNumber))
	_, _ = mac.Write(number[:])
	if !hmac.Equal(mac.Sum(nil), page[reserveStart+wechatV4IVSize:]) {
		return errInvalidV4Key
	}
	return nil
}

func decryptV4WithKey(path string, key, salt []byte, expPath string) (resultErr error) {
	fp, err := os.Open(path)
	if err != nil {
		return err
	}
	defer fp.Close()
	stat, err := fp.Stat()
	if err != nil {
		return err
	}
	if stat.Size() == 0 || stat.Size()%wechatV4PageSize != 0 {
		return fmt.Errorf("invalid WeChat 4.x database size %d", stat.Size())
	}
	if err := os.MkdirAll(filepath.Dir(expPath), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(expPath+".v4tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		if removeErr := os.Remove(expPath + ".v4tmp"); removeErr != nil {
			return removeErr
		}
		out, err = os.OpenFile(expPath+".v4tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	}
	if err != nil {
		return err
	}
	tmpPath := out.Name()
	closed := false
	defer func() {
		if !closed {
			if closeErr := out.Close(); resultErr == nil && closeErr != nil {
				resultErr = closeErr
			}
		}
		if resultErr != nil {
			_ = os.Remove(tmpPath)
		}
	}()

	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	page := make([]byte, wechatV4PageSize)
	zeroReserve := make([]byte, wechatV4Reserve)
	for pageNumber := 1; ; pageNumber++ {
		n, readErr := io.ReadFull(fp, page)
		if readErr == io.EOF && n == 0 {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read page %d: got %d of %d bytes: %w", pageNumber, n, wechatV4PageSize, readErr)
		}
		if err := validateV4Page(page, pageNumber, key, salt); err != nil {
			return fmt.Errorf("authenticate page %d: %w", pageNumber, err)
		}
		contentStart := 0
		if pageNumber == 1 {
			contentStart = wechatV4SaltSize
			if _, err := out.Write([]byte("SQLite format 3\x00")); err != nil {
				return err
			}
		}
		reserveStart := wechatV4PageSize - wechatV4Reserve
		iv := page[reserveStart : reserveStart+wechatV4IVSize]
		decrypted := make([]byte, reserveStart-contentStart)
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(decrypted, page[contentStart:reserveStart])
		if _, err := out.Write(decrypted); err != nil {
			return err
		}
		if _, err := out.Write(zeroReserve); err != nil {
			return err
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	closeErr := out.Close()
	closed = true
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(tmpPath, expPath); err != nil {
		return err
	}
	return nil
}
