//go:build unix

package app_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `tm skill` prints the skill tm carries, and `tm skill install` writes it
// where Claude Code looks for skills, or where it is told to. What an upgrade
// runs, --refresh, rewrites only a skill tm wrote, and adds none. None of it
// starts a server.
func TestSkillCommand(t *testing.T) {
	e := setupTM(t)

	const skill, install = "skill", "install"

	text := e.tmRun(skill)
	e.Has(text, "name: tm\n")
	e.Has(text, "tm session send")

	dir := t.TempDir()
	out := e.tmRun(skill, install, "--dir", dir)
	e.Has(out, "installed the tm skill at "+filepath.Join(dir, "tm", "SKILL.md"))
	e.Has(out, "tm upgrade doesn't rewrite a copy there")
	e.Eq(e.read(filepath.Join(dir, "tm", "SKILL.md")), text)

	// Where Claude Code keeps the user's skills.
	cfg := []string{"CLAUDE_CONFIG_DIR=" + t.TempDir()}
	path := filepath.Join(strings.TrimPrefix(cfg[0], "CLAUDE_CONFIG_DIR="), "skills", "tm", "SKILL.md")

	// An upgrade adds none where there is none.
	e.Eq(e.tmIn(cfg, skill, install, "--refresh"), "")

	_, err := os.Stat(path)
	e.True(os.IsNotExist(err))

	e.Has(e.tmIn(cfg, skill, install), "installed the tm skill at "+path)
	e.Eq(e.read(path), text)

	// One an older tm wrote is rewritten.
	e.put(path, strings.Replace(text, "## The loop", "## An older loop", 1))
	e.Eq(e.tmIn(cfg, skill, install, "--refresh"), "")
	e.Eq(e.read(path), text)

	// One tm didn't write is the user's own.
	e.put(path, "mine\n")
	e.Eq(e.tmIn(cfg, skill, install, "--refresh"), "")
	e.Eq(e.read(path), "mine\n")

	said, code := e.tmFails(skill, install, "--refresh", "--dir", dir)
	e.Eq(code, 2)
	e.Has(said, "it takes no --dir")

	e.False(e.serverAnswers())
}
