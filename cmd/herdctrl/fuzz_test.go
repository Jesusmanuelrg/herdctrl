package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"herdctrl/internal/check"
	"herdctrl/internal/pact"
)

// Everything here comes from someone else. go test runs only the seeds. To look for more, run for example
// go test -fuzz FuzzPatch -fuzztime 5m, in a container.

// visible fails when text could drive a terminal or hide something.
func visible(t *testing.T, text string) {
	t.Helper()
	if !utf8.ValidString(text) {
		t.Errorf("not UTF-8: %q", text)
	}
	for _, r := range text {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || r == '\u202e' || r == '\u200b' || r >= 0xe0000 && r < 0xe0080) {
			t.Fatalf("%U is still in %q", r, text)
		}
	}
}

func FuzzText(f *testing.F) {
	for _, s := range []string{"", "a\r\nb\x1b]0;x\x07", "👩‍💻 ❤️", "a\u202eb\u200d\ufe0f", "\xff\xfe", strings.Repeat("ñ ", 300), "x\u2028y"} {
		f.Add(s, 100)
	}
	f.Fuzz(func(t *testing.T, text string, limit int) {
		visible(t, clean(text))
		visible(t, marked(text))
		if once := marked(text); marked(once) != once || clean(clean(text)) != clean(text) {
			t.Errorf("cleaning twice gives something else: %q", text)
		}
		limit = 20 + (limit&0x7fffffff)%500
		if short := shorten(clean(text), limit); len(short) > limit || !utf8.ValidString(short) {
			t.Errorf("%d bytes and not %d: %q", len(short), limit, short)
		}
		if line := headline(clean(text), limit); len(line) > limit+len("…") || !utf8.ValidString(line) || strings.Contains(line, "\n") {
			t.Errorf("a bad headline: %q", line)
		}
		folded(text)
		check.Asks(text)
		check.Shown(text)
	})
}

// A secret between any two words does not stay in a message, wherever the message is cut.
func FuzzSecret(f *testing.F) {
	all := fakeSecrets()
	f.Add("I ran", "and it failed", 0, 0)
	f.Add("```\nexport A=1", "\n```", 7, 270)
	f.Add("{", "}", 20, 48<<10)
	f.Fuzz(func(t *testing.T, before, after string, which, pad int) {
		before, secret, _ := strings.Cut(before+strings.Repeat(" word", (pad&0xffff)%12000)+" \x00"+all[(which&0x7fffffff)%len(all)], "\x00")
		name, value, _ := strings.Cut(secret, "\t")
		core, _, _ := strings.Cut(strings.Trim(strings.Fields(value)[0], `'"}`), "@")
		core = core[len(core)-6:]
		if strings.Contains(before+name+after, core) || strings.ContainsAny(before, "\"'`") || strings.Contains(before, "PRIVATE KEY") {
			return
		}
		s := Session{Agent: "claude", ID: "s", Requests: []string{before + name + value + " " + after}, Actions: []string{before + name + value}, Messages: []string{name + value + " " + after}}
		if got := render(s.redacted(), redact(clean(name+value)), nil, nil); strings.Contains(got, core) {
			i := strings.Index(got, core)
			t.Errorf("%q is still there: %q", name+value, got[max(0, i-80):min(len(got), i+80)])
		}
	})
}

func FuzzPlace(f *testing.F) {
	for _, s := range []string{"github.com/acme", "https://ana:pass@GitHub.com:443/Acme/App.git/", "git@github.com:acme/app.git", "ssh://git@h:22/~a/b", "github.com/../x", "herdctrl://join/e30", "https://a@b@c.d/e/f", "https://[::1]/a/b", "a.b:c:d/e"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if place, err := parsePlace(text); err == nil {
			if again, err := parsePlace(place); err != nil || again != place || strings.ContainsAny(place, "@: \n\\%") || slices.Contains(strings.Split(place, "/"), "..") {
				t.Errorf("%q is the place %q, then %q %v", text, place, again, err)
			}
		}
		var p Project
		p.identify(text)
		if key := p.key(); key != "" {
			var again Project
			if again.identify("https://" + key); again.key() != key || strings.ContainsAny(key, "@: \n\\%") {
				t.Errorf("%q is the project %q, then %q", text, key, again.key())
			}
		}
		if l, err := parseLink(text); err == nil && (!personName.MatchString(l.Name) || !isKey(l.Key) || len(l.Secret) != 32 || !inPlace(l.Place, l.Project)) {
			t.Errorf("a bad link was taken: %+v", l)
		}
	})
}

