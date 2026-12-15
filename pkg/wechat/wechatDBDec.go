package wechat

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha1"
	"fmt"
	"io"
	"os"
)

const (
	keySize         = 32
	defaultIter     = 64000
	defaultPageSize = 4096
)

var supportedPageSizes = []int{defaultPageSize, 1024}

// ValidateDataBaseKey verifies a raw 32-byte key without modifying the source.
// WeChat for macOS commonly uses 1024-byte pages, while Windows uses 4096.
func ValidateDataBaseKey(path string, password []byte) bool {
	fp, err := os.Open(path)
	if err != nil {
		return false
	}
	defer fp.Close()

	firstPages, err := readFirstPages(fp)
	if err != nil {
		return false
	}
	_, _, err = derivePageKey(firstPages, password)
	return err == nil
}

func DecryptDataBase(path string, password []byte, expPath string) error {
	fp, err := os.Open(path)
	if err != nil {
		return err
	}
	defer fp.Close()

	firstPages, err := readFirstPages(fp)
	if err != nil {
		return err
	}
	pageSize, key, err := derivePageKey(firstPages, password)
	if err != nil {
		return err
	}
	if _, err := fp.Seek(0, io.SeekStart); err != nil {
		return err
	}

	outFile, err := os.Create(expPath)
	if err != nil {
		return err
	}
	defer outFile.Close()

	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	page := make([]byte, pageSize)
	for pageNumber := 1; ; pageNumber++ {
		n, readErr := io.ReadFull(fp, page)
		if readErr == io.EOF && n == 0 {
			break
		}
		if readErr != nil {
			return fmt.Errorf("read page %d: got %d of %d bytes: %w", pageNumber, n, pageSize, readErr)
		}

		reserveStart := pageSize - 48
		iv := page[reserveStart : reserveStart+16]
		encrypted := page[:reserveStart]
		contentStart := 0
		if pageNumber == 1 {
			contentStart = 16
			if _, err := outFile.Write([]byte("SQLite format 3\x00")); err != nil {
				return err
			}
		}
		stream := cipher.NewCBCDecrypter(block, iv)
		decrypted := make([]byte, reserveStart-contentStart)
		stream.CryptBlocks(decrypted, encrypted[contentStart:])
		if _, err := outFile.Write(decrypted); err != nil {
			return err
		}
		if _, err := outFile.Write(page[reserveStart:]); err != nil {
			return err
		}
	}
	return nil
}

func readFirstPages(fp *os.File) ([]byte, error) {
	buffer := make([]byte, defaultPageSize)
	n, err := io.ReadFull(fp, buffer)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		if n >= 1024 {
			return buffer[:n], nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("read database header: %w", err)
	}
	return buffer, nil
}

func derivePageKey(buffer, password []byte) (int, []byte, error) {
	for _, pageSize := range supportedPageSizes {
		if len(buffer) < pageSize {
			continue
		}
		page := buffer[:pageSize]
		salt := page[:16]
		key := pbkdf2HMAC(password, salt, defaultIter, keySize)
		macKey := pbkdf2HMAC(key, xorBytes(salt, 0x3a), 2, keySize)
		hashMac := hmac.New(sha1.New, macKey)
		// Page one excludes its salt and includes the IV. The final 12 bytes
		// after the 20-byte SHA1 HMAC are unused by this SQLCipher layout.
		hashMac.Write(page[16 : pageSize-32])
		hashMac.Write([]byte{1, 0, 0, 0})
		if hmac.Equal(hashMac.Sum(nil), page[pageSize-32:pageSize-12]) {
			return pageSize, key, nil
		}
	}
	return 0, nil, fmt.Errorf("incorrect password or unsupported SQLCipher layout")
}

func pbkdf2HMAC(password, salt []byte, iter, keyLen int) []byte {
	dk := make([]byte, keyLen)
	loop := (keyLen + sha1.Size - 1) / sha1.Size
	key := make([]byte, 0, len(salt)+4)
	u := make([]byte, sha1.Size)
	for i := 1; i <= loop; i++ {
		key = key[:0]
		key = append(key, salt...)
		key = append(key, byte(i>>24), byte(i>>16), byte(i>>8), byte(i))
		hmac := hmac.New(sha1.New, password)
		hmac.Write(key)
		digest := hmac.Sum(nil)
		copy(u, digest)
		for j := 2; j <= iter; j++ {
			hmac.Reset()
			hmac.Write(digest)
			digest = hmac.Sum(digest[:0])
			for k, di := range digest {
				u[k] ^= di
			}
		}
		copy(dk[(i-1)*sha1.Size:], u)
	}
	return dk
}

func xorBytes(a []byte, b byte) []byte {
	result := make([]byte, len(a))
	for i := range a {
		result[i] = a[i] ^ b
	}
	return result
}
