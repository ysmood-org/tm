package app

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// This file is `tm skill`: the instructions that teach an agent — Claude
// Code, or any that reads a SKILL.md — to work with tm's commands. They ship
// inside tm (see main.go), so the skill a tm installs describes that tm.

// skillMark is the line of the skill that says tm wrote the file: what lets
// an upgrade tell a skill it may rewrite from one of the user's own.
const skillMark = "<!-- tm skill install wrote this file"

// skillName is the skill's directory, in a directory of skills, and skillFile
// the file in it.
const (
	skillName = "tm"
	skillFile = "SKILL.md"
)

// SkillPrint is `tm skill`: the skill, on stdout, for an agent that keeps its
// skills somewhere `tm skill install` doesn't know of.
func SkillPrint(skill string) error {
	_, err := io.WriteString(stdout, skill)

	return err
}

// SkillInstall is `tm skill install`: it writes the skill where Claude Code
// looks for the user's skills, or into dir, a directory of skills, such as a
// project's .claude/skills. It says where it wrote.
//
// With refresh it is what an upgrade runs, from the release it installed: it
// writes the skill only over one tm wrote before, in the place it writes to
// by itself, and says nothing. A copy in a dir of the user's choosing is
// recorded nowhere, so it stays as it is until it is installed again.
func SkillInstall(skill, dir string, refresh bool) error {
	if refresh && dir != "" {
		return usagef("--refresh rewrites the skill where tm installs it by itself: it takes no --dir")
	}

	custom := dir != ""

	if !custom {
		var err error

		if dir, err = claudeSkills(); err != nil {
			return err
		}
	}

	path := filepath.Join(dir, skillName, skillFile)

	switch there, ours := skillAt(path); {
	case refresh && !ours:
		// None there, or one tm didn't write: an upgrade adds none, and
		// touches nobody else's.
		return nil
	case there && !ours:
		return errors.New(path + " is a skill tm didn't write: move it away first, or install elsewhere with --dir")
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:mnd // a directory like its siblings
		return err
	}

	if err := os.WriteFile(path, []byte(skill), 0o644); err != nil { //nolint:gosec,mnd // instructions, for anyone to read
		return err
	}

	if refresh {
		return nil
	}

	said := "installed the tm skill at " + path + "\n"
	if custom {
		said += "tm upgrade doesn't rewrite a copy there: install it again after upgrading\n"
	}

	_, err := io.WriteString(stdout, said)

	return err
}

// skillAt reports whether a skill is at path, and whether tm wrote it.
func skillAt(path string) (there, ours bool) {
	old, err := os.ReadFile(path)

	return err == nil, err == nil && strings.Contains(string(old), skillMark)
}

// claudeSkills is the directory Claude Code keeps the user's skills in.
func claudeSkills() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "skills"), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, ".claude", "skills"), nil
}
