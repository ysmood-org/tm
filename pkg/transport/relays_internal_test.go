package transport

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tailscale/tailcat"
	"github.com/ysmood/got"
)

// A relay list more than an hour old is used as it is, with no wait, while a new
// one is fetched for the next connection. Only one that a connection failed with
// is waited for.
func TestRelayListRenewedBehind(t *testing.T) {
	g := got.T(t)
	g.PanicAfter(30 * time.Second)

	var fetches atomic.Int32

	answer := make(chan struct{}, 10) // the list's server answers once for each

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		<-answer

		_, _ = w.Write([]byte(`{"Regions":{}}`))
	}))
	defer srv.Close()
	defer close(answer)

	l := &relayList{lists: map[string]fetchedRelays{}, fetching: map[string]bool{}}
	fetch := func() {
		g.Helper()

		_, err := tailcat.FetchDERPMap(context.Background(), tailcat.DERPMapURL(srv.URL), l)
		g.E(err)
	}
	age := func() {
		l.mu.Lock()
		defer l.mu.Unlock()

		f := l.lists[srv.URL]
		f.at = f.at.Add(-2 * relaysFresh)
		l.lists[srv.URL] = f
	}
	renewed := func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()

		return !l.fetching[srv.URL] && time.Since(l.lists[srv.URL].at) < relaysFresh
	}

	answer <- struct{}{}

	fetch() // the first is waited for
	fetch()
	g.Eq(fetches.Load(), int32(1))

	age()
	fetch() // while its server has yet to answer
	fetch()
	g.False(renewed())

	answer <- struct{}{}

	for !renewed() {
		time.Sleep(time.Millisecond)
	}

	g.Eq(fetches.Load(), int32(2)) // one for the two

	// One doubted is not fetched again when it is new, as when a machine is off.
	l.distrust(srv.URL)
	fetch()
	g.Eq(fetches.Load(), int32(2))

	age()

	answer <- struct{}{}

	fetch()
	g.Eq(fetches.Load(), int32(3))
	g.True(renewed())
}

// A ping that gets no answer is sent again well before it is given up, and the
// first answer, whichever ping it is to, is the one.
func TestRepeat(t *testing.T) {
	g := got.T(t)
	ctx := context.Background()

	var asked atomic.Int32

	lost := func(n int32) func(context.Context) (int32, error) {
		return func(ctx context.Context) (int32, error) {
			at := asked.Add(1)
			if at <= n {
				<-ctx.Done()

				return 0, ctx.Err()
			}

			return at, nil
		}
	}

	at, err := repeat(ctx, time.Hour, lost(0))
	g.E(err)
	g.Eq(at, int32(1))

	asked.Store(0)

	at, err = repeat(ctx, time.Millisecond, lost(2))
	g.E(err)
	g.Gte(at, int32(3))

	asked.Store(0)

	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()

	_, err = repeat(short, time.Millisecond, lost(1<<30))
	g.Is(err, context.DeadlineExceeded)
	g.Gt(asked.Load(), int32(1))

	refused := errors.New("refused")
	_, err = repeat(ctx, time.Hour, func(context.Context) (int, error) { return 0, refused })
	g.Is(err, refused)
}

// tailcat's debug lines stay out of the log, whichever part of it says them, and
// the others go in without the address.
func TestLogfDropsVerbose(t *testing.T) {
	g := got.T(t)

	var said []string

	logf := Options{Logf: func(format string, args ...any) {
		g.Eq(format, "tailcat: %s")

		said = append(said, args[0].(string))
	}}.logf("tcSECRET")

	logf("[v1] Accept: %s", "TCP")
	logf("wg: [v2] peer(%s) - Sending keepalive packet", "a")
	logf("%s", "netcheck: [v1] report: udp=true")
	logf("magicsock: derp-1: [v1] backoff: %d msec", 10)
	g.Len(said, 0)

	logf("magicsock: disco: node %s now using [v6]:1", "tcSECRET")
	g.Eq(said, []string{"magicsock: disco: node <address> now using [v6]:1"})
}
