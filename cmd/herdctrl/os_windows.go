package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"herdctrl/internal/check"
)

// Windows names the person in USERNAME, and the default name in the settings comes from USER.
func init() {
	if os.Getenv("USER") == "" {
		os.Setenv("USER", os.Getenv("USERNAME"))
	}
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259 // STILL_ACTIVE
}

func lock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
}

// secure lets only this person and the system open the folder and everything in it, because file modes mean
// nothing on Windows. A folder outside the person's profile could otherwise be readable by every user.
func secure(dir string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	if onlyFor(dir, user.User.Sid, system) {
		return nil // Done before. Doing it again would walk every copy in work.
	}
	var access []windows.EXPLICIT_ACCESS
	for _, sid := range []*windows.SID{user.User.Sid, system} {
		access = append(access, windows.EXPLICIT_ACCESS{AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.GRANT_ACCESS,
			Inheritance: windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
			Trustee:     windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sid)}})
	}
	acl, err := windows.ACLFromEntries(access, nil)
	if err == nil {
		err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|
			windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, user.User.Sid, nil, acl, nil)
	}
	if err != nil {
		return sorryf("could not make %s private to you: %w", dir, err)
	}
	return nil
}

// onlyFor says whether the folder belongs to this person and lets in nobody but them and the system. A
// protected list alone is not enough, because it may have been made by someone else.
func onlyFor(dir string, user, system *windows.SID) bool {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user) {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil { // No list at all lets everyone in.
		return false
	}
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(dacl, i, &ace) != nil {
			return false
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && !sid.Equals(user) && !sid.Equals(system) {
			return false
		}
	}
	return true
}

var consoleProcesses = kernel32.NewProc("GetConsoleProcessList")

// detach starts the watcher again without a window when Windows opened a console only for it, as a shortcut does.
// It says whether this process should end. Git and the agents then share the hidden console, so no window flashes.
func detach() bool {
	if os.Getenv("HERDCTRL_PARENT") != "" || os.Getenv("HERDCTRL_DETACHED") != "" || consoleProcesses.Find() != nil {
		return false
	}
	ids := make([]uint32, 4)
	if n, _, _ := consoleProcesses.Call(uintptr(unsafe.Pointer(&ids[0])), uintptr(len(ids))); n != 1 {
		return false // Started from a terminal, which is still there.
	}
	self, err := os.Executable()
	if err != nil {
		return false
	}
	cmd := exec.Command(self, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "HERDCTRL_DETACHED=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Start() == nil
}

// lookAgent refuses the .cmd files that npm installs, because cmd.exe would read a teammate's note as commands.
// For Codex it finds the program that the npm package carries (see codex-cli/bin/codex.js in openai/codex).
func lookAgent(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".cmd" && ext != ".bat" {
		return path, nil
	}
	triple := map[string]string{"amd64": "x86_64-pc-windows-msvc", "arm64": "aarch64-pc-windows-msvc"}[runtime.GOARCH]
	dir := filepath.Join(filepath.Dir(path), "node_modules", "@openai")
	for _, pattern := range []string{`codex\vendor\%s\bin\codex.exe`, `codex\vendor\%s\codex\codex.exe`,
		`codex\node_modules\@openai\codex-win32-*\vendor\%s\bin\codex.exe`, `codex-win32-*\vendor\%s\bin\codex.exe`} {
		if found, _ := filepath.Glob(filepath.Join(dir, fmt.Sprintf(pattern, triple))); name == "codex" && len(found) > 0 {
			return found[0], nil
		}
	}
	return "", sorryf("found only %s. herdctrl needs %s.exe itself: install it with its own installer", path, name)
}

const withoutWaiting = 0

// ownGroup gives the program no window of its own.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
}

// end stops a program with now. Windows has no way to ask one that has no window.
func end(cmd *exec.Cmd, now bool) bool { return now && cmd.Process.Kill() == nil }

var kernel32 = windows.NewLazySystemDLL("kernel32.dll")

