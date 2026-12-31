package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func freeSpace(dir string) (int64, error) {
	for !exists(dir) && filepath.Dir(dir) != dir {
		dir = filepath.Dir(dir)
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(p, &free, nil, nil)
	return int64(free), err
}

func procsUnder(dir string) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, e.ProcessID)
		if err != nil {
			continue
		}
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		err = windows.QueryFullProcessImageName(h, 0, &buf[0], &n)
		windows.CloseHandle(h)
		if err == nil && under(windows.UTF16ToString(buf[:n]), dir) {
			return true
		}
	}
	return false
}

func stepAside() bool { return false }

func needsAdmin(err error) bool { return errors.Is(err, windows.ERROR_ELEVATION_REQUIRED) }

// startAsAdmin shows the Windows permission prompt and starts file. wait returns when it has ended.
func startAsAdmin(file string, args []string) (wait func(), err error) {
	file = networkPath(file)
	var text [4]*uint16
	for i, t := range []string{"runas", file, windows.ComposeCommandLine(args), filepath.Dir(file)} {
		if text[i], err = windows.UTF16PtrFromString(t); err != nil {
			return nil, err
		}
	}
	x := struct { // SHELLEXECUTEINFOW
		size, mask              uint32
		window                  uintptr
		verb, file, params, dir *uint16
		show                    int32
		app, list               uintptr
		class                   *uint16
		key                     uintptr
		hotKey                  uint32
		icon                    uintptr
		process                 windows.Handle
	}{verb: text[0], file: text[1], params: text[2], dir: text[3], show: windows.SW_SHOWNORMAL}
	x.size = uint32(unsafe.Sizeof(x))
	x.mask = 0x40 | 0x100 | 0x400 // keep the process handle, finish before returning, and leave error messages to Attic
	if r, _, err := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&x))); r == 0 {
		return nil, err
	}
	return func() {
		if x.process != 0 {
			windows.WaitForSingleObject(x.process, windows.INFINITE)
			windows.CloseHandle(x.process)
		}
	}, nil
}

// networkPath turns D:\x into \\server\share\x, because mapped drives do not exist for programs run as administrator.
func networkPath(p string) string {
	vol := filepath.VolumeName(p)
	if len(vol) != 2 {
		return p
	}
	v, err := windows.UTF16PtrFromString(vol)
	if err != nil {
		return p
	}
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	r, _, _ := windows.NewLazySystemDLL("mpr.dll").NewProc("WNetGetConnectionW").Call(uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if r != 0 {
		return p // a local drive
	}
	return windows.UTF16ToString(buf) + p[2:]
}

// openPath hands a file or folder to Windows, which also mounts disc images.
func openPath(p string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	file, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

func openWindow(url string) error {
	for _, v := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
		edge := filepath.Join(os.Getenv(v), "Microsoft", "Edge", "Application", "msedge.exe")
		if exists(edge) {
			return exec.Command(edge, "--app="+url).Start()
		}
	}
	return openPath(url)
}

// installedPrograms reads Windows' list of installed apps, leaving out those without a folder.
func installedPrograms() map[string]Program {
	out := map[string]Program{}
	for _, r := range []struct {
		key  registry.Key
		name string
		view uint32
	}{{registry.LOCAL_MACHINE, "HKLM64", registry.WOW64_64KEY}, {registry.LOCAL_MACHINE, "HKLM32", registry.WOW64_32KEY}, {registry.CURRENT_USER, "HKCU", 0}} {
		const p = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
		k, err := registry.OpenKey(r.key, p, registry.READ|r.view)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		for _, n := range names {
			s, err := registry.OpenKey(k, n, registry.QUERY_VALUE|r.view)
			if err != nil {
				continue
			}
			if dir, _, err := s.GetStringValue("InstallLocation"); err == nil && dir != "" {
				name, _, _ := s.GetStringValue("DisplayName")
				version, _, _ := s.GetStringValue("DisplayVersion")
				out[r.name+n] = Program{filepath.Clean(strings.Trim(dir, `"`)), name, version}
			}
			s.Close()
		}
		k.Close()
	}
	return out
}

func drives() []string {
	mask, _ := windows.GetLogicalDrives()
	var out []string
	for i := range 26 {
		if mask>>i&1 == 1 {
			out = append(out, string(rune('A'+i))+`:\`)
		}
	}
	return out
}

func documents() string {
	dir, _ := windows.KnownFolderPath(windows.FOLDERID_Documents, 0) // it can be moved, for example into OneDrive
	return dir
}

func hasKey(key string) bool {
	_, p, _ := strings.Cut(key, `\`)
	k, err := registry.OpenKey(registry.CURRENT_USER, p, registry.READ)
	if err != nil {
		return false
	}
	defer k.Close()
	st, err := k.Stat()
	return err == nil && st.ValueCount+st.SubKeyCount > 0
}

func runReg(args ...string) error {
	c := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "reg.exe"), args...)
	c.SysProcAttr = &windows.SysProcAttr{HideWindow: true}
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func exportKey(key string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "attic")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "key.reg")
	if err := runReg("export", key, file, "/y"); err != nil {
		return nil, err
	}
	return os.ReadFile(file)
}

func importKey(b []byte, known []string) error {
	if err := onlyKeys(b, known); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "attic")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "key.reg")
	if err := os.WriteFile(file, b, 0o600); err != nil {
		return err
	}
	return runReg("import", file)
}
