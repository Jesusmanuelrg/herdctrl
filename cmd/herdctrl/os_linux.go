package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func morePath() []string {
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".local/bin"), "/usr/local/bin", "/usr/bin", "/bin", "/snap/bin"}
}

// openURL opens the page through a file only I can read, because the arguments of xdg-open and the browser
// are readable by every user here, and the address carries the page's key.
func openURL(url string) error {
	home, err := herdctrlHome()
	if err != nil {
		return err
	}
	file := filepath.Join(home, openFile)
	page := `<!DOCTYPE html><meta http-equiv="refresh" content="0;url=` + html.EscapeString(url) + `">`
	if err := writeFile(file, []byte(page)); err != nil {
		return err
	}
	return exec.Command("xdg-open", file).Run()
}

// openTerminal runs the script in the person's terminal. Some terminals stay until their window closes, so it does not wait.
func openTerminal(file string) error {
	var choices [][]string
	if v := os.Getenv("TERMINAL"); v != "" {
		choices = append(choices, []string{v, "-e", file})
	}
	choices = append(choices, []string{"x-terminal-emulator", "-e", file}, []string{"gnome-terminal", "--", file},
		[]string{"konsole", "-e", file}, []string{"xterm", "-e", file})
	for _, c := range choices {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		if err := cmd.Start(); err != nil {
			return err
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	return sorry("no terminal found. Set TERMINAL to the one you use")
}

// holdAwake keeps the computer from sleeping when nobody uses it, until release or until this process ends.
func holdAwake() (release func(), err error) {
	return holding(exec.Command("systemd-inhibit", "--what=idle:sleep", "--mode=block", "--who=herdctrl", "--why=Ready for your team's tasks",
		"tail", "--pid="+strconv.Itoa(os.Getpid()), "-f", "/dev/null"))
}

// plugged is true without a battery that is being used.
func plugged() bool {
	files, _ := filepath.Glob("/sys/class/power_supply/*/status")
	return !slices.ContainsFunc(files, func(file string) bool {
		status, err := os.ReadFile(file)
		return err == nil && strings.TrimSpace(string(status)) == "Discharging"
	})
}

// notify shows a notification when notify-send is installed. Without it, the app still shows the alert.
func notify(title, body string) error {
	if _, err := exec.LookPath("notify-send"); err != nil {
		return nil
	}
	return exec.Command("notify-send", "--app-name=herdctrl", "--", title, body).Run()
}

// installedAt is where this program is. One in a folder of the system came with a package, which the system updates.
func installedAt() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	if self, err = filepath.EvalSymlinks(self); err != nil {
		return "", err
	}
	probe, err := os.CreateTemp(filepath.Dir(self), ".herdctrl-try-*")
	if err != nil {
		return "", err
	}
	return self, errors.Join(probe.Close(), os.Remove(probe.Name()))
}

func programOf(place string) string { return place }

func unpack(_ context.Context, file, to string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	zipped, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	for r := tar.NewReader(zipped); ; {
		h, err := r.Next()
		if err != nil {
			return errors.Join(sorry("the program is missing in the new version"), err)
		}
		if h.Typeflag == tar.TypeReg && filepath.Base(h.Name) == "herdctrl" {
			out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, io.LimitReader(r, updateLargest))
			return errors.Join(err, out.Sync(), out.Close()) // The disk must have it before it takes the place of the old one.
		}
	}
}

func cleanSystem(_, _ string) {}

func swap(next, place string) error { return os.Rename(next, place) }
