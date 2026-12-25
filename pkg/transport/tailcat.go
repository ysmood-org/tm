// Package transport carries tm's streams between machines over tailcat: one
// tailcat server per shared namespace, and a tunnel per remote namespace a
// server connects to. tailcat promises no API stability, so this is the only
// package that imports it.
package transport

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/tailscale/tailcat"
	"github.com/ysmood-org/tm/pkg/proto"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// port is the port a shared namespace listens on at its tailcat address. Any
// would do: the address alone picks the namespace.
const port = 7

// Keys is what keeps a shared namespace's address the same across restarts:
// the server's node key, the pre-shared key, and the relay region the address
// names. It is a secret — the address is derived from it — so it is stored 0600.
type Keys struct {
	Node key.NodePrivate      `json:"node"`
	PSK  tailcat.PresharedKey `json:"psk"`
	// Region is the number of the relay region picked when the namespace was
	// first shared (0 until then). The address names the region by this number,
	// which both ends look up in the relay list, so it stays short and keeps
	// working when the region's relays move.
	Region tailcfg.DERPRegionID `json:"region,omitempty"`
}

// NewKeys makes the keys for a newly shared — or rotated — namespace.
func NewKeys() *Keys {
	return &Keys{Node: key.NewNode(), PSK: tailcat.NewPresharedKey()}
}

// Identity is the key a machine proves who it is with, on each stream it opens
// to a namespace shared elsewhere: the namespace's server lets machines in by
// the public half. It is a secret, so it is stored 0600.
type Identity struct {
	Key ed25519.PrivateKey `json:"key"`
}

// NewIdentity makes an identity.
func NewIdentity() *Identity {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		panic(err)
	}

	return &Identity{Key: priv}
}

// Public is the public half of the identity, as Share.Identify reports it.
func (id *Identity) Public() string {
	pub, _ := id.Key.Public().(ed25519.PublicKey)

	return base64.RawURLEncoding.EncodeToString(pub)
}

// ValidPublic reports whether s is the public half of an identity, as Public
// writes it.
func ValidPublic(s string) bool {
	pub, err := base64.RawURLEncoding.DecodeString(s)

	return err == nil && len(pub) == ed25519.PublicKeySize
}

// proofContext is signed along with a tunnel's key, so a proof is good for
// nothing else.
const proofContext = "tm: stream from the machine with this tailcat key\x00"

// proofSize is the length of the proof a tunnel opens each stream with: the
// public key, then the signature.
const proofSize = ed25519.PublicKeySize + ed25519.SignatureSize

// proof is what a tunnel connecting with tailcat key node opens each stream
// with, to prove it is id's: id's public key, and its signature of node. The
// tunnel's key is new for each tunnel and only its holder can send from it, so
// whoever sees a proof can't use it.
func (id *Identity) proof(node key.NodePublic) []byte {
	pub, _ := id.Key.Public().(ed25519.PublicKey)

	return append(pub, ed25519.Sign(id.Key, node.AppendTo([]byte(proofContext)))...)
}

// ErrNoProof is a stream that didn't open with a valid proof of who sent it.
var ErrNoProof = errors.New("the stream carries no valid proof of its machine")

// proofTimeout bounds the wait for a stream's proof.
const proofTimeout = 10 * time.Second

// Logf is a printf-style logger.
type Logf func(format string, args ...any)

// Options configures tailcat for both ends.
type Options struct {
	// DERPMapURL is where the relay list is fetched from; empty uses tailcat's
	// default. Pointing it at a list of one's own relays runs tm without
	// Tailscale's public ones (and lets the tests run offline).
	DERPMapURL string
	// WholeAddr has the address of what Listen shares carry the details of its
	// relay, rather than a number to look up in the relay list: a machine
	// reaches it without knowing of the list. Such an address is longer, and
	// good only while the relay stays where it is.
	WholeAddr bool
	// Logf receives tailcat's diagnostics, with the address redacted.
	Logf Logf
	// Identity is who a tunnel's streams say they are from. Nil, each tunnel
	// makes up its own, which no server has let in before.
	Identity *Identity
}

// verbose matches what starts tailcat's verbose debug lines, after the name of
// the part of it that says them, if any: "[v1] Accept: ...", "wg: [v2] peer...".
var verbose = regexp.MustCompile(`^([\w.-]+: )*\[v\d?\]`)

