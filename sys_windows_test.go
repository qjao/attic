package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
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

func TestKeys(t *testing.T) {
	key := `HKEY_CURRENT_USER\Software\AtticTest\Moss Rally`
	_, path, _ := strings.Cut(key, `\`)
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer registry.DeleteKey(registry.CURRENT_USER, `Software\AtticTest`)
	defer registry.DeleteKey(registry.CURRENT_USER, path)
	defer k.Close()
	if hasKey(key) {
		t.Error("an empty key has no saves")
	}
	k.SetStringValue("world", "first")
	b, err := exportKey(key)
	if err != nil || !hasKey(key) {
		t.Fatal(err)
	}
	k.SetStringValue("world", "second")
	if err := importKey(b, []string{`HKEY_CURRENT_USER\Software\Other`}); err == nil {
		t.Error("a key of another game was changed")
	}
	if err := importKey(b, []string{key}); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := k.GetStringValue("world"); v != "first" {
		t.Errorf("got %q back", v)
	}
	if documents() == "" {
		t.Error("no Documents folder")
	}
}
