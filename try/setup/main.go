package main

import ("fmt"; "io"; "os"; "os/exec"; "path/filepath"; "strings"; "time")

const mark = "JR.Inno.Setup"

func main() {
	if len(os.Args) < 2 { return }
	dir := strings.TrimPrefix(os.Args[1], "/DIR=")
	name := filepath.Base(dir)
	wait := 14 * time.Second
	if name == "Fern Hollow" { wait = 6 * time.Second }
	time.Sleep(wait)
	os.MkdirAll(dir, 0o755)
	me, _ := os.Executable(); in, _ := os.Open(me); out, _ := os.Create(filepath.Join(dir, strings.ReplaceAll(name, " ", "")+".exe")); io.Copy(out, in); out.Close()
	for _, p := range [][2]string{{name, dir}, {"Some Store", filepath.Join(filepath.Dir(dir), "..", "Some Store")}} {
		os.MkdirAll(p[1], 0o755); os.WriteFile(filepath.Join(p[1], "SomeStore.exe"), []byte("MZ"), 0o644)
		k := `HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\` + p[0]
		exec.Command("reg", "add", k, "/v", "InstallLocation", "/d", p[1], "/f").Run()
		exec.Command("reg", "add", k, "/v", "DisplayName", "/d", p[0], "/f").Run()
	}
	fmt.Println(mark)
}
