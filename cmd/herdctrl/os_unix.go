//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"herdctrl/internal/check"
)

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func lock(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }

// secure closes the folder to other users of this computer, in case it was there before herdctrl.
func secure(dir string) error {
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func detach() bool { return false }

func lookAgent(name string) (string, error) { return exec.LookPath(name) }

const withoutWaiting = syscall.O_NONBLOCK // to open a pipe that nobody writes to

// ownGroup lets end reach the programs that this one starts, too.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// end asks a program to stop, or with now stops it at once.
func end(cmd *exec.Cmd, now bool) bool {
	pid, how := cmd.Process.Pid, syscall.SIGTERM
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid {
		pid = -pid
	}
	if now {
		how = syscall.SIGKILL
	}
	return syscall.Kill(pid, how) == nil
}

func holding(cmd *exec.Cmd) (release func(), err error) {
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {
		end(cmd, true)
		_ = cmd.Wait()
	}, nil
}

func sameFolder(a, b string) bool { return a == b }

// shellPath is the PATH of the person's login shell. Many people set PATH only for interactive shells.
func shellPath() []string {
	shell := os.Getenv("SHELL")
	if shell == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, shell, "-lic", `printf '\n%s' "$PATH"`)
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	lines := strings.Split(string(out), "\n")
	return filepath.SplitList(lines[len(lines)-1])
}

// terminal runs a herdctrl command in a window of the person's own terminal, because they talk to the agent there.
func (s *server) terminal(dir string, args ...string) error {
	if !taskName.MatchString(args[1]) { // It names the script.
		return sorryf("%q is not a task", args[1])
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'" }
	var b strings.Builder
	b.WriteString("#!/bin/sh\nclear\n")
	names := []string{"PATH", "HERDCTRL_HOME"}
	for _, name := range agentNames {
		names = append(names, about(name).variables...)
	}
	for _, name := range names {
		if v := os.Getenv(name); v != "" {
			fmt.Fprintf(&b, "export %s=%s\n", name, quote(v))
		}
	}
	fmt.Fprintf(&b, "cd %s && exec %s", quote(dir), quote(self))
	for _, arg := range args {
		b.WriteString(" " + quote(arg))
	}
	file := filepath.Join(s.home, runDir, args[0]+"-"+args[1]+".command")
	if err := writeFile(file, []byte(b.String()+"\n")); err != nil {
		return err
	}
	if err := os.Chmod(file, 0o700); err != nil {
		return err
	}
	if v := os.Getenv("HERDCTRL_TERMINAL"); v != "" {
		if out, err := exec.Command(v, file).CombinedOutput(); err != nil {
			return as(check.Terminal, errors.Join(sorryf("no terminal opened. Run this in one yourself: %s", file), errors.New(string(out))))
		}
		return nil
	}
	if err := openTerminal(file); err != nil {
		return as(check.Terminal, errors.Join(sorryf("no terminal opened. Run this in one yourself: %s", file), err))
	}
	return nil
}
