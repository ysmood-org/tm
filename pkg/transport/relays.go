package transport

import (
	"context"
	"sync"
	"time"

	"github.com/tailscale/tailcat"
)

// relayList keeps the relay lists fetched, for every tunnel and share of the
// server. tailcat's own cache has whoever comes an hour after the last fetch
// wait for the next, most of a second from far away, which is longer than all
// the rest a connection takes: here they get the list there is, while a new one
// is fetched for the next. Relays hardly change, and when what the list says
// doesn't work (see distrust) the next connection does wait for a new one.
type relayList struct {
	mu    sync.Mutex
	lists map[string]fetchedRelays
	// fetching is the URLs whose list is being fetched behind a connection's back.
	fetching map[string]bool
}

type fetchedRelays struct {
	data []byte
	etag string
	at   time.Time
	// doubted is set once a connection made with the list failed.
	doubted bool
}

// relaysFresh is how old a list is used without a new one being fetched: what
// tailcat goes by, and relayFetchTimeout how long that fetch may take.
const (
	relaysFresh       = time.Hour
	relayFetchTimeout = 10 * time.Second
)

// relays is the lists every tunnel and share uses.
var relays = &relayList{lists: map[string]fetchedRelays{}, fetching: map[string]bool{}}

// Get is tailcat.DERPMapCache's: an old list is passed off as one just fetched,
// which is what has tailcat not wait for another.
func (l *relayList) Get(url string) (data []byte, etag string, at time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	f, ok := l.lists[url]
	if !ok || f.doubted || time.Since(f.at) < relaysFresh {
		return f.data, f.etag, f.at, ok
	}

	if !l.fetching[url] {
		l.fetching[url] = true

		go l.renew(url)
	}

	return f.data, f.etag, time.Now(), true
}

// Put is tailcat.DERPMapCache's.
func (l *relayList) Put(url string, data []byte, etag string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.lists[url] = fetchedRelays{data: data, etag: etag, at: time.Now()}

	return nil
}

// renew fetches the list at url anew. One that can't be had leaves the one
// there is, and the next connection to use that tries again.
func (l *relayList) renew(url string) {
	ctx, cancel := context.WithTimeout(context.Background(), relayFetchTimeout)
	defer cancel()

	_, _ = tailcat.FetchDERPMap(ctx, tailcat.DERPMapURL(url), honestRelays{l})

	l.mu.Lock()
	defer l.mu.Unlock()

	delete(l.fetching, url)
}

// distrust has the list at url, with which a connection failed, fetched anew
// before it is used again, unless it was a moment ago.
func (l *relayList) distrust(url string) {
	if url == "" {
		url = tailcat.DefaultDERPMapURL
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if f, ok := l.lists[url]; ok {
		f.doubted = true
		l.lists[url] = f
	}
}

// honestRelays is a relayList that says how old a list is.
type honestRelays struct{ *relayList }

func (l honestRelays) Get(url string) (data []byte, etag string, at time.Time, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	f, ok := l.lists[url]

	return f.data, f.etag, f.at, ok
}
