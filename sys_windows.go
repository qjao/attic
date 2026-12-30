package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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

// adminCommand shows the Windows permission prompt. The path travels in a variable, so nothing in it is run as code.
func adminCommand(file string, args []string) *exec.Cmd {
	file = networkPath(file)
	script := "Start-Process -Wait -Verb RunAs -FilePath $env:ATTIC_FILE -WorkingDirectory $env:ATTIC_DIR"
	for i, a := range args {
		args[i] = syscall.EscapeArg(a)
	}
	if len(args) > 0 {
		script += " -ArgumentList $env:ATTIC_ARGS"
	}
	c := exec.Command("powershell", "-NoProfile", "-Command", script)
	c.Env = append(os.Environ(), "ATTIC_FILE="+file, "ATTIC_DIR="+filepath.Dir(file), "ATTIC_ARGS="+strings.Join(args, " "))
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return c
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
