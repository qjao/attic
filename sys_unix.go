//go:build !windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func freeSpace(dir string) (int64, error) {
	for !exists(dir) && filepath.Dir(dir) != dir {
		dir = filepath.Dir(dir)
	}
	var s unix.Statfs_t
	err := unix.Statfs(dir, &s)
	return int64(s.Bavail) * int64(s.Bsize), err
}

func procsUnder(dir string) bool {
	if runtime.GOOS == "linux" {
		links, _ := filepath.Glob("/proc/[0-9]*/exe")
		for _, p := range links {
			if exe, err := os.Readlink(p); err == nil && under(exe, dir) {
				return true
			}
		}
		return false
	}
	out, _ := exec.Command("ps", "-axo", "comm=").Output()
	for _, p := range strings.Split(string(out), "\n") {
		if filepath.IsAbs(p) && under(p, dir) {
			return true
		}
	}
	return false
}

// stepAside is true when another process carries on. A Mac starts an app only once, so while Attic runs a second
// click on its icon would do nothing. That is why Attic leaves the app that was clicked, and that one ends.
func stepAside() bool {
	const apart = "ATTIC_APART"
	if runtime.GOOS != "darwin" || os.Getppid() != 1 || os.Getenv(apart) != "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	c := exec.Command(exe, os.Args[1:]...)
	c.Env = append(os.Environ(), apart+"=1")
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start() == nil
}

func needsAdmin(error) bool                         { return false }
func startAsAdmin(string, []string) (func(), error) { return nil, errors.ErrUnsupported }
func documents() string                             { return "" }
func hasKey(string) bool                            { return false }
func exportKey(string) ([]byte, error)              { return nil, errors.ErrUnsupported }
func importKey([]byte, []string) error              { return errors.ErrUnsupported }
func installedPrograms() map[string]Program         { return nil }
func drives() []string                              { return []string{"/"} }
func openWindow(url string) error                   { return openPath(url) }

func openPath(p string) error {
	if runtime.GOOS == "darwin" {
		return exec.Command("open", p).Start()
	}
	return exec.Command("xdg-open", p).Start()
}
