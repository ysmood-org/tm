//go:build unix

package server

import (
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
)

// A drive is typed by the session's worker, which says what it can't type.
func TestDrive(t *testing.T) {
	c := setupCtl(t)

	const id = "live"

	c.save(id, os.Getpid())
	c.startWorker(id)

	out, err := c.Drive(id, proto.Drive{Text: "echo dr$((40+2))iven", Enter: true})
	c.E(err)
	c.Eq(out.Outcome, proto.DriveTyped)

	deadline := time.Now().Add(10 * time.Second)

	for {
		hist, err := c.History(testNamespace, id)
		c.E(err)

		data, _ := io.ReadAll(hist)
		_ = hist.Close()

		if strings.Contains(string(data), "dr42iven") {
			break
		}

		if time.Now().After(deadline) {
			c.Fatalf("never ran what was typed: %q", data)
		}

		time.Sleep(20 * time.Millisecond)
	}

	_, err = c.Drive(id, proto.Drive{Keys: []string{"hyper-x"}})
	c.Has(err.Error(), "not a key: hyper-x")
}

// A worker from before the request ignores it and closes: the session is said
// to be one an older tm started, not left to look dead.
func TestDriveOlderWorker(t *testing.T) {
	c := setupCtl(t)

	const id = "old"

	c.save(id, os.Getpid())

	ln, err := proto.Listen(proto.SockAddr(c.paths, id))
	c.E(err)
	c.Cleanup(func() { _ = ln.Close() })

	c.Go(func() {
		nc, aerr := ln.Accept()
		if aerr != nil {
			return
		}

		// What serveRequest does with a request it doesn't know.
		_, _, _ = proto.NewConn(nc).Read()
		_ = nc.Close()
	})

	_, err = c.Drive(id, proto.Drive{Text: "x"})
	c.Is(err, errOlderWorker)
}

// An answer too large for a frame is an error the client gets, where it used
// to get nothing, and wait for good.
func TestAnswerTooLarge(t *testing.T) {
	ts := setupServer(t)

	for _, id := range []string{"one", "two"} {
		ts.E(ts.srv.core.st.SaveSession(store.Session{
			ID: id, Name: strings.Repeat(id, proto.MaxPayload/4), Namespace: testNamespace,
			PID: os.Getpid(), CreatedAt: time.Unix(1, 0),
		}))
	}

	_, err := ts.c.Sessions(testNamespace)
	ts.Has(err.Error(), "the answer is too large to send")
}
