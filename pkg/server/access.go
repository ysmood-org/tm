package server

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ysmood/tm/pkg/config"
	"github.com/ysmood/tm/pkg/proto"
)

// guarded is folders of the home directory that macOS lets a program open
// only with Full Disk Access. It asks nobody about them — a program without is
// refused at once — which is what makes them fit to find out by: opening
// ~/Downloads would put the very question on screen that this is here to
// forestall.
var guarded = []string{"Library/Safari", "Library/Mail", "Library/Messages", "Library/Cookies"}

// findAccess is what this machine lets a server running exe reach. A server
// that launchd started is the program macOS holds to account for all that its
// sessions do, so what it may not open, no session may.
func findAccess(exe string) proto.Access {
	if target, err := filepath.EvalSymlinks(exe); err == nil {
		exe = target
	}

	acc := proto.Access{Exe: exe}

	switch os.Getenv(config.EnvDiskAccess) {
	case "yes":
	case "no":
		acc.NoFullDisk = true
	default:
		if home, err := os.UserHomeDir(); err == nil && runtime.GOOS == "darwin" {
			paths := make([]string, len(guarded))
			for i, dir := range guarded {
				paths[i] = filepath.Join(home, dir)
			}

			acc.NoFullDisk = refused(paths)
		}
	}

	return acc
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
