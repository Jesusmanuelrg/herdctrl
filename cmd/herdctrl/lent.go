package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Antigravity and Muse are ready for a teammate's task, but locked: see lends in agents. What each limit here is for, and
// how it was tried on the real programs, is in docs/DESIGN.md.

// gravityFolders are where Antigravity looks for hooks, servers and helpers of a project. It runs those outside its sandbox,
// and with nobody there it does not even ask.
var gravityFolders = []string{".agents", ".agent", "_agents", "_agent", ".gemini"}

// gravityArgs runs Antigravity with herdctrl's rules in the place of my own. Its sandbox shows a command the copy and the
// tools, nothing else of the home folder, and no network. A command that wants out of it needs my yes, and alone gets a no.
// The folders that could hold a hook are there from the start and closed, so that no command can make one for the next start.
func gravityArgs(j job) ([]string, error) {
	user, err := filepath.EvalSymlinks(userHome())
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		return nil, notTried("gravity")
	}
	if strings.ContainsAny(j.work, "()[]{}*?") {
		return nil, sorryf("herdctrl cannot shut Antigravity in, because %s has one of ()[]{}*? in its name", j.work)
	}
	if err := errors.Join(nothingRuns(j.work, gravityFolders), gravityOwn(user)); err != nil {
		return nil, err
	}
	allow, deny := []string{"read_file(" + j.work + ")", "write_file(" + j.work + ")"}, []string{"mcp(*)", "read_url(*)", "execute_url(*)", "download_url(*)"}
	for _, name := range toolFolders {
		path := filepath.Join(user, filepath.FromSlash(name))
		if to, err := filepath.EvalSymlinks(path); err == nil && to == path { // A link could lead to what is closed.
			allow = append(allow, "read_file("+path+")")
		}
	}
	for _, name := range append([]string{".git"}, gravityFolders...) {
		path := filepath.Join(j.work, name)
		if err := os.MkdirAll(path, 0o700); err != nil {
			return nil, err
		}
		deny = append(deny, "write_file("+path+")")
	}
	settings, err := json.Marshal(map[string]any{
		"agentMode":             "", // Its usual one reads everywhere and lets some commands out of the sandbox by itself.
		"enableTerminalSandbox": true, "toolPermission": "proceed-in-sandbox", "allowNonWorkspaceAccess": false,
		"permissions": map[string]any{"allow": allow, "ask": []string{}, "deny": deny},
	})
	if err != nil {
		return nil, err
	}
	args := []string{"--no-server", "--sandbox", "--settings", string(settings)}
	if j.alone {
		return append(args, "--output-format", "stream-json", "--print"), nil
	}
	return append(args, "--prompt-interactive"), nil
}

// gravityAlone is one more thing to know with nobody there: the question whether a command may leave the sandbox ends the run.
const gravityAlone = "\nNever set BypassSandbox for a command, because that ends your work at once."

// gravityOwn refuses while my own hooks or servers are on. Antigravity has no switch for one run, and it starts them outside
// its sandbox in the teammate's copy, where one such as npx would run the copy's own programs.
func gravityOwn(user string) error {
	at := filepath.Join(user, ".gemini", "config")
	var set struct {
		Plugins map[string]struct{ Enabled *bool }
	}
	if err := readSetup(filepath.Join(at, "config.json"), &set); err != nil {
		return err
	}
	folders := []string{at}
	plugins, _ := filepath.Glob(filepath.Join(at, "plugins", "*"))
	for _, dir := range plugins {
		if on := set.Plugins[filepath.Base(dir)].Enabled; on == nil || *on {
			folders = append(folders, dir)
		}
	}
	for _, dir := range folders {
		hooks := map[string]struct{ Enabled *bool }{}
		var servers struct {
			McpServers map[string]struct{ Disabled bool }
		}
		if err := errors.Join(readSetup(filepath.Join(dir, "hooks.json"), &hooks), readSetup(filepath.Join(dir, "mcp_config.json"), &servers)); err != nil {
			return err
		}
		for name, hook := range hooks {
			if hook.Enabled == nil || *hook.Enabled {
				return sorryf("your own hook %q would run in a teammate's copy. Turn it off with /hooks in Antigravity first", clean(name))
			}
		}
		for name, server := range servers.McpServers {
			if !server.Disabled {
				return sorryf("your own MCP server %q would start in a teammate's copy. Run agy mcp disable %s first", clean(name), clean(name))
			}
		}
	}
	return nil
}

// museLent runs Muse on a teammate's task, only with me there. Its sandbox closes what is outside the copy only for writing,
// so a command could read my home folder. That is why each command waits for my yes. What it was asked to is never for Meta to
// train on, because it is not mine to give.
func museLent(j job) ([]string, error) {
	if j.alone || runtime.GOOS == "windows" {
		return nil, cmp.Or((agent{name: "muse"}).mayAlone(), notTried("muse"))
	}
	var own struct {
		Hooks   map[string][]any
		Managed string                             `json:"managed_hooks_path"`
		Servers map[string]struct{ Enabled *bool } `json:"mcp_servers"`
		Old     map[string]struct{ Enabled *bool } `json:"mcpServers"`
	}
	if err := errors.Join(nothingRuns(j.work, []string{".agents", ".muse", ".mcp.json"}), readSetup(filepath.Join(museFolders()[1], "settings.json"), &own)); err != nil {
		return nil, err
	}
	for event, hooks := range own.Hooks {
		if len(hooks) > 0 {
			return nil, sorryf("your own %s hook would run in a teammate's copy. Take it out of Muse's settings first", clean(event))
		}
	}
	if own.Managed != "" {
		return nil, sorry("the hooks that Muse's settings name in managed_hooks_path would run in a teammate's copy")
	}
	for _, servers := range []map[string]struct{ Enabled *bool }{own.Servers, own.Old} {
		for name, server := range servers {
			if server.Enabled == nil || *server.Enabled {
				return nil, sorryf("your own MCP server %q would start in a teammate's copy. Set its enabled to false in Muse's settings first", clean(name))
			}
		}
	}
	return append(slices.Clone(museOff), "--approval-mode", "untrusted", "--approval-judge", "off", "--sandbox-network", "restricted", "-c", `tools.web_search.mode="off"`), nil
}

// readSetup reads an agent's own settings. A file that herdctrl cannot read could hold anything.
func readSetup(path string, into any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(data, into)
	}
	if err != nil {
		return sorryf("herdctrl cannot read %s, so it cannot tell what would run in a teammate's copy", path)
	}
	return nil
}

// tellOnly is what such a folder may hold, because an agent only reads it.
var tellOnly = []string{"skills", "skills.json", "rules", "rules.json", "memory"}

// nothingRuns refuses a copy whose folders set up an agent with more than words. Its project can have them, and so can the
// work of an earlier start.
func nothingRuns(work string, folders []string) error {
	entries, err := os.ReadDir(work)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !slices.Contains(folders, strings.ToLower(e.Name())) {
			continue
		}
		found := e.Name()
		if e.IsDir() {
			inside, err := os.ReadDir(filepath.Join(work, found))
			if err != nil {
				return err
			}
			i := slices.IndexFunc(inside, func(f fs.DirEntry) bool {
				name := strings.ToLower(f.Name())
				return !slices.Contains(tellOnly, name) && filepath.Ext(name) != ".md"
			})
			if i < 0 {
				continue
			}
			found += "/" + inside[i].Name()
		}
		return sorryf("this project sets up its own agent in %s, which would run outside the sandbox. Use --with claude or codex", clean(found))
	}
	return nil
}