func FuzzSession(f *testing.F) {
	for _, name := range []string{"claude-limit", "codex-credits", "codex-error", "codex-limit", "gravity-limit", "muse-limit"} {
		data, err := os.ReadFile(filepath.Join("testdata", name+".jsonl"))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(string(data))
	}
	f.Add(`{"type":"user","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"x"}}]}}` + "\n{\n\n[]\nnull\n1")
	f.Fuzz(func(t *testing.T, text string) {
		for _, parse := range []func() (Session, error){func() (Session, error) { return parseClaude(strings.NewReader(text)) }, func() (Session, error) { return parseCodex(strings.NewReader(text)) },
			func() (Session, error) { return parseMuse(strings.NewReader(text)) },
			func() (Session, error) { return parseGravitySession(strings.NewReader(text)) }} {
			s, err := parse()
			if err != nil || len(s.Requests) == 0 {
				continue
			}
			if got := render(s.redacted(), "", nil, nil); len(got) > messageLimit {
				t.Errorf("a message of %d bytes", len(got))
			} else {
				visible(t, got)
			}
		}
		_, _ = parseGravity([]byte(text))
		_, _ = parseMuseUsage([]byte(text), time.Now())
		for _, name := range []string{"claude", "codex"} {
			h := check.Hears(name)
			for part := range slices.Chunk([]byte(text), 7) {
				_, _ = h.Write(part)
			}
			h.Done()
		}
	})
}

// What the site answers names files and versions, and neither may lead anywhere else.
func FuzzLine(f *testing.F) {
	good := strings.Repeat("a", 64)
	key := "2ilNiUalgzCikJw3p7gXrCe+J3ZRvvh8p4foMY3Y0mA="
	f.Add(`{"ID":"0123456789abcdef","From":"` + key + `","To":"` + key + `","Repo":"github.com/a/b","Version":1,"Files":{"task":"` + good + `"}}`)
	f.Add(`{"ID":"../../x","Files":{"../task":"..` + good + `"}}`)
	f.Add(`{"Order":["claude"],"Lend":{"claude":1e999},"Name":"a\u0000"}`)
	f.Fuzz(func(t *testing.T, text string) {
		var b lineBox
		if json.Unmarshal([]byte(text), &b) == nil && b.whole() {
			if !taskName.MatchString(b.ID) {
				t.Errorf("not whole: %+v", b)
			}
			for _, sum := range b.Files {
				if !sumName.MatchString(sum) {
					t.Errorf("a file %q", sum)
				}
			}
		}
		var s Settings
		if json.Unmarshal([]byte(text), &s) == nil && s.check() == nil && (!personName.MatchString(s.Name) || len(s.Order) == 0) {
			t.Errorf("bad settings: %+v", s)
		}
	})
}

// No change to a box, and no other people, open it. Both ends may only fail.
func FuzzBox(f *testing.F) {
	seed := func(b byte) *identity {
		me, err := identityOf(bytes.Repeat([]byte{b}, seedSize))
		if err != nil {
			f.Fatal(err)
		}
		return me
	}
	ana, jan, eve := seed(1), seed(2), seed(3)
	secret := newSecret()
	at := func(me *identity, others ...*identity) *app {
		a := &app{me: me, key: keyOf(me.public), peers: map[string]Peer{}}
		for _, o := range others {
			a.peers[keyOf(o.public)] = Peer{o.public, [][]byte{secret}}
		}
		return a
	}
	a, j, e := at(ana, jan, eve), at(jan, ana, eve), at(eve, ana, jan)
	head := Header{Kind: "task", ID: "0123456789abcdef", From: a.key, To: j.key}
	raw, err := a.seal(Task{Header: head, Title: "x"}, j.key)
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte{}, 0)
	f.Add([]byte{1}, 31)
	f.Add([]byte{0x80}, 63)
	f.Add([]byte{1}, boxStart)
	f.Add(raw, -1)
	f.Fuzz(func(t *testing.T, change []byte, where int) {
		box := bytes.Clone(raw)
		if where < 0 {
			box = change
		} else {
			for i, b := range change {
				box[(where%len(box)+i)%len(box)] ^= b
			}
		}
		same := bytes.Equal(box, raw)
		var got Task
		if ok := j.open(box, a.key, &got, head); ok != same {
			t.Errorf("jan opened it: %v, unchanged: %v", ok, same)
		}
		if ok := a.open(box, j.key, &got, head); ok != same {
			t.Errorf("ana opened it: %v, unchanged: %v", ok, same)
		}
		back := Header{Kind: "task", ID: head.ID, From: j.key, To: a.key}
		if a.open(box, j.key, &got, back) || e.open(box, a.key, &got, head) || e.open(box, j.key, &got, back) || j.open(box, e.key, &got, Header{Kind: "task", ID: head.ID, From: e.key, To: j.key}) ||
			j.open(box, a.key, &got, Header{Kind: "result", ID: head.ID, From: a.key, To: j.key}) || j.open(box, a.key, &got, Header{Kind: "task", ID: "0123456789abcdee", From: a.key, To: j.key}) {
			t.Error("it opened as another box")
		}
	})
}

