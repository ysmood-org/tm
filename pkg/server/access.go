package server

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/proto"
)

// guarded is folders of the home directory that macOS lets a program open
// only with Full Disk Access. It asks nobody about them — a program without is
// refused at once — which is what makes them fit to find out by: opening
// ~/Downloads would put the very question on screen that this is here to
// forestall.
var guarded = []string{"Library/Safari", "Library/Mail", "Library/Messages", "Library/Cookies"}

// AccessCommand is the hidden subcommand a server runs its own binary with to
// find out what the machine lets it reach (see ProbeAccess), and AccessRefused
// its exit status when that isn't everything.
const (
	AccessCommand = "__access"
	AccessRefused = 3
)

// probeTimeout bounds how long the server waits for that command.
const probeTimeout = 5 * time.Second

// accessOf is how a server running exe finds out what its machine lets it
// reach, anew each time it is asked: the user may give tm Full Disk Access
// while it runs. A server that launchd started is the program macOS holds to
// account for all that its sessions do, so what it may not open, no session
// may.
func accessOf(exe string) func() proto.Access {
	if target, err := filepath.EvalSymlinks(exe); err == nil {
		exe = target
	}

	return func() proto.Access {
		acc := proto.Access{Exe: exe}

		switch said := os.Getenv(config.EnvDiskAccess); {
		case said == "yes":
		case said == "no":
			acc.NoFullDisk = true
		case said != "":
			data, _ := os.ReadFile(said)
			acc.NoFullDisk = strings.TrimSpace(string(data)) != "yes"
		case runtime.GOOS == "darwin":
			acc.NoFullDisk = probeRefused(exe)
		}

		return acc
	}
}

// probeRefused reports whether a new process of exe is refused what Full Disk
// Access opens. A new process, not this one: macOS may go on refusing a
// process it refused before the user gave tm access, while one started since
// is let in — and it is the programs a session starts from here on that the
// answer is about.
func probeRefused(exe string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()

	var exit *exec.ExitError

	return errors.As(exec.CommandContext(ctx, exe, AccessCommand).Run(), &exit) && exit.ExitCode() == AccessRefused
}

// ProbeAccess is what AccessCommand runs: it reports whether this process is
// refused the folders that Full Disk Access opens.
func ProbeAccess() (refusedAccess bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}

	paths := make([]string, len(guarded))
	for i, dir := range guarded {
		paths[i] = filepath.Join(home, dir)
	}

	return refused(paths)
}

// refused reports whether the first of paths that is there may not be opened.
// With none of them there, there is no telling, and nothing to say.
func refused(paths []string) bool {
	for _, path := range paths {
		f, err := os.Open(path)
		if err == nil {
			_ = f.Close()

			return false
		}

		if errors.Is(err, fs.ErrPermission) {
			return true
		}
	}

	return false
}