// holdAwake keeps the computer from sleeping when nobody uses it. Windows ties that to the thread that asks.
func holdAwake() (release func(), err error) {
	const continuous, system = 0x80000000, 0x1
	set := kernel32.NewProc("SetThreadExecutionState")
	done, asked := make(chan struct{}), make(chan error)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		before, _, err := set.Call(continuous | system)
		if before != 0 {
			err = nil
		}
		if asked <- err; err == nil {
			<-done
			_, _, _ = set.Call(continuous)
		}
	}()
	if err := <-asked; err != nil {
		return nil, err
	}
	return func() { close(done) }, nil
}

func plugged() bool {
	var status struct {
		AC, Flag, Percent, Saver byte
		Left, Full               uint32
	}
	ok, _, _ := kernel32.NewProc("GetSystemPowerStatus").Call(uintptr(unsafe.Pointer(&status)))
	return ok != 0 && status.AC != 0
}

// sameFolder ignores case, because Claude Code files a project under C--… or c--… as the drive letter was typed.
func sameFolder(a, b string) bool { return strings.EqualFold(a, b) }

func shellPath() []string { return nil }

func morePath() []string {
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".local", "bin"), filepath.Join(os.Getenv("APPDATA"), "npm")}
}

func openURL(url string) error {
	verb, _ := windows.UTF16PtrFromString("open")
	target, err := windows.UTF16PtrFromString(url)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}

// plainArg is all that may reach cmd.exe, which reads &, | and % in its own way.
var plainArg = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// terminal runs a herdctrl command in a new console window, because the person talks to the agent there.
// Windows 11 opens it in Windows Terminal when that is the default terminal.
func (s *server) terminal(dir string, args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	line := `"` + self + `"`
	for _, arg := range args {
		if !plainArg.MatchString(arg) {
			return sorryf("%q cannot go to a terminal", arg)
		}
		line += " " + arg
	}
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"))
	cmd.Dir = dir
	// /s takes off the outer quotes and keeps the rest as it is. /k keeps the window open to read the end.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /s /k "` + line + `"`, CreationFlags: windows.CREATE_NEW_CONSOLE}
	if err := cmd.Start(); err != nil {
		return as(check.Terminal, errors.Join(sorry("no terminal opened. Run this in one yourself: cd "+dir+" && "+line), err))
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// toast shows a Windows notification with Windows PowerShell's own app ID, which needs no module and no setup.
const toast = `$ErrorActionPreference = 'Stop'
$null = [Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime]
$xml = [Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$text = $xml.GetElementsByTagName('text')
$null = $text.Item(0).AppendChild($xml.CreateTextNode($env:HERDCTRL_TITLE))
$null = $text.Item(1).AppendChild($xml.CreateTextNode($env:HERDCTRL_BODY))
$app = '{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe'
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($app).Show([Windows.UI.Notifications.ToastNotification]::new($xml))`

// notify shows a toast when Windows PowerShell is there. Without it, the app still shows the alert.
func notify(title, body string) error {
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", toast)
	cmd.Env = append(os.Environ(), "HERDCTRL_TITLE="+title, "HERDCTRL_BODY="+body)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Run()
}

func installedAt() (string, error) { return os.Executable() }

func programOf(place string) string { return place }

func unpack(_ context.Context, file, to string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		if !strings.HasSuffix(f.Name, "/herdctrl.exe") {
			continue
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(in, updateLargest))
		return errors.Join(err, out.Sync(), out.Close()) // The disk must have it before it takes the place of the old one.
	}
	return sorry("the program is missing in the new version")
}

// swap moves the old program aside, because Windows lets nobody replace one that runs. install.ps1 does the same.
func swap(next, place string) error {
	old := fmt.Sprintf("%s.old-%d", place, os.Getpid())
	if err := os.Rename(place, old); err != nil {
		return err
	}
	if err := os.Rename(next, place); err != nil {
		return errors.Join(err, os.Rename(old, place))
	}
	return nil
}

// cleanSystem removes the programs that swap moved aside. One that still works on a task stays until it ends.
func cleanSystem(_, place string) {
	old, _ := filepath.Glob(place + ".old-*")
	for _, path := range old {
		_ = os.Remove(path)
	}
}