var patchRepo = sync.OnceValues(func() (repo, error) {
	dir, err := os.MkdirTemp("", "fuzz-patch-")
	if err != nil {
		return repo{}, err
	}
	r := at(dir)
	if _, err := r.run(nil, "init", "-q"); err != nil {
		return r, err
	}
	for name, text := range map[string]string{"app.txt": "one\ntwo\n", ".gitignore": "ignored\n", "CLAUDE.md": "be kind\n", ".claude/settings.json": "{}\n", "run.sh": "true\n", "sub/x.txt": "x\n"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return r, err
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			return r, err
		}
	}
	if err := os.Symlink("app.txt", filepath.Join(dir, "link")); err != nil {
		return r, err
	}
	if _, err := r.run(nil, "add", "-A"); err != nil {
		return r, err
	}
	tree, err := r.line("write-tree")
	r.url = tree
	return r, err
})

// patchOf makes a patch out of few parts that git knows, because random bytes are never one.
func patchOf(from *rand.Rand) string {
	names := []string{"app.txt", ".gitignore", "CLAUDE.md", ".claude/settings.json", "run.sh", "sub/x.txt", "link", "new.txt", ".Claude/x", ".mcp.json", "a b.txt", `"a\tb"`, "/dev/null", ".git/config", "../out", "sub", "x/HEAD", "notes/.git"}
	ids := map[string]string{"app.txt": "814f4a422927b82f5f8a43f8fab6d3839e3983f7"}
	pick := func(list ...string) string { return list[from.IntN(len(list))] }
	name := func() string { return names[from.IntN(len(names))] }
	id := func() string {
		return pick(ids["app.txt"], strings.Repeat("0", 40), strings.Repeat("1", 40), "0000000", "e69de29")
	}
	var b strings.Builder
	for range 1 + from.IntN(3) {
		one := name()
		two := one
		if from.IntN(3) == 0 {
			two = name()
		}
		if from.IntN(12) > 0 {
			b.WriteString("diff --git a/" + one + " b/" + two + "\n")
		}
		for range from.IntN(5) {
			b.WriteString(pick("new file mode ", "deleted file mode ", "old mode ", "new mode ") + pick("100644", "100755", "120000", "160000", "0120000", "100600", " 120000", "40000") + "\n")
			if from.IntN(3) == 0 {
				b.WriteString(pick("rename from ", "copy from ", "rename old ") + one + "\n" + pick("rename to ", "copy to ", "rename new ") + two + "\n")
			}
		}
		b.WriteString(pick("", "similarity index 100%\n", "dissimilarity index 10%\n", "index "+id()+".."+id()+"\n", "index "+id()+".."+id()+" "+pick("100644", "120000", "100755")+"\n", "index "+id()+".."+id()+" 100644\n"))
		if from.IntN(4) > 0 {
			b.WriteString("--- " + pick("a/"+one, "/dev/null", one) + "\n+++ " + pick("b/"+two, "/dev/null", two) + "\n")
			b.WriteString(pick("@@ -0,0 +1 @@\n+x\n", "@@ -1 +1 @@\n-one\n+x\n", "@@ -1,2 +1,3 @@\n one\n two\n+x\n", "@@ -1 +1,2 @@\n ignored\n+x\n", "@@ -1 +1,2 @@\n be kind\n+x\n", "@@ -1 +1,2 @@\n {}\n+x\n", "@@ -1 +0,0 @@\n-{}\n", "@@ -1 +0,0 @@\n-ignored\n", "@@ -1 +1,2 @@\n true\n+x\n", "@@ -0,0 +1 @@\n+../../etc/passwd\n\\ No newline at end of file\n"))
		}
		b.WriteString(pick("", "", "\n", "-- \n2.1\n", "garbage\n", "diff --git nothing\nindex 1..2 100644\n"))
	}
	return b.String()
}

