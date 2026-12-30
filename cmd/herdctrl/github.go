package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"herdctrl/internal/check"
	"herdctrl/internal/pact"
)

// The line says who a key belongs to, once its person signed in with GitHub, so nobody compares codes and nothing goes on
// GitHub. An older herdctrl put the name of its key in a public gist. Those still count here, and mine goes away once
// everyone I work with is on the line. GitHub's own gh does the asking when it is signed in, and herdctrl never sees its login.

const (
	onGitHub  = "github.com"
	keyPrefix = "herdctrl key "
	gistPages = 3
	crewPages = 5
	mostFound = 8
)

var (
	gitHubAPI   = "https://api.github.com/"
	gitHubName  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,38}$`)
	errNoGh     = sorry("GitHub's gh is not signed in on this computer")
	errNotFound = sorry("GitHub can't find this, or you may not see it")
)

// Account is a person on GitHub. The ID stays the same when they change their name there.
type Account struct {
	Login string
	ID    int64
	Gist  string `json:",omitempty"` // mine, with my key. Empty when the line says that it is mine
	Key   string `json:",omitempty"` // mine, as it was when I signed in
	Old   bool   `json:"-"`          // they published a newer key than the one that was asked about
}

// named keeps only the name and the number, and neither when one is not as it must be.
func (who Account) named() Account {
	if who.ID <= 0 || !gitHubName.MatchString(who.Login) {
		return Account{}
	}
	return Account{Login: who.Login, ID: who.ID}
}

// gitHub asks GitHub with gh. What is public it also reads without. Who may push is told only to someone who is signed in.
func gitHub(method, path string, body, into any) error {
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return err
		}
	}
	answer, err := askGh(ctx, method, path, data)
	if errors.Is(err, errNoGh) && method == "GET" && !strings.Contains(path, "/collaborators") {
		answer, err = readPublic(ctx, path)
	}
	if err != nil || into == nil {
		return err
	}
	return as(check.GitHub, json.Unmarshal(answer, into))
}

func askGh(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	gh, err := exec.LookPath("gh")
	if err != nil {
		return nil, errNoGh
	}
	args := []string{"api", "--hostname", onGitHub, "--method", method, path}
	if body != nil {
		args = append(args, "--input", "-")
	}
	cmd := exec.CommandContext(ctx, gh, args...)
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
	cmd.Stdin = bytes.NewReader(body)
	var problem bytes.Buffer
	cmd.Stderr = &problem
	out, err := cmd.Output() // An answer to a query can be there in part, beside an error.
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &exit) && exit.ExitCode() == 4, strings.Contains(problem.String(), "HTTP 401"):
		return nil, errNoGh
	case strings.Contains(problem.String(), "HTTP 404"):
		return nil, errNotFound
	}
	return out, as(check.GitHub, ghFailed(problem.String(), err))
}

func readPublic(ctx context.Context, path string) ([]byte, error) {
	q, err := http.NewRequestWithContext(ctx, "GET", gitHubAPI+path, nil)
	if err != nil {
		return nil, err
	}
	q.Header.Set("Accept", "application/json")
	q.Header.Set("User-Agent", "herdctrl")
	r, err := http.DefaultClient.Do(q)
	if err != nil {
		return nil, sorryFor(err, gitHubAway)
	}
	defer r.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	switch {
	case err != nil:
		return nil, sorryFor(err, gitHubAway)
	case r.StatusCode == http.StatusNotFound:
		return nil, errNotFound
	case r.StatusCode >= 300:
		return nil, as(check.GitHub, sorryFor(fmt.Errorf("GitHub answered %s", r.Status), gitHubStatus(r.StatusCode)))
	}
	return answer, nil
}

type gist struct {
	ID, Description string
	Owner           Account
	Created         time.Time `json:"created_at"`
}

// keyGist finds the gist of this account that holds this key, and says whether there is a newer one for another key.
func keyGist(login, key string) (found gist, old bool, err error) {
	if !gitHubName.MatchString(login) {
		return found, false, errNotFound
	}
	var newest time.Time
	for page := 1; page <= gistPages; page++ {
		var list []gist
		if err := gitHub("GET", fmt.Sprintf("users/%s/gists?per_page=100&page=%d", url.PathEscape(login), page), nil, &list); err != nil {
			return found, false, err
		}
		for _, g := range list {
			if !strings.HasPrefix(g.Description, keyPrefix) || !strings.EqualFold(g.Owner.Login, login) || g.Owner.ID == 0 {
				continue
			}
			if g.Description == keyPrefix+key && !g.Created.Before(found.Created) {
				found = g
			}
			if g.Created.After(newest) {
				newest = g.Created
			}
		}
		if len(list) < 100 {
			break
		}
	}
	if found.ID == "" {
		return found, false, errNotFound
	}
	return found, newest.After(found.Created), nil
}

// memo keeps what GitHub answered for a while, because a look asks often: an answer for ten minutes, and a failure for one.
type memo[T any] struct {
	sync.Mutex
	had map[string]*answerOf[T]
}

type answerOf[T any] struct {
	sync.Mutex // while someone asks, so that whoever wants the same waits for that answer
	got        T
	err        error
	until      time.Time
}

func (m *memo[T]) of(key string) *answerOf[T] {
	m.Lock()
	defer m.Unlock()
	if m.had[key] == nil {
		if m.had == nil {
			m.had = map[string]*answerOf[T]{}
		}
		m.had[key] = &answerOf[T]{}
	}
	return m.had[key]
}

func (m *memo[T]) get(key string, fresh bool, ask func() (T, error)) (T, error) {
	had := m.of(key)
	had.Lock()
	defer had.Unlock()
	if fresh || !time.Now().Before(had.until) {
		had.got, had.err = ask()
		had.until = time.Now().Add(10 * time.Minute)
		if had.err != nil {
			had.until = time.Now().Add(time.Minute)
		}
	}
	return had.got, had.err
}

func (m *memo[T]) forget(key string, when func(T) bool) {
	had := m.of(key)
	had.Lock()
	defer had.Unlock()
	if when(had.got) {
		had.until = time.Time{}
	}
}

var (
	confirms memo[Account]    // by login and key
	crews    memo[[]Teammate] // by project
	circles  memo[[]Found]    // by my login
)

// confirm says whose key this is, if the account with this login published it. The answer is errNotFound when it did
// not.
func confirm(login, key string, fresh bool) (Account, error) {
	return confirms.get(strings.ToLower(login)+" "+key, fresh, func() (Account, error) {
		g, old, err := keyGist(login, key)
		return Account{Login: g.Owner.Login, ID: g.Owner.ID, Old: old}, err
	})
}

// confirm also believes the line, where the person showed both the account and the key. A key that the line has for nobody
// can still be in a gist, but it is an old one when the line has another for that account. With no login, only the line can
// say whose key it is.
func (a *app) confirm(login, key string, fresh bool) (Account, error) {
	has, away := a.whoIsWho(fresh)
	known, ok := has.People[key]
	if ok && (login == "" || strings.EqualFold(login, known.Login)) {
		return known, nil
	}
	if l, _ := a.line(); l != nil && !ok && key != a.key && away == nil {
		// Someone new may work with me in no project that the line knows.
		if who, err := l.whose(key); err == nil && (login == "" || strings.EqualFold(login, who.Login)) {
			return who, nil
		} else if err != nil && !errors.Is(err, errNotFound) && !refusedAs(err, pact.Refused) {
			away = err
		}
	}
	if login == "" {
		return Account{}, errNotFound
	}
	who, err := confirm(login, key, fresh)
	if errors.Is(err, errNotFound) && away != nil {
		return who, away
	} else if err != nil {
		return who, err
	}
	if ok && known.ID != who.ID {
		return Account{}, errNotFound
	}
	for other, p := range has.People {
		who.Old = who.Old || other != key && p.ID == who.ID
	}
	return who, nil
}

// known says whether anyone can check who I am. When the line forgot this computer, or I signed in before there was one,
// I sign in again.
func (a *app) known() bool {
	return a.github.Login != "" && (a.site.Session != "" || cloudAt() == "")
}

func ghUser() (Account, error) {
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	var me Account
	answer, err := askGh(ctx, "GET", "user", nil)
	if err == nil {
		err = as(check.GitHub, json.Unmarshal(answer, &me))
	}
	return me, err
}

// leaveGitHub deletes my gist when nobody needs it any more: the line knows me, everyone I work with and everyone I
// invited. After a failure it waits, and the person need not hear of it.
func (a *app) leaveGitHub(now time.Time) error {
	l, err := a.line()
	if l == nil || l.Machine || a.github.Gist == "" {
		return err
	}
	gist, err := a.noGist(l, now)
	if gist == "" || err != nil {
		return err
	}
	if err = gitHub("DELETE", "gists/"+url.PathEscape(gist), nil, nil); err == nil || errors.Is(err, errNotFound) {
		return nil
	}
	return errors.Join(err, a.setGist("", gist)) // It is still there, so a later look tries again.
}

// noGist forgets my gist and returns it, if it can go. That comes before the gist goes, so an invitation that is made in
// the meantime does not send anyone there.
func (a *app) noGist(l *line, now time.Time) (string, error) {
	done, err := a.change()
	if err != nil {
		return "", err
	}
	defer done()
	invites, err := a.invites()
	if err != nil {
		return "", err
	}
	has := l.heard()
	leave := has.Me.ID != 0 && has.Me.ID == a.github.ID &&
		!slices.ContainsFunc(a.people, func(p Person) bool { return p.GitHub.ID != 0 && has.People[p.Key].ID == 0 }) &&
		// The link of an invitation can say who I am on GitHub, and whoever has it looks there.
		!slices.ContainsFunc(invites, func(i Invite) bool { return i.open(now) && !has.knows(i.GitHub) })
	if !leave || !l.leaves(now) {
		return "", nil
	}
	gist := a.github.Gist
	return gist, a.setGist(gist, "")
}

// setGist changes nothing when something else did.
func (a *app) setGist(from, to string) error {
	done, err := a.change()
	if err != nil {
		return err
	}
	defer done()
	if a.github.Gist != from || a.github.Login == "" {
		return nil
	}
	a.github.Gist = to
	return a.write(gitHubFile, a.github)
}

func (o online) knows(login string) bool {
	for _, p := range o.People {
		if strings.EqualFold(p.Login, login) {
			return true
		}
	}
	return false
}

// signOut takes my key off GitHub again, and says whether it is gone from there. The people I work with stay.
func (a *app) signOut() (gone bool, err error) {
	if a.github.Gist != "" {
		err = gitHub("DELETE", "gists/"+url.PathEscape(a.github.Gist), nil, nil)
	}
	gone = err == nil || errors.Is(err, errNotFound)
	done, err := a.change()
	if err != nil {
		return gone, err
	}
	defer done()
	a.github = Account{}
	return gone, os.Remove(filepath.Join(a.home, gitHubFile))
}

// crewOf lists who can push to a GitHub project, the ones with recent commits first. GitHub tells it only to
// people who can push there themselves.
func crewOf(p Project, me string) ([]Teammate, error) {
	return crews.get(p.key(), false, func() ([]Teammate, error) { return askCrew(p, me) })
}

func askCrew(p Project, me string) (people []Teammate, err error) {
	at := "repos/" + url.PathEscape(p.Owner) + "/" + url.PathEscape(p.Repo)
	type user struct{ Login, Type string }
	var pushers []user
	var commits []struct {
		Author *user
		Commit struct{ Author struct{ Name string } }
	}
	for page := 1; page <= crewPages; page++ {
		var list []user
		if err = gitHub("GET", fmt.Sprintf("%s/collaborators?permission=push&per_page=100&page=%d", at, page), nil, &list); err != nil {
			break
		}
		pushers = append(pushers, list...)
		if len(list) < 100 {
			break
		}
	}
	if err == nil {
		_ = gitHub("GET", at+"/commits?per_page=100", nil, &commits) // It only adds names and an order. An empty project has none.
	}
	names, count := map[string]string{}, map[string]int{}
	for _, c := range commits {
		if c.Author != nil {
			names[c.Author.Login] = cmp.Or(names[c.Author.Login], shortened(c.Commit.Author.Name))
			count[c.Author.Login]++
		}
	}
	for _, u := range pushers {
		if u.Type != "Bot" && gitHubName.MatchString(u.Login) && !strings.EqualFold(u.Login, me) {
			people = append(people, Teammate{Login: u.Login, Name: cmp.Or(names[u.Login], u.Login)})
		}
	}
	slices.SortStableFunc(people, func(x, y Teammate) int { return count[y.Login] - count[x.Login] })
	return people, err
}

// forgetCrew makes the next list ask GitHub again, because someone it did not name can push now.
func forgetCrew(p Project, login string) {
	crews.forget(p.key(), func(people []Teammate) bool {
		return !slices.ContainsFunc(people, func(t Teammate) bool { return strings.EqualFold(t.Login, login) })
	})
}

// Found is someone on GitHub who fits what I typed. Of says how I know them: an organization of mine, or
// "following". It is empty for everyone else.
type Found struct{ Login, Name, Of string }

// query asks GitHub's GraphQL, which gives names with the logins. It uses what came even when a part is refused, such as
// an organization that wants another sign-in.
func query(text string, variables map[string]string, into any) error {
	ctx, stop := context.WithTimeout(context.Background(), 20*time.Second)
	defer stop()
	body, err := json.Marshal(map[string]any{"query": text, "variables": variables})
	if err != nil {
		return err
	}
	answer, err := askGh(ctx, "POST", "graphql", body)
	if len(answer) > 0 && json.Unmarshal(answer, into) == nil {
		return nil
	}
	return err
}

// circleOf lists who is in my organizations and whom I follow. Without an answer the list is empty, because the search
// over all of GitHub still finds them.
func circleOf(me string) []Found {
	people, _ := circles.get(me, false, askCircle)
	return people
}

func askCircle() (people []Found, err error) {
	type users struct{ Nodes []Found }
	var got struct {
		Data struct {
			Viewer struct {
				Following     users
				Organizations struct {
					Nodes []struct {
						Login           string
						MembersWithRole users
					}
				}
			}
		}
	}
	err = query(`{viewer{following(first:100){nodes{login name}} organizations(first:20){nodes{login membersWithRole(first:100){nodes{login name}}}}}}`, nil, &got)
	add := func(list []Found, of string) {
		for _, f := range list {
			f.Of = of
			people = append(people, f)
		}
	}
	for _, o := range got.Data.Viewer.Organizations.Nodes {
		add(o.MembersWithRole.Nodes, o.Login)
	}
	add(got.Data.Viewer.Following.Nodes, "following")
	return people, err
}

// findPeople looks for a name or a part of one: first the exact login, then people I know, then all of GitHub.
func (a *app) findPeople(text string) ([]Found, error) {
	if a.github.Login == "" {
		return nil, sorry("sign in with GitHub first")
	}
	// Without other signs, nothing typed can become one of GitHub's search filters.
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_.@'", r)
	}), " ")
	if len([]rune(text)) < 2 {
		return nil, nil
	}
	var exact struct{ Login, Name, Type string }
	var known []Found
	var search struct {
		Data struct{ Search struct{ Nodes []Found } }
	}
	var failed error
	var asking sync.WaitGroup
	if gitHubName.MatchString(text) {
		asking.Go(func() { _ = gitHub("GET", "users/"+text, nil, &exact) }) // The search leaves out some accounts.
	}
	asking.Go(func() { known = circleOf(a.github.Login) })
	asking.Go(func() {
		failed = query(`query($text:String!){search(query:$text,type:USER,first:10){nodes{... on User{login name}}}}`, map[string]string{"text": text}, &search)
	})
	asking.Wait()
	var out []Found
	add := func(f Found) {
		if gitHubName.MatchString(f.Login) && !strings.EqualFold(f.Login, a.github.Login) && len(out) < mostFound &&
			!slices.ContainsFunc(out, func(x Found) bool { return x.Login == f.Login }) {
			f.Name = cmp.Or(shortened(f.Name), f.Login)
			out = append(out, f)
		}
	}
	if exact.Type == "User" {
		f := Found{Login: exact.Login, Name: exact.Name}
		if i := slices.IndexFunc(known, func(k Found) bool { return k.Login == f.Login }); i >= 0 {
			f.Of = known[i].Of
		}
		add(f)
	}
	for _, f := range known {
		if fits(text, f.Name+" "+f.Login) {
			add(f)
		}
	}
	for _, f := range search.Data.Search.Nodes {
		add(f)
	}
	if len(out) == 0 {
		return nil, failed
	}
	return out, nil
}

// fits says whether every word I typed is somewhere in this name. So jose also finds José.
func fits(text, name string) bool {
	name = plainLetters.Replace(strings.ToLower(name))
	for _, word := range strings.Fields(plainLetters.Replace(strings.ToLower(text))) {
		if !strings.Contains(name, word) {
			return false
		}
	}
	return true
}

func canPush(p Project, login string) (bool, error) {
	var got struct{ Permission string }
	err := gitHub("GET", "repos/"+url.PathEscape(p.Owner)+"/"+url.PathEscape(p.Repo)+"/collaborators/"+url.PathEscape(login)+"/permission", nil, &got)
	if errors.Is(err, errNotFound) {
		return false, nil
	}
	return got.Permission == "admin" || got.Permission == "write", err
}
