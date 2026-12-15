package wechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha512"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/pbkdf2"
)

func TestDecryptDataBaseV4AcceptsPasswordAndRawKey(t *testing.T) {
	password := []byte("0123456789abcdef0123456789abcdef")
	source, rawKey := makeTestEncryptedV4SQLite(t, password)
	if ValidateDataBaseKeyV4(source, []byte("ffffffffffffffffffffffffffffffff")) {
		t.Fatal("wrong password was accepted")
	}

	for _, test := range []struct {
		name string
		key  []byte
	}{
		{name: "account_password", key: password},
		{name: "raw_encryption_key", key: rawKey},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !ValidateDataBaseKeyV4(source, test.key) {
				t.Fatal("valid key was rejected")
			}
			output := filepath.Join(t.TempDir(), "decrypted.db")
			if err := DecryptDataBaseV4(source, test.key, output); err != nil {
				t.Fatal(err)
			}
			decrypted, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			plain, err := os.ReadFile(filepath.Join(filepath.Dir(source), "plain.db"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(decrypted, plain) {
				for i := range plain {
					if decrypted[i] != plain[i] {
						t.Fatalf("round trip differs at byte %d: got %02x want %02x", i, decrypted[i], plain[i])
					}
				}
				t.Fatal("round trip differs")
			}
			db, err := sql.Open("sqlite3", output+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var pageSize, count int
			if err := db.QueryRow("PRAGMA page_size").Scan(&pageSize); err != nil {
				t.Fatal(err)
			}
			if pageSize != wechatV4PageSize {
				t.Fatalf("page size = %d", pageSize)
			}
			if err := db.QueryRow("SELECT count(*) FROM messages").Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 120 {
				t.Fatalf("message count = %d", count)
			}
			var content string
			if err := db.QueryRow("SELECT content FROM messages WHERE id = 120").Scan(&content); err != nil {
				t.Fatal(err)
			}
			if content != "synthetic-message-120" {
				t.Fatalf("last message = %q", content)
			}
		})
	}
}

func TestDecryptDataBaseV4RejectsCorruptedSecondPage(t *testing.T) {
	password := []byte("0123456789abcdef0123456789abcdef")
	source, _ := makeTestEncryptedV4SQLite(t, password)
	encrypted, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if len(encrypted) < wechatV4PageSize*2 {
		t.Fatalf("test database has only %d page(s)", len(encrypted)/wechatV4PageSize)
	}
	encrypted[wechatV4PageSize+100] ^= 0xff
	if err := os.WriteFile(source, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "decrypted.db")
	if err := DecryptDataBaseV4(source, password, output); err == nil {
		t.Fatal("corrupted second page was not rejected")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("partial output was left behind")
	}
}

func makeTestEncryptedV4SQLite(t *testing.T, password []byte) (string, []byte) {
	t.Helper()
	dir := t.TempDir()
	plainPath := filepath.Join(dir, "plain.db")
	plain, err := os.ReadFile("testdata/v4_plain.db")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plainPath, plain, 0600); err != nil {
		t.Fatal(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) < wechatV4PageSize*2 || len(plain)%wechatV4PageSize != 0 {
		t.Fatalf("unexpected synthetic SQLite size %d", len(plain))
	}
	if plain[20] != wechatV4Reserve {
		t.Fatalf("synthetic database reserve = %d, want %d", plain[20], wechatV4Reserve)
	}

	salt := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	rawKey := pbkdf2.Key(password, salt, wechatV4Iter, keySize, sha512.New)
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	macKey := pbkdf2.Key(rawKey, xorBytes(salt, 0x3a), 2, keySize, sha512.New)
	encrypted := make([]byte, len(plain))
	for pageNumber := 1; pageNumber <= len(plain)/wechatV4PageSize; pageNumber++ {
		offset := (pageNumber - 1) * wechatV4PageSize
		page := encrypted[offset : offset+wechatV4PageSize]
		contentStart := 0
		if pageNumber == 1 {
			copy(page, salt)
			contentStart = wechatV4SaltSize
		}
		reserveStart := wechatV4PageSize - wechatV4Reserve
		iv := make([]byte, wechatV4IVSize)
		for i := range iv {
			iv[i] = byte(pageNumber + i)
		}
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(page[contentStart:reserveStart], plain[offset+contentStart:offset+reserveStart])
		copy(page[reserveStart:reserveStart+wechatV4IVSize], iv)
		mac := hmac.New(sha512.New, macKey)
		mac.Write(page[contentStart : reserveStart+wechatV4IVSize])
		var number [4]byte
		binary.LittleEndian.PutUint32(number[:], uint32(pageNumber))
		mac.Write(number[:])
		copy(page[reserveStart+wechatV4IVSize:], mac.Sum(nil))
	}
	source := filepath.Join(dir, "encrypted.db")
	if err := os.WriteFile(source, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	return source, rawKey
}
