package utils

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCopyDirPreservesExecutable(t *testing.T) {
	source := filepath.Join(t.TempDir(), "Example.app", "Contents", "MacOS")
	if err := os.MkdirAll(source, 0755); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(source, "Example")
	if err := os.WriteFile(binary, []byte("binary"), 0755); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "Example.app")
	if err := CopyDir(filepath.Dir(filepath.Dir(source)), destination); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(destination, "Contents", "MacOS", "Example"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0111 == 0 {
		t.Fatal("executable bit was not preserved")
	}
}
