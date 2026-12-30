package main

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"herdctrl/internal/pact"
)

func TestReadRelease(t *testing.T) {
	public, private, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	key := base64.StdEncoding.EncodeToString(public)
	signed := func(k ed25519.PrivateKey, text string) []byte {
		return []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(k, []byte(text))) + "\n" + text)
	}
	text := "herdctrl release\n1.6.0\nabc  herdctrl-1.6.0.dmg\n"
	if r, err := pact.ReadRelease(signed(private, text), key); err != nil || r.Version != "1.6.0" || r.Sums["herdctrl-1.6.0.dmg"] != "abc" {
		t.Fatal(r, err)
	}
	for name, data := range map[string][]byte{
		"another key":     signed(other, text),
		"another version": bytes.Replace(signed(private, text), []byte("1.6.0"), []byte("1.7.0"), 1),
		"another thing":   signed(private, "herdctrl cloud machine\n1.6.0\nabc  x\n"),
		"no version":      signed(private, "herdctrl release\n../../x\nabc  x\n"),
		"no files":        signed(private, "herdctrl release\n1.6.0\n"),
		"nothing":         nil,
	} {
		if r, err := pact.ReadRelease(data, key); err == nil {
			t.Error(name, r)
		}
	}
	if _, err := pact.ReadRelease(signed(private, text), ""); err == nil {
		t.Error("a herdctrl without a key took a new version")
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.10.0", "1.9.9", true}, {"2.0.0", "1.99.99", true}, {"1.6.0", "1.6.0", false}, {"1.5.9", "1.6.0", false}, {"x", "1.0.0", false}, {"1.0.0", "", false}} {
		if newer(c.a, c.b) != c.want {
			t.Error(c)
		}
	}
}

// TestUpdate builds two versions, runs the old one and lets it find the new one, as on someone's computer.
func TestUpdate(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the Mac and Windows need their own way to install")
	}
	public, private, _ := ed25519.GenerateKey(nil)
	dir := t.TempDir()
	build := func(version string) string {
		file, overlay, out := filepath.Join(dir, version), filepath.Join(dir, version+".json"), filepath.Join(dir, "built-"+version)
		here, _ := filepath.Abs("../../app/VERSION")
		text, _ := json.Marshal(map[string]any{"Replace": map[string]string{here: file}})
		if err := os.WriteFile(file, []byte(version+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(overlay, text, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("go", "build", "-buildvcs=false", "-overlay", overlay, "-ldflags", "-X main.updateKey="+base64.StdEncoding.EncodeToString(public), "-o", out, ".")
		if said, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(said))
		}
		return out
	}
	old, next := build("1.0.0"), build("1.0.1")
	program, _ := os.ReadFile(next)
	pack := func(program []byte) []byte {
		var packed bytes.Buffer
		zipped := gzip.NewWriter(&packed)
		files := tar.NewWriter(zipped)
		_ = files.WriteHeader(&tar.Header{Name: "herdctrl/herdctrl", Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(program))})
		_, _ = files.Write(program)
		files.Close()
		zipped.Close()
		return packed.Bytes()
	}
	packed := pack(program)
	fileOf := func(version string) string { return "herdctrl-" + version + "-linux-" + runtime.GOARCH + ".tar.gz" }
	// offer is what a site hands out. Its list is for that site, unless it says another one.
	type offer struct {
		version, site, sum string
		file               []byte
	}
	good := offer{version: "1.0.1", sum: digest(packed), file: packed}

	// run starts the old version and gives a way to ask it, or the one that took its place.
	run := func(t *testing.T, first offer, settings string) (func(path, body string) View, *sync.Map, string, *atomic.Pointer[offer]) {
		var asked sync.Map
		var now atomic.Pointer[offer]
		now.Store(&first)
		site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked.Store(r.URL.Path, true)
			o := now.Load()
			switch r.URL.Path {
			case "/update/latest":
				text := "herdctrl release\n" + o.version + "\n" + cmp.Or(o.site, "http://"+r.Host) + "  site\n" + o.sum + "  " + fileOf(o.version) + "\n"
				_, _ = io.WriteString(w, base64.StdEncoding.EncodeToString(ed25519.Sign(private, []byte(text)))+"\n"+text)
			case "/update/" + fileOf(o.version):
				_, _ = w.Write(o.file)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(site.Close)
		at := t.TempDir()
		place, home := filepath.Join(at, "herdctrl"), filepath.Join(at, "home")
		data, _ := os.ReadFile(old)
		if err := os.WriteFile(place, data, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(home, 0o700); err != nil {
			t.Fatal(err)
		}
		environment := []string{"HOME=" + at, "USER=ana", "PATH=/usr/bin:/bin", "HERDCTRL_HOME=" + home, "HERDCTRL_CLOUD=" + site.URL, "HERDCTRL_UPDATE_EVERY=500ms", "HERDCTRL_UNSEEN_FOR=1s"}
		if settings != "" {
			set := exec.Command(place, strings.Fields(settings)...)
			set.Env = environment
			if said, err := set.CombinedOutput(); err != nil {
				t.Fatal(err, string(said))
			}
		}
		cmd := exec.Command(place, "app", "--open=false")
		cmd.Env = environment
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { _ = cmd.Wait() }()
		t.Cleanup(func() { _ = exec.Command("pkill", "-9", "-f", place).Run(); time.Sleep(200 * time.Millisecond) })
		return func(path, body string) (v View) {
			url, _ := os.ReadFile(filepath.Join(home, "address"))
			host, key, _ := strings.Cut(string(url), "/#")
			method := "GET"
			if body != "" {
				method = "POST"
			}
			q, err := http.NewRequest(method, host+path, strings.NewReader(body))
			if err != nil {
				return v
			}
			q.Header.Set("X-Herdctrl-Key", key)
			if r, err := http.DefaultClient.Do(q); err == nil {
				_ = json.NewDecoder(r.Body).Decode(&v)
				r.Body.Close()
			}
			return v
		}, &asked, place, &now
	}
	wait := func(t *testing.T, what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(40 * time.Second); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never:", what)
			}
		}
	}

	t.Run("by itself", func(t *testing.T) {
		ask, _, place, _ := run(t, good, "")
		wait(t, "the new version runs", func() bool { return ask("/view", "").Version == "1.0.1" })
		if left, _ := filepath.Glob(filepath.Join(filepath.Dir(place), ".herdctrl-*")); len(left) > 0 {
			t.Error("left behind:", left)
		}
	})
	t.Run("only when I say so", func(t *testing.T) {
		ask, _, _, _ := run(t, good, "settings updates=no")
		wait(t, "the new version is ready", func() bool { u := ask("/view", "").Update; return u != nil && !u.ByHand })
		time.Sleep(3 * time.Second)
		if v := ask("/view", ""); v.Version != "1.0.0" {
			t.Fatal("it did not wait for me:", v.Version)
		}
		ask("/do", `{"Do":"update"}`)
		wait(t, "the new version runs", func() bool { return ask("/view", "").Version == "1.0.1" })
	})
	t.Run("not when the file is another one", func(t *testing.T) {
		bad := good
		bad.file = append(bytes.Clone(packed), 0)
		ask, asked, place, _ := run(t, bad, "")
		wait(t, "it asked for the file", func() bool { _, ok := asked.Load("/update/" + fileOf("1.0.1")); return ok })
		time.Sleep(4 * time.Second)
		now, _ := os.ReadFile(place)
		was, _ := os.ReadFile(old)
		if v := ask("/view", ""); v.Version != "1.0.0" || v.Update != nil || !bytes.Equal(now, was) {
			t.Fatal(v.Version, v.Update)
		}
	})
	t.Run("not when the list is for another site", func(t *testing.T) {
		other := good
		other.site = "https://testing.example"
		ask, _, _, _ := run(t, other, "")
		time.Sleep(5 * time.Second)
		if v := ask("/view", ""); v.Version != "1.0.0" || v.Update != nil {
			t.Fatal(v.Version, v.Update)
		}
	})
	t.Run("the one that is ready, while a newer one is not", func(t *testing.T) {
		ask, asked, _, now := run(t, good, "settings updates=no")
		wait(t, "the new version is ready", func() bool { u := ask("/view", "").Update; return u != nil && !u.ByHand })
		stuck := pack([]byte("#!/bin/sh\nsleep 60\n"))
		now.Store(&offer{version: "1.0.2", sum: digest(stuck), file: stuck})
		wait(t, "it asked for the newer one", func() bool { _, ok := asked.Load("/update/" + fileOf("1.0.2")); return ok })
		time.Sleep(2 * time.Second) // Now it waits for the newer one to say its version.
		ask("/do", `{"Do":"update"}`)
		wait(t, "the new version runs", func() bool { return ask("/view", "").Version == "1.0.1" })
	})
}