// logf wraps opt.Logf so it never writes secret, and drops tailcat's verbose
// debug lines: a few every minute for each connection, for good.
func (opt Options) logf(secret string) func(string, ...any) {
	return func(format string, args ...any) {
		if opt.Logf == nil || verbose.MatchString(format) {
			return
		}

		// A part of tailcat may pass a line on whole, as an argument.
		msg := strings.TrimSpace(strings.ReplaceAll(fmt.Sprintf(format, args...), secret, "<address>"))
		if verbose.MatchString(msg) {
			return
		}

		opt.Logf("tailcat: %s", msg)
	}
}

// Share is one shared namespace's tailcat listener.
type Share struct {
	srv  *tailcat.Server
	ln   net.Listener
	addr string
	// relay is the relay region the address names (see regionName).
	relay string

	closing sync.Once
	closed  error
}

// Listen brings up the tailcat server for keys and listens on it. When keys
// has no region yet, or its region left the relay list, the nearest one is
// picked and recorded in keys for the caller to save.
func Listen(ctx context.Context, keys *Keys, opt Options) (*Share, error) {
	region, err := pickRegion(ctx, keys, opt)
	if err != nil {
		return nil, err
	}

	addr := Addr(keys)
	if opt.WholeAddr {
		addr = wholeAddr(keys, region)
	}

	srv := &tailcat.Server{
		Key:          keys.Node,
		PresharedKey: keys.PSK,
		Region:       region,
		DERPMapURL:   opt.DERPMapURL,
		DERPMapCache: relays,
		Logf:         opt.logf(addr),
	}

	ln, err := srv.Listen(ctx, "tcp", ":"+strconv.Itoa(port))
	if err != nil {
		_ = srv.Close()

		return nil, err
	}

	return &Share{srv: srv, ln: ln, addr: addr, relay: regionName(region)}, nil
}

// pickRegion returns the relay region keys names, picking the nearest one
// first when it names none — or one the relay list no longer has, which no
// address can reach.
func pickRegion(ctx context.Context, keys *Keys, opt Options) (*tailcfg.DERPRegion, error) {
	dm, err := fetchRelays(ctx, opt.DERPMapURL)
	if err != nil {
		return nil, err
	}

	ci := tailcat.ConnInfo{RegionID: keys.Region}
	if keys.Region == 0 || dm.Regions[keys.Region] == nil {
		ci.RegionID = -1 // the nearest
	}

	if err := ci.Expand(ctx, tailcat.ExpandForServer, dm); err != nil {
		return nil, err
	}

	keys.Region = ci.Region[0].RegionID

	return ci.Region[0], nil
}

// fetchRelays is the relay list at url, tailcat's own for "", for a server.
func fetchRelays(ctx context.Context, url string) (*tailcfg.DERPMap, error) {
	fetch := []any{tailcat.ExpandForServer, relays}
	if url != "" {
		fetch = append(fetch, tailcat.DERPMapURL(url))
	}

	return tailcat.FetchDERPMap(ctx, fetch...)
}

// CheckRelays reports what is wrong with the relay list at url, if anything: it
// can't be fetched from here, or it names no relay.
func CheckRelays(ctx context.Context, url string) error {
	dm, err := fetchRelays(ctx, url)
	if err != nil {
		return err
	}

	for _, r := range dm.Regions {
		if r == nil {
			continue
		}

		for _, n := range r.Nodes {
			if n != nil && !n.STUNOnly {
				return nil
			}
		}
	}

	return errors.New("the list names no relay")
}

// Addr is the address of the namespace shared with keys, which must name a
// region: the server's keys, the pre-shared key, and the region's number.
func Addr(keys *Keys) string {
	ci := connInfo(keys)
	ci.RegionID = keys.Region

	return string(ci.Addr())
}

// wholeAddr is Addr with the details of region, in place of its number (see
// Options.WholeAddr).
func wholeAddr(keys *Keys, region *tailcfg.DERPRegion) string {
	ci := connInfo(keys)
	ci.Region = []*tailcfg.DERPRegion{region}

	return string(ci.Addr())
}

// connInfo is what an address says of the server with keys, but for its region.
func connInfo(keys *Keys) tailcat.ConnInfo {
	return tailcat.ConnInfo{
		ServerPublic:      tailcat.NodePublic{NodePublic: keys.Node.Public()},
		ServerDiscoPublic: tailcat.DiscoPublicForNode(keys.Node),
		PresharedKey:      keys.PSK,
	}
}

// Addr is the namespace's tailcat address, which a machine needs to reach it
// (and to be let in).
func (s *Share) Addr() string { return s.addr }

// Relay is the relay region the address names, where machines reach the
// namespace until a direct path is found.
func (s *Share) Relay() string { return s.relay }

