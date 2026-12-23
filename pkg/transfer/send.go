// Package transfer copies one file or folder over a copy stream (see
// proto.KindCopy): Send walks the item and streams it, entry by entry, and
// Receiver writes what arrives beside its destination, moving it into place
// once all of it is there. The client runs one end on the machine it is on,
// and the server of the other machine runs the other.
package transfer

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
)

const (
	// chunk is how much of a file one MsgData frame carries: what a frame
	// sends in a single write.
	chunk = 32 << 10
	// maxSkipped is how many of the entries left out a copy names.
	maxSkipped = 5
	// replyGrace is how long a sender whose stream broke waits for the other
	// end's reason, which was sent before it closed the stream.
	replyGrace = 2 * time.Second
)

// Scan counts what copying the item at path sends, for the progress shown.
func Scan(path string) (proto.CopyStat, error) {
	stat := proto.CopyStat{Name: filepath.Base(path)}

	w := walk{
		visit: func(_, _ string, info fs.FileInfo) error {
			if info.Mode().IsRegular() {
				stat.Files++
				stat.Bytes += info.Size()
			}

			return nil
		},
		skip: func(string) {},
	}

	return stat, w.from(path, "", nil)
}

// walk goes through an item to copy: the item itself, then, of a folder, all it
// holds, in lexical order. A link is what it leads to, wherever it is, as scp has
// it: the other machine doesn't have what a link points to.
type walk struct {
	// visit is given each file and folder, and whatever else there is: where it
	// is, and its path within the item, "" for the item itself.
	visit func(path, rel string, info fs.FileInfo) error
	// skip is given the path within the item of each link that leads nowhere, or
	// to a folder it is in, which would never end.
	skip func(rel string)
}

// from goes through what is at path, rel within the item. within is the folders
// it is in, the item's own first.
func (w walk) from(path, rel string, within []fs.FileInfo) error {
	info, err := os.Stat(path)
	if err != nil {
		// What may not be read ends the copy, behind a link as anywhere.
		if link, lerr := os.Lstat(path); rel != "" && lerr == nil && link.Mode()&fs.ModeSymlink != 0 &&
			!errors.Is(err, fs.ErrPermission) {
			w.skip(rel)

			return nil
		}

		return err
	}

	if !info.IsDir() {
		return w.visit(path, rel, info)
	}

	if slices.ContainsFunc(within, func(dir fs.FileInfo) bool { return os.SameFile(dir, info) }) {
		w.skip(rel)

		return nil
	}

	if err := w.visit(path, rel, info); err != nil {
		return err
	}

	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}

	within = append(slices.Clip(within), info)

	for _, e := range entries {
		sub := e.Name()
		if rel != "" {
			sub = rel + "/" + sub
		}

		if err := w.from(filepath.Join(path, e.Name()), sub, within); err != nil {
			return err
		}
	}

	return nil
}

// connError is a failure of the stream itself, rather than of reading what
// is copied: the other end is gone, or said why it gave up and closed.
type connError struct{ error }

// Send streams the item at path on c, whose copy the other end has accepted,
// and returns once that end says it has all of it in place. It tells progress
// how many bytes of files it has sent so far, as it goes. A file or folder it
// can't read ends the copy, which the other end then discards; the devices,
// sockets and pipes a copy can't carry, and the links that can't be followed (see
// walk), are left out and named in the result.
func Send(c *proto.Conn, path string, progress func(sent int64)) (proto.CopyStat, error) {
	// The other end keeps the stream alive while it only listens, and so must
	// this one: it reads nothing but that end's verdict.
	c.KeepAlive(proto.PingEvery, proto.PingTimeout)

	reply := make(chan error, 1)

	go func() {
		_, err := proto.ReadReply(c)
		reply <- err
	}()

	s := &sender{c: c, progress: progress, buf: make([]byte, chunk)}

	err := walk{visit: s.visit, skip: s.skip}.from(path, "", nil)
	if err == nil {
		err = s.write(proto.MsgDone, s.stat)
	}

	var broken connError

	switch {
	case err == nil:
		return s.stat, <-reply
	case errors.As(err, &broken):
		// The other end gave up: what it said, sent before it closed the
		// stream, is the reason.
		select {
		case rerr := <-reply:
			if rerr != nil {
				err = rerr
			}
		case <-time.After(replyGrace):
		}
	default:
		_ = c.WriteString(proto.MsgError, err.Error())
	}

	return s.stat, err
}

// sender is one Send under way.
type sender struct {
	c        *proto.Conn
	progress func(int64)
	buf      []byte
	stat     proto.CopyStat
}

// write sends one frame with a JSON payload.
func (s *sender) write(t proto.MsgType, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}

	if err := s.c.Write(t, data); err != nil {
		return connError{err}
	}

	return nil
}

// visit sends one entry of the walk.
func (s *sender) visit(path, rel string, info fs.FileInfo) error {
	e := proto.CopyEntry{
		Path:  rel,
		Mode:  uint32(info.Mode().Perm()),
		MTime: info.ModTime().UnixNano(),
	}

	switch mode := info.Mode(); {
	case mode.IsRegular():
		return s.file(path, e)
	case mode.IsDir():
		e.Type = proto.EntryDir
	default:
		if rel == "" {
			return errors.New("not a file or a folder: " + path)
		}

		s.skip(e.Path)

		return nil
	}

	return s.write(proto.MsgEntry, e)
}

// skip notes an entry left out.
func (s *sender) skip(path string) {
	if len(s.stat.Skipped) < maxSkipped {
		s.stat.Skipped = append(s.stat.Skipped, path)
	} else {
		s.stat.SkippedMore++
	}
}

// file sends a file: its entry, then what it holds.
func (s *sender) file(path string, e proto.CopyEntry) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}

	defer func() { _ = f.Close() }()

	e.Type = proto.EntryFile

	if info, err := f.Stat(); err == nil {
		e.Size = info.Size()
	}

	if err := s.write(proto.MsgEntry, e); err != nil {
		return err
	}

	for {
		n, err := f.Read(s.buf)
		if n > 0 {
			if werr := s.c.Write(proto.MsgData, s.buf[:n]); werr != nil {
				return connError{werr}
			}

			s.stat.Bytes += int64(n)

			if s.progress != nil {
				s.progress(s.stat.Bytes)
			}
		}

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return err
		}
	}

	s.stat.Files++

	return nil
}