// TestUnnoticed is about when a new version goes in by itself.
func TestUnnoticed(t *testing.T) {
	fresh := func() *server { return &server{home: t.TempDir(), update: &Update{Version: "9.0.0"}} }
	soon, before := time.Now().Add(time.Minute), time.Now().Add(-time.Minute)
	for name, c := range map[string]struct {
		change func(*server)
		want   bool
	}{
		"nothing happens, also when no look worked": {func(*server) {}, true},
		"the page is open":                          {func(s *server) { s.seen = time.Now() }, false},
		"a task runs":                               {func(s *server) { s.running.Store(true) }, false},
		"signing in":                                {func(s *server) { s.signing = &SigningIn{state: "x", until: soon} }, false},
		"never came back from signing in":           {func(s *server) { s.signing = &SigningIn{state: "x", until: before} }, true},
		"signing in failed":                         {func(s *server) { s.signing = &SigningIn{Problem: "x"} }, true},
		"adding a plan":                             {func(s *server) { s.adding = &Adding{State: "waiting"} }, false},
		"added a plan":                              {func(s *server) { s.adding = &Adding{State: "done"} }, true},
		"adding a plan failed":                      {func(s *server) { s.adding = &Adding{State: "failed"} }, true},
		"I want to be asked": {func(s *server) {
			_ = os.WriteFile(filepath.Join(s.home, "settings.json"), []byte(`{"AskUpdate":true}`), 0o600)
		}, false},
	} {
		s := fresh()
		if c.change(s); s.unnoticed() != c.want {
			t.Error(name)
		}
	}
	// A task that begins while the new version waits for its turn is not interrupted.
	s := fresh()
	s.working.Lock()
	done := make(chan error)
	go func() { done <- s.renew(false) }()
	time.Sleep(100 * time.Millisecond)
	s.running.Store(true)
	s.working.Unlock()
	if err := <-done; err == nil || s.update.ByHand {
		t.Error("it tried to go in while a task ran:", err)
	}
}