// Links is how the machine at the other end of each of streams, which Accept
// returned, is reached: the zero Link for one whose tunnel is gone. The bytes
// are the tunnel's, whichever stream carried them.
func (s *Share) Links(streams []net.Conn) []proto.Link {
	out := make([]proto.Link, len(streams))
	st := s.srv.Status()

	for i, nc := range streams {
		node, ok := s.srv.PeerKey(nc.RemoteAddr())
		if !ok {
			continue
		}

		if p := st.Peer[node]; p != nil {
			out[i] = link(p.CurAddr, s.relay)
			out[i].Sent, out[i].Received = p.TxBytes, p.RxBytes
		}
	}

	return out
}

// Accept waits for the next stream from a client.
func (s *Share) Accept() (net.Conn, error) {
	nc, err := s.ln.Accept()
	if err != nil {
		return nil, err
	}

	return newStream(nc), nil
}

// Identify reads the proof a stream Accept returned opens with, and returns
// the public key of the machine that sent it — checked against the tailcat key
// the stream came from, which the tunnel authenticated.
func (s *Share) Identify(nc net.Conn) (string, error) {
	node, ok := s.srv.PeerKey(nc.RemoteAddr())
	if !ok {
		return "", ErrNoProof
	}

	_ = nc.SetReadDeadline(time.Now().Add(proofTimeout))

	p := make([]byte, proofSize)
	if _, err := io.ReadFull(nc, p); err != nil {
		return "", err
	}

	_ = nc.SetReadDeadline(time.Time{})

	pub := ed25519.PublicKey(p[:ed25519.PublicKeySize])

	if !ed25519.Verify(pub, node.AppendTo([]byte(proofContext)), p[ed25519.PublicKeySize:]) {
		return "", ErrNoProof
	}

	return base64.RawURLEncoding.EncodeToString(pub), nil
}

// StopAccepting stops taking new streams, leaving the open ones up until Close.
func (s *Share) StopAccepting() { _ = s.ln.Close() }

// Close stops listening and shuts the tailcat server down. Closing it again
// does nothing.
func (s *Share) Close() error {
	s.closing.Do(func() {
		_ = s.ln.Close()
		s.closed = s.srv.Close()
	})

	return s.closed
}

// Tunnel reaches one remote namespace at its tailcat address.
type Tunnel struct {
	c     *tailcat.Client
	proof []byte
	// relayURL is where its relay list is from (see Options.DERPMapURL), and
	// whole is set when its address needs none: it carries its relay.
	relayURL string
	whole    bool

	// since is when its first stream opened, in UnixNano, and sent and received
	// the bytes its streams carried (see Link).
	since, sent, received atomic.Int64
}

// ErrBadAddress is an address that isn't a tailcat address.
var ErrBadAddress = errors.New("not a tailcat address")

// CleanAddr strips what a copy and paste of an address can add — line breaks
// where a terminal wrapped it, spaces — and checks what is left is an address.
func CleanAddr(s string) (string, error) {
	addr := strings.Join(strings.Fields(s), "")

	if _, err := tailcat.ParseAddr(tailcat.Addr(addr)); err != nil {
		return "", ErrBadAddress
	}

	return addr, nil
}

// NewTunnel prepares a tunnel to the namespace at addr, whose streams say they
// are opt.Identity's. It connects on first use.
func NewTunnel(addr string, opt Options) *Tunnel {
	id := opt.Identity
	if id == nil {
		id = NewIdentity()
	}

	// A new tailcat key for each tunnel: the server knows nothing of it, so it
	// is quick to connect, and no two tunnels share one at the relay.
	node := key.NewNode()

	c := tailcat.NewClient(tailcat.Addr(addr))
	c.Key = node
	c.DERPMapURL = opt.DERPMapURL
	c.DERPMapCache = relays
	c.Logf = opt.logf(addr)

	ci, err := tailcat.ParseAddr(tailcat.Addr(addr))
	whole := err == nil && len(ci.Region) > 0

	return &Tunnel{c: c, proof: id.proof(node.Public()), relayURL: opt.DERPMapURL, whole: whole}
}

// Dial opens a stream to the remote namespace's server, opening it with the
// proof of who it is from.
func (t *Tunnel) Dial(ctx context.Context) (net.Conn, error) {
	tc, err := t.c.DialTCPPort(ctx, port)
	if err != nil {
		relays.distrust(t.relayURL)

		return nil, err
	}

	t.since.CompareAndSwap(0, time.Now().UnixNano())

	nc := counted{Conn: tc, t: t}

	if d, ok := ctx.Deadline(); ok {
		_ = nc.SetWriteDeadline(d)
	}

	if _, err := nc.Write(t.proof); err != nil {
		_ = nc.Close()

		return nil, err
	}

	_ = nc.SetWriteDeadline(time.Time{})

	return newStream(nc), nil
}