// Whatever git does with a patch, a person is told of each file that changes, and nothing that runs by itself goes into the
// files.
func FuzzPatch(f *testing.F) {
	r, err := patchRepo()
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { os.RemoveAll(r.top) })
	f.Setenv("HERDCTRL_HOME", f.TempDir())
	for i := range uint64(40) {
		f.Add(i, uint64(1), "")
	}
	for _, says := range []string{"similarity index 50%\nrename from .gitignore\nrename to notes.txt\n", ""} { // Both were found here.
		f.Add(uint64(0), uint64(0), "diff --git a/.gitignore b/notes.txt\n"+says+"index e69de29..e69de29 100644\n--- a/.gitignore\n+++ b/notes.txt\n@@ -1 +1,2 @@\n ignored\n+x\n")
	}
	f.Fuzz(func(t *testing.T, one, two uint64, extra string) {
		patch := []byte(patchOf(rand.New(rand.NewPCG(one, two))) + extra)
		if two == 0 {
			patch = []byte(extra)
		}
		check.Work(string(patch))
		s, done, err := r.scratch(false)
		if err != nil {
			t.Fatal(err)
		}
		defer done()
		after, err := s.apply(r.url, patch)
		if err != nil {
			return
		}
		changed, err := s.between(r.url, after)
		if err != nil || s.noLinksOut(changed) != nil {
			return
		}
		files, err := s.touched(patch)
		if err != nil {
			return // Then nothing goes into the files.
		}
		if len(s.runsCode(patch, files)) > 0 {
			return // It goes on a branch.
		}
		named := func(path string) bool {
			return slices.ContainsFunc(files, func(entry string) bool { return pathOf(entry) == path })
		}
		for _, c := range changed {
			if !named(c.path) {
				t.Errorf("%s changes and only %q is told\n%s", c.path, files, patch)
			}
			if c.newMode != absent && c.newMode != "100644" && c.newMode != "100755" || runsByName(folded(c.path)) {
				t.Errorf("%s with mode %s goes into the files\n%s", c.path, c.newMode, patch)
			}
		}
	})
}

// No text from others may keep herdctrl busy for long. A pattern that goes back and forth over it would. Not parallel, because
// it measures how long it takes.
func TestLongTextTakesNoLongTime(t *testing.T) {
	for name, part := range map[string]string{"spaces": " ", "mysql": "mysql ", "quotes": `"key": `, "keys": "-----BEGIN PRIVATE KEY-----", "patch": "diff --git a/x b/x\n", "cookie": "cookie: a="} {
		text, began := strings.Repeat(part, 200_000/len(part)), time.Now()
		redact(text)
		check.Asks(text)
		check.Work(text)
		refusedContent("x.txt", []byte(text))
		if took := time.Since(began); took > 20*time.Second {
			t.Errorf("%s: %v", name, took)
		}
	}
}

// FuzzFromTheCloud gives a computer whatever a bad cloud could: it stays who it is, and what it shows is plain.
func FuzzFromTheCloud(f *testing.F) {
	me, _ := identityOf(seedOf(1))
	k, err := newAsker("s", 42, time.Now())
	if err != nil {
		f.Fatal(err)
	}
	n := noteOf(somebody("jan", 1))
	good, _ := handTo(Newcomer{Public: k.public, Check: proves(k.secret, "asks")}, k.code, 42, me.seed, Knows{Note: n})
	note, _ := me.sealNote(n, 3)
	f.Add(good, int64(3), "Mac", "K7QM-2XWP")
	f.Add(note, int64(3), "\x1b[31mMac\u202e", "")
	f.Add([]byte("{}"), int64(-1), strings.Repeat("a", 100), "\x00")
	n.Removed, n.Taken = []Gone{{Key: "k", GitHub: 7, At: time.Unix(1, 0).UTC()}}, map[string]time.Time{"b": time.Unix(1, 0).UTC()}
	plain, _ := json.Marshal(n)
	f.Add(plain, int64(3), "Mac", "")
	f.Add([]byte(`{"Format":2,"People":"in another form"}`), int64(3), "Mac", "")
	n = noteOf(somebody("jan", 1))
	f.Fuzz(func(t *testing.T, data []byte, version int64, name, code string) {
		if got, err := k.opens(data, time.Now()); err == nil && !bytes.Equal(data, good) {
			t.Errorf("it became %x", got.Key)
		}
		if got, err := me.openNote(Knows{Version: 2}, version, data); err == nil && !(alike(got, n) && version == 3) { // Each process seals its own.
			t.Error("a note that nobody sealed counts")
		}
		if sealed, err := handTo(Newcomer{Public: data, Check: data}, code, 42, me.seed, Knows{}); err == nil {
			t.Errorf("%d bytes went out", len(sealed))
		}
		var got online
		if json.Unmarshal(data, &got) == nil {
			for _, c := range got.Computers {
				visible(t, c.known().Name)
			}
		}
		var says struct{ Format int }
		any, err := readsNote(data)
		if json.Unmarshal(data, &says) == nil && says.Format > noteFormat && !errors.Is(err, errNewer) {
			t.Errorf("a note from a newer version: %v", err)
		}
		if err == nil {
			if again := merge(n, n, any); !alike(again, any.tidy()) {
				t.Errorf("%+v became %+v", any.tidy(), again)
			}
			_ = merge(any, n, n)
		}
		shown := (Computer{Name: name, System: name, Agents: []AgentThere{{Agent: name}}}).known()
		if visible(t, shown.Name); len([]rune(shown.Name)) > pact.MostName || len(shown.Agents) > 0 && !isPlan(name) {
			t.Errorf("%+v", shown)
		}
	})
}
