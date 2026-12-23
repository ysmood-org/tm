package app

import (
	"bufio"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"

	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/attach"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/tui"
)

// exportHistory carries out a /export-history (see tui.ActionExport): it
// saves the history of plan's session to plan's file, as plain text or with
// its colors, showing
// on one line how far it is, and leaves what came of it — how much went
// where, or why not — on that line, in the scrollback, as a /copy does (see
// copyItem). Ctrl-C stops the export; nothing of it is left then.
func exportHistory(api client.API, plan tui.Export, over string) {
	onLine(over, plan.Name, attach.ExportingNotice, func(line *copyLine) string {
		n, err := runExport(api, plan, line)

		switch {
		case errors.Is(err, errCopyStopped):
			return attach.ExportFailedNotice(plan.Name, "stopped")
		case err != nil:
			return attach.ExportFailedNotice(plan.Name, err.Error())
		}

		// How much comes first, as in a copy's line: before a long path.
		return attach.ExportedNotice(plan.Name, "("+tui.HumanBytes(n)+") to "+plan.Path)
	})
}

// runExport saves the history of plan's session to plan's file, telling line
// how far it is, and reports how many bytes the file holds.
func runExport(api client.API, plan tui.Export, line *copyLine) (int64, error) {
	hist, err := api.History(plan.NS, plan.ID)
	if err != nil {
		return 0, err
	}

	// Ctrl-C stops the export rather than tm: closing the history ends the
	// read of it, and what was written is removed.
	var stopped atomic.Bool

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)

	done := make(chan struct{})

	defer func() {
		signal.Stop(sig)
		close(done)

		_ = hist.Close()
	}()

	go func() {
		select {
		case <-sig:
			stopped.Store(true)

			_ = hist.Close()
		case <-done:
		}
	}()

	n, err := saveHistory(plan, hist, line.progress(0))
	if stopped.Load() {
		err = errCopyStopped
	}

	return n, err
}

// errExportExists is an export to a file that came to be there after the
// menu looked: nobody was asked whether to replace it.
var errExportExists = errors.New("a file of that name is there already")

// saveHistory writes history hist to plan's file, calling progress with how
// many bytes it has written, and reports how many the file holds. The file is
// the user's alone: a history holds whatever the session printed. It is
// written beside where it goes and moved there once whole, so an export that
// fails or is stopped leaves nothing, and one that replaces a file replaces it
// with all of the history or not at all.
func saveHistory(plan tui.Export, hist io.Reader, progress func(int64)) (n int64, err error) {
	tmp, err := os.CreateTemp(filepath.Dir(plan.Path), ".tm-export-*")
	if err != nil {
		return 0, err
	}

	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()

	out := &countWriter{w: tmp, progress: progress}

	// With its colors a history goes to the file as it is: the escape
	// sequences that style it are what a terminal, or less -R, draws from.
	if plan.Colors {
		_, err = io.Copy(out, hist)
	} else {
		err = writePlain(out, hist)
	}

	if cerr := tmp.Close(); err == nil {
		err = cerr
	}

	if err != nil {
		return out.n, err
	}

	if !plan.Overwrite {
		if _, serr := os.Lstat(plan.Path); serr == nil {
			return out.n, errExportExists
		}
	}

	return out.n, os.Rename(tmp.Name(), plan.Path)
}

// countWriter writes to w, telling progress how many bytes have gone to it.
type countWriter struct {
	w        io.Writer
	n        int64
	progress func(int64)
}

func (c *countWriter) Write(p []byte) (int, error) {
	k, err := c.w.Write(p)
	c.n += int64(k)
	c.progress(c.n)

	return k, err
}

// writePlain copies history hist to w without its colors and its links: the
// text alone, as an editor or a search reads it. A history is lines of text
// with the escape sequences that style them (see server.Core.History), none
// of which goes over a line's end, so it is cleaned a line at a time.
func writePlain(w io.Writer, hist io.Reader) error {
	in, out := bufio.NewReader(hist), bufio.NewWriter(w)

	for {
		line, rerr := in.ReadString('\n')

		if line != "" {
			if _, werr := out.WriteString(ansi.Strip(line)); werr != nil {
				return werr
			}
		}

		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				return rerr
			}

			return out.Flush()
		}
	}
}