// Used reports whether a stream was ever opened through the tunnel: its relay,
// and the machine at the other end, answered.
func (t *Tunnel) Used() bool { return t.since.Load() != 0 }

// Ping registers with the remote server again — what a client must do once that
// server restarted, which forgets it. How long it took says nothing: tailcat
// waits for the server's answer the first time only (see Link for the round
// trip).
func (t *Tunnel) Ping(ctx context.Context) error {
	_, err := t.c.Ping(ctx)

	return err
}

// Link reports how the tunnel reaches the remote server: directly once NAT
// traversal found a path, through the relay otherwise. Asking also nudges the
// tunnel towards a direct path. With an error, the server didn't answer, and
// the path and its round trip are left out.
func (t *Tunnel) Link(ctx context.Context) (proto.Link, error) {
	var l proto.Link

	r, err := repeat(ctx, pingAgain, t.c.DiscoPing)
	if err == nil {
		l = link(r.Endpoint, t.Relay())
		l.RTT = time.Duration(r.LatencySeconds * float64(time.Second))
	}

	l.Sent, l.Received = t.sent.Load(), t.received.Load()

	if at := t.since.Load(); at != 0 {
		l.Since = time.Unix(0, at)
	}

	return l, err
}

// pingAgain is how long a ping's answer is waited for before another is sent: a
// ping is a packet, which can get lost, and most machines answer well within
// it.
const pingAgain = 400 * time.Millisecond

// repeat runs ask until one run of it has an answer, starting another each time
// the ones before had none for every. An answer that comes late still counts.
// An error is an answer too.
func repeat[T any](ctx context.Context, every time.Duration, ask func(context.Context) (T, error)) (T, error) {
	type answer struct {
		res T
		err error
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // the runs still waiting

	got := make(chan answer)

	again := time.NewTicker(every)
	defer again.Stop()

	for {
		go func() {
			res, err := ask(ctx)

			select {
			case got <- answer{res, err}:
			case <-ctx.Done():
			}
		}()

		select {
		case a := <-got:
			return a.res, a.err
		case <-again.C:
		case <-ctx.Done():
			var none T

			return none, ctx.Err()
		}
	}
}

// Relay is the relay region the tunnel goes through until it is direct (see
// regionName); empty until the tunnel is up. An address that carries its relay
// (see Options.WholeAddr) doesn't say what that is called, so it goes by its host
// here: only the machine that shares the namespace knows its name.
func (t *Tunnel) Relay() string {
	r := t.c.DERPRegion()
	if t.whole {
		return relayHost(r)
	}

	return regionName(r)
}

// link is a path to a machine: direct, to endpoint, when there is one, else
// through the relay region called region.
func link(endpoint, region string) proto.Link {
	if endpoint != "" {
		return proto.Link{Path: proto.PathDirect, Via: endpoint}
	}

	return proto.Link{Path: proto.PathRelayed, Via: region}
}

// regionName is what a relay region is called: its name and code, "Tokyo
// (tok)", or the one of them the relay list has, or, with neither, its host.
func regionName(r *tailcfg.DERPRegion) string {
	if r == nil {
		return ""
	}

	name, code := Printable(r.RegionName), Printable(r.RegionCode)

	switch {
	case name == "" && code == "":
		return relayHost(r)
	case name == "" || name == code:
		return code
	case code == "":
		return name
	}

	return name + " (" + code + ")"
}

// relayHost is the host of relay region r's first relay.
func relayHost(r *tailcfg.DERPRegion) string {
	if r == nil {
		return ""
	}

	for _, n := range r.Nodes {
		if n != nil && !n.STUNOnly {
			return Printable(n.HostName)
		}
	}

	return ""
}

// Printable is s, which a relay list or another machine says, without what would
// do something to the terminal it is shown on.
func Printable(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}

		return -1
	}, s))
}

// counted is a tunnel's stream, whose bytes the tunnel counts.
type counted struct {
	net.Conn

	t *Tunnel
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.t.received.Add(int64(n))

	return n, err
}

func (c counted) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.t.sent.Add(int64(n))

	return n, err
}

// Close shuts the tunnel down.
func (t *Tunnel) Close() error { return t.c.Close() }
