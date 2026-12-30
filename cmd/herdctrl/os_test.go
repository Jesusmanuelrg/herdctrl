//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Without the Mac app around it, the watcher shows each alert once through the system's own notifications.
func TestTheWatcherNotifiesOnItsOwn(t *testing.T) {
	t.Parallel()
	ps := people(t, "ana", "jan")
	ana, jan := ps[0], ps[1]
	told := filepath.Join(jan.dir, "told")
	for _, name := range []string{"notify-send", "osascript"} {
		script := "#!/bin/sh\nprintf '%s|' \"$@\" >> '" + told + "'\necho >> '" + told + "'\n"
		if err := os.WriteFile(filepath.Join(filepath.Dir(jan.dir), "bin", name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	j := jan.opens()
	j.do(order{Do: "add project", Path: jan.checkout})

	ana.herdctrl("pass", "jan", "--yes")
	j.do(order{Do: "look"})
	says(t, readFile(t, told), "ana ran out and asks for your help", "Build the login page")
	j.do(order{Do: "look"})
	time.Sleep(300 * time.Millisecond)
	if again, _ := os.ReadFile(told); strings.Count(string(again), "\n") != 1 {
		t.Errorf("an alert was shown more than once:\n%s", again)
	}
}
