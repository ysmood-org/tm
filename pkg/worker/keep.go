package worker

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/ysmood-org/tm/pkg/proc"
	"github.com/ysmood-org/tm/pkg/store"
)

// keepEvery is how often a worker saves what its session would need to be
// restarted (see keep). A var so tests can shorten it.
var keepEvery = 2 * time.Second

// keep saves, every keepEvery until the session ends, what the server needs to
// restart the session should this worker die without ending it — the machine
// restarted, or the worker was killed: the directory its shell works in (see
// config.Paths.CwdFile), and what its screen shows, which isn't in the log yet
// (see config.Paths.ScreenFile). Each is written only when it changed, so an
// idle session costs a few syscalls a tick. What happened since the last save
// is lost with the worker.
//
// It goes by the settings that are about a session as often, set being the file
// they were read from (see keepLimit).
func (w *Worker) keep(set os.FileInfo) {
	t := time.NewTicker(keepEvery)
	defer t.Stop()

	var dir string

	for {
		select {
		case <-w.done:
			return
		case <-t.C:
		}

		if d := proc.ForegroundCwd(w.pty.PID()); d != "" && d != dir {
			if writeAtomic(w.paths.CwdFile(w.sess.ID), []byte(d)) == nil {
				dir = d
			}
		}

		w.keepScreen()

		set = w.keepLimit(set)
	}
}

// keepLimit has the session's history kept within the history-limit setting,
// which the server writes to the home, whenever that may have changed: when the
// settings file is another than was, the one read last. It returns the file as
// it is now, nil for none. One that can't be read changes nothing.
func (w *Worker) keepLimit(was os.FileInfo) os.FileInfo {
	now, err := os.Stat(w.paths.SettingsFile())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return was
	}

	same := now == nil && was == nil ||
		now != nil && was != nil && os.SameFile(now, was) && now.ModTime().Equal(was.ModTime()) && now.Size() == was.Size()
	if same {
		return was
	}

	if set, err := store.New(w.paths).Settings(); err == nil {
		w.sb.SetLimit(set.HistoryLimit())
	}

	return now
}

// keepScreen saves what the screen shows, if it changed since the last save.
// It holds w.keepMu so it can't save a screen a clear has just wiped (see
// clearHistory).
func (w *Worker) keepScreen() {
	w.keepMu.Lock()
	defer w.keepMu.Unlock()

	if snap, ok := w.sb.Changed(); ok {
		_ = writeAtomic(w.paths.ScreenFile(w.sess.ID), snap)
	}
}

// clearHistory wipes the session's recorded history: its log, its screen, and
// the saved copy of the screen, which would otherwise keep what was cleared
// until the next save.
func (w *Worker) clearHistory() {
	w.keepMu.Lock()
	defer w.keepMu.Unlock()

	_ = w.sb.Clear()
	_ = os.Remove(w.paths.ScreenFile(w.sess.ID))
}

// writeAtomic writes data to path through a temporary file renamed over it, so a
// reader — or a reboot — never finds it half-written. It fails, writing
// nothing, once the session's directory is gone: the session has ended.
func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}

	tmp := f.Name()

	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err == nil {
		err = os.Rename(tmp, path)
	}

	if err != nil {
		_ = os.Remove(tmp)
	}

	return err
}
