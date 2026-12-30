package main

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func morePath() []string {
	home, _ := os.UserHomeDir()
	return []string{filepath.Join(home, ".local/bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
}

// openURL gives the address through standard input, because every user here can read arguments, and it carries the
// page's key.
func openURL(url string) error {
	cmd := exec.Command("osascript", "-")
	cmd.Stdin = strings.NewReader("open location " + strconv.Quote(url))
	return cmd.Run()
}

// openTerminal opens the script in Terminal, or in the app the person chose for .command files.
func openTerminal(file string) error {
	if out, err := exec.Command("open", file).CombinedOutput(); err != nil {
		return errors.Join(err, errors.New(string(out)))
	}
	return nil
}

// holdAwake keeps the Mac from sleeping when nobody uses it, until release or until this process ends.
func holdAwake() (release func(), err error) {
	cmd := exec.Command("caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	return holding(cmd)
}

func plugged() bool {
	out, err := exec.Command("pmset", "-g", "ps").Output()
	return err == nil && strings.Contains(string(out), "'AC Power'")
}

func notify(title, body string) error {
	return exec.Command("osascript", "-e", "on run argv", "-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run", title, body).Run()
}

// installedAt is the app that this program is in.
func installedAt() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	place, ok := strings.CutSuffix(self, "/Contents/Helpers/herdctrl")
	if !ok || filepath.Ext(place) != ".app" || strings.Contains(place, "/AppTranslocation/") {
		return "", sorry("herdctrl is not in the Applications folder")
	}
	return place, nil
}

func programOf(place string) string { return filepath.Join(place, "Contents", "Helpers", "herdctrl") }

func diskIn(folder string) string { return filepath.Join(folder, "disk") }

// cleanSystem lets go of a disk image that is still open, when herdctrl ended while it unpacked. Otherwise nothing could be
// unpacked until the Mac starts again.
func cleanSystem(home, _ string) {
	_ = exec.Command("/usr/bin/hdiutil", "detach", "-quiet", "-force", diskIn(filepath.Join(home, updateDir))).Run()
}

// unpack takes the app out of a disk image, with its signature as it is.
func unpack(ctx context.Context, file, to string) error {
	disk := diskIn(filepath.Dir(file))
	if err := os.MkdirAll(disk, 0o700); err != nil {
		return err
	}
	if out, err := exec.CommandContext(ctx, "/usr/bin/hdiutil", "attach", "-quiet", "-nobrowse", "-readonly", "-noautoopen", "-mountpoint", disk, file).CombinedOutput(); err != nil {
		return errors.Join(err, errors.New(string(out)))
	}
	defer func() { _ = exec.Command("/usr/bin/hdiutil", "detach", "-quiet", "-force", disk).Run() }()
	for _, args := range [][]string{{"/usr/bin/ditto", filepath.Join(disk, "herdctrl.app"), to}, {"/usr/bin/codesign", "--verify", "--deep", "--strict", to}} {
		if out, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
			return errors.Join(err, errors.New(string(out)))
		}
	}
	return unix.Sync() // The disk must have it before it takes the place of the old one.
}

// swap exchanges the two in one step, so that there is always an app in its place. The old one goes.
func swap(next, place string) error {
	if err := unix.RenamexNp(next, place, unix.RENAME_SWAP); err != nil {
		return err
	}
	_ = os.RemoveAll(next)
	return nil
}
