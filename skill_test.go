package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"
	"github.com/ysmood-org/tm/pkg/tui"
	"github.com/ysmood/got"
)

// find is the command the words name, from tm down, and the words left over:
// its arguments and flags.
func find(words []string) (*cli.Command, []string) {
	cmd := root()

	for len(words) > 0 {
		next := slices.IndexFunc(cmd.Commands, func(c *cli.Command) bool { return c.Name == words[0] })
		if next < 0 {
			break
		}

		cmd, words = cmd.Commands[next], words[1:]
	}

	return cmd, words
}

// hasFlag reports whether cmd takes the flag written as word: "--done", "-n".
func hasFlag(cmd *cli.Command, word string) bool {
	name, _, _ := strings.Cut(strings.TrimLeft(word, "-"), "=")

	return slices.ContainsFunc(cmd.Flags, func(f cli.Flag) bool { return slices.Contains(f.Names(), name) })
}

// shellWords splits a command line into words as a shell does, as far as the
// skill's examples go: single and double quotes keep a word together.
func shellWords(line string) []string {
	var (
		words []string
		word  strings.Builder
		quote rune
		open  bool
	)

	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, open = r, true
		case r == ' ':
			if open {
				words = append(words, word.String())
				word.Reset()

				open = false
			}
		default:
			word.WriteRune(r)

			open = true
		}
	}

	if open {
		words = append(words, word.String())
	}

	return words
}

// Every tm command line in the skill names a command this tm has, with flags
// that command takes: the skill can't drift from the commands it teaches.
func TestSkillNamesRealCommands(t *testing.T) {
	g := got.T(t)

	checked := 0

	check := func(line string) {
		words := shellWords(line)

		cmd, rest := find(words[1:])
		g.Desc("%q names no command", line).Neq(cmd.Name, "tm")

		for _, w := range rest {
			if w == "--" || strings.HasPrefix(w, "<<") {
				break
			}

			if strings.HasPrefix(w, "-") {
				g.Desc("%q: %s takes no %s", line, cmd.FullName(), w).True(hasFlag(cmd, w))
			}
		}

		checked++
	}

	inBlock := false

	for line := range strings.SplitSeq(skill, "\n") {
		if strings.HasPrefix(line, "```") {
			inBlock = !inBlock

			continue
		}

		if !inBlock {
			// In the prose, the commands written out whole in backquotes.
			for i, part := range strings.Split(line, "`") {
				if i%2 == 1 && strings.HasPrefix(part, "tm ") && !strings.Contains(part, "--help") {
					check(strings.NewReplacer("<", "", ">", "", "...", "").Replace(part))
				}
			}

			continue
		}

		// id=$(tm session new ...) holds one, too.
		if _, after, ok := strings.Cut(line, "$(tm "); ok {
			line = "tm " + strings.TrimSuffix(after, ")")
		}

		if strings.HasPrefix(line, "tm ") {
			check(line)
		}
	}

	g.Gt(checked, 20)
}

// twins is the command that does, without the menu, what each of the menu's
// commands does, and menuOnly the ones with none: they act on the terminal
// the menu is in.
var (
	twins = map[string][]string{
		"/new-session":       {"session new"},
		"/rename-session":    {"session rename"},
		"/kill-session":      {"session kill"},
		"/history":           {"session read"},
		"/export-history":    {"session read"},
		"/clear-history":     {"session clear"},
		"/inspect-session":   {"session inspect"},
		"/use-namespace":     {"namespace new", "session new"},
		"/drop-namespace":    {"namespace drop"},
		"/rename-namespace":  {"namespace rename"},
		"/inspect-namespace": {"namespace inspect"},
		"/share-namespace":   {"namespace share", "namespace machines", "namespace remove", "namespace unshare"},
		"/connect":           {"namespace connect"},
		"/pass-namespaces":   {"namespace reach", "namespace pass"},
		"/ping":              {"namespace ping"},
		"/copy":              {"copy"},
		"/forward-port":      {"port list", "port forward"},
		"/status":            {"status"},
		"/service":           {"service", "service install"},
		"/stop-server":       {"server stop"},
		"/self-upgrade":      {"upgrade"},
		"/remote-upgrade":    {"upgrade"},
		"/configure":         {"config list", "config get", "config set"},
		"/remote-configure":  {"config list", "config get", "config set"},
		"/copy-settings":     {"config copy"},
		// --help, which every command takes.
		"/help": nil,
	}
	menuOnly = []string{"/detach-session", "/exit"}
)

// A command added to the menu gets a twin on the command line, or is said to
// have none here: what a person does in the menu, a script can do too.
func TestMenuCommandsHaveTwins(t *testing.T) {
	g := got.T(t)

	for _, label := range tui.Commands() {
		if slices.Contains(menuOnly, label) {
			continue
		}

		_, known := twins[label]
		g.Desc("%s has no command: add it to twins, or to menuOnly, in skill_test.go", label).True(known)

		for _, twin := range twins[label] {
			_, rest := find(strings.Fields(twin))
			g.Desc("%s: tm %s is no command", label, twin).Len(rest, 0)
		}
	}

	// Typing into a session, and waiting on it, is what a person does in one.
	for _, twin := range []string{"session attach", "session send", "session key", "session wait", "session list"} {
		_, rest := find(strings.Fields(twin))
		g.Desc("tm %s is no command", twin).Len(rest, 0)
	}
}

// TestHelpNamesRepo checks that tm -h says where tm's source and docs are.
func TestHelpNamesRepo(t *testing.T) {
	g := got.T(t)

	g.Has(root().Description, "https://github.com/ysmood-org/tm")
}
