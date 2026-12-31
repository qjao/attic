package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Folder names with square brackets once kept installers from starting. On a computer that asks before
// something runs as administrator, this test asks too.
func TestStartAsAdmin(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "Moss Rally [Some Tag] & 100% (x)")
	shell, err := os.ReadFile(os.Getenv("ComSpec"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir+"/setup.exe", shell)
	wait, err := startAsAdmin(filepath.Join(dir, "setup.exe"), []string{"/c", "echo", "two words", ">out.txt"})
	if err != nil {
		t.Fatal(err)
	}
	wait()
	if b, err := os.ReadFile(filepath.Join(dir, "out.txt")); err != nil || string(b) != "\"two words\" \r\n" {
		t.Errorf("%q %v", b, err)
	}
	if _, err := startAsAdmin(filepath.Join(dir, "missing.exe"), nil); err == nil {
		t.Error("a missing program must be an error")
	}
}
