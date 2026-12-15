package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestDecryptDataBaseSupportsMacAndWindowsPageSizes(t *testing.T) {
	password := bytes.Repeat([]byte{0x42}, keySize)
	for _, pageSize := range []int{1024, 4096} {
		t.Run(fmt.Sprintf("page_%d", pageSize), func(t *testing.T) {
			encrypted, plainFirst, plainSecond := makeTestEncryptedDB(t, pageSize, password)
			source := filepath.Join(t.TempDir(), "Media.db")
			if err := os.WriteFile(source, encrypted, 0600); err != nil {
				t.Fatal(err)
			}
			if !ValidateDataBaseKey(source, password) {
				t.Fatal("valid key was rejected")
			}
			wrongKey := bytes.Repeat([]byte{0x24}, keySize)
			if ValidateDataBaseKey(source, wrongKey) {
				t.Fatal("wrong key was accepted")
			}

			output := filepath.Join(t.TempDir(), "Media.decrypted.db")
			if err := DecryptDataBase(source, password, output); err != nil {
				t.Fatal(err)
			}
			decrypted, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			if len(decrypted) != 2*pageSize {
				t.Fatalf("decrypted size = %d, want %d", len(decrypted), 2*pageSize)
			}
			if !bytes.Equal(decrypted[:16], []byte("SQLite format 3\x00")) {
				t.Fatal("missing SQLite header")
			}
			if !bytes.Equal(decrypted[16:16+len(plainFirst)], plainFirst) {
				t.Fatal("first page was not decrypted correctly")
			}
			secondPage := decrypted[pageSize:]
			if !bytes.Equal(secondPage[:len(plainSecond)], plainSecond) {
				t.Fatal("second page was not decrypted correctly")
			}
		})
	}
}

func makeTestEncryptedDB(t *testing.T, pageSize int, password []byte) ([]byte, []byte, []byte) {
	t.Helper()
	salt := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	key := pbkdf2HMAC(password, salt, defaultIter, keySize)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	macKey := pbkdf2HMAC(key, xorBytes(salt, 0x3a), 2, keySize)
	result := make([]byte, 0, pageSize*2)
	var plainFirst, plainSecond []byte
	for pageNumber := 1; pageNumber <= 2; pageNumber++ {
		page := make([]byte, pageSize)
		iv := bytes.Repeat([]byte{byte(pageNumber + 16)}, 16)
		reserveStart := pageSize - 48
		contentStart := 0
		if pageNumber == 1 {
			copy(page, salt)
			contentStart = 16
		}
		plain := make([]byte, reserveStart-contentStart)
		for i := range plain {
			plain[i] = byte(pageNumber*31 + i)
		}
		if pageNumber == 1 {
			plainFirst = plain
		} else {
			plainSecond = plain
		}
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(page[contentStart:reserveStart], plain)
		copy(page[reserveStart:reserveStart+16], iv)
		mac := hmac.New(sha1.New, macKey)
		mac.Write(page[contentStart : pageSize-32])
		// The page number is part of the MAC input, not the trailing reserve bytes.
		pageNumberBytes := make([]byte, 4)
		binary.LittleEndian.PutUint32(pageNumberBytes, uint32(pageNumber))
		mac.Write(pageNumberBytes)
		copy(page[pageSize-32:pageSize-12], mac.Sum(nil))
		result = append(result, page...)
	}
	return result, plainFirst, plainSecond
}
