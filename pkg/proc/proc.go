// Package proc reads what the standard library can't tell about another
// process — where in the file system it is working, and which ports it
// listens on (see Listeners) — and the login shell of the user running tm.
package proc

// ForegroundCwd is the working directory of whatever runs in the foreground of
// the terminal shell is the session shell of: the shell itself at its prompt, or
// the program it is running — an editor, a subshell that cd'd elsewhere — the
// way tmux reports a pane's current path. When the foreground program's
// directory can't be read (it runs as another user, say, under sudo), it is the
// shell's own. "" when neither can be read, shell is not a process (<= 0), or
// the platform has no way to ask.
//
// The directory is the physical one the kernel holds: a shell that cd'd through
// a symlink is reported at the link's target.
func ForegroundCwd(shell int) string {
	if shell <= 0 {
		return ""
	}

	if fg := foreground(shell); fg > 0 && fg != shell {
		if dir, err := cwd(fg); err == nil && dir != "" {
			return dir
		}
	}

	dir, err := cwd(shell)
	if err != nil {
		return ""
	}

	return dir
}

// Foreground is the process group that has the terminal of process pid — the
// shell itself while it waits for a command, the command while one runs — or
// 0 when that can't be told: pid is no process, or the platform has no way to
// ask.
func Foreground(pid int) int {
	if pid <= 0 {
		return 0
	}

	return foreground(pid)
}
