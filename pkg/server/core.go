// Package server is the side of tm that owns its state: the session and
// namespace records, the session workers, and the requests clients make of them.
// Clients reach it only through the client.API it implements.
package server

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/dirs"
	"github.com/ysmood-org/tm/pkg/lock"
	"github.com/ysmood-org/tm/pkg/naming"
	"github.com/ysmood-org/tm/pkg/proc"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/store"
)

// Core carries out every client request over a store and its session workers.
type Core struct {
	st *store.Store
	// exe is tm's own binary, which a session's worker runs (see Spawn).
	exe  string
	host func() string
	// reapMu keeps reaps to one at a time (see Reap).
	reapMu sync.Mutex
	// nameMu is held from proposing a new session's name to recording it, so
	// sessions started at once in one directory get a name each.
	nameMu sync.Mutex
	// onRestart, when set, is told the id of each session restarted.
	onRestart func(id string)
	// often is the directories the user goes to often (see KnownDirs):
	// zoxide's.
	often func() []string
}

// NewCore builds a Core over st, starting session workers from exe.
func NewCore(st *store.Store, exe string) *Core {
	return &Core{st: st, exe: exe, host: sync.OnceValue(store.HostName), often: dirs.Zoxide}
}

// Store is the store the core keeps its records in.
func (c *Core) Store() *store.Store { return c.st }

// Host is this machine's name.
func (c *Core) Host() string { return c.host() }

// Namespaces lists every namespace, making the default one first on a fresh
// home.
func (c *Core) Namespaces() ([]proto.Namespace, error) {
	if _, err := c.st.EnsureDefaultNamespace(); err != nil {
		return nil, err
	}

	return c.st.ListNamespaces()
}

// CreateNamespace makes a new, empty local namespace.
func (c *Core) CreateNamespace(name string) (proto.Namespace, error) {
	return c.st.CreateNamespace(name)
}

// RenameNamespace renames a local namespace.
func (c *Core) RenameNamespace(id, name string) error { return c.st.RenameNamespace(id, name) }

// DropNamespace drops a namespace (see store.DeleteNamespace).
func (c *Core) DropNamespace(id string) error { return c.st.DeleteNamespace(id) }

// Sessions lists the sessions in ns, restarting dead ones first (see Reap).
func (c *Core) Sessions(ns string) ([]proto.Session, error) {
	if _, err := c.Reap(); err != nil {
		return nil, err
	}

	list, err := c.st.ListByNamespace(ns)
	if err != nil {
		return nil, err
	}

	homes := dirs.Homes()

	for i := range list {
		list[i] = c.withTraffic(withLiveCwd(list[i], homes))
	}

	return list, nil
}

// Session looks one session up by id.
func (c *Core) Session(_, id string) (proto.Session, error) {
	s, err := c.st.GetSession(id)
	if err != nil {
		return s, err
	}

	return c.withTraffic(withLiveCwd(s, dirs.Homes())), nil
}

// withTraffic is s with what it has carried, when it forwards a port.
func (c *Core) withTraffic(s proto.Session) proto.Session {
	if s.Forward != nil {
		s.Traffic = c.st.Traffic(s.ID)
	}

	return s
}

// withLiveCwd is s with where its shell is working now in place of where it
// started, so the lists show where each session is rather than where it once
// was. Asked at listing time — a few syscalls a session — rather than tracked,
// so it is never stale and costs nothing between listings. s keeps the start
// directory when the live one can't be read: on Windows, or for a session whose
// worker hasn't recorded its shell yet. homes is the user's home directory (see
// dirs.Homes), which s says when it works there.
func withLiveCwd(s proto.Session, homes []string) proto.Session {
	if dir := proc.ForegroundCwd(s.ShellPID); dir != "" {
		s.Cwd = dir
	}

	s.Home = dirs.HomeOf(s.Cwd, homes, string(filepath.Separator))

	return s
}

// ProposeName suggests a unique default name for a new session in ns, from the
// directory it starts in (see naming.Generate).
func (c *Core) ProposeName(ns, cwd string) (string, error) {
	base := naming.Generate(cwd, time.Now())
	taken := map[string]bool{}

	sessions, err := c.st.ListByNamespace(ns)
	if err != nil {
		return "", err
	}

	for _, s := range sessions {
		taken[s.Name] = true
	}

	return naming.Unique(base, taken), nil
}

// KnownDirs is the directories the user of this machine goes to often: where
// sessions were started lately, and what zoxide knows. It is what the
// directory picker of another machine lists for a namespace of this one.
func (c *Core) KnownDirs(string) (proto.Dirs, error) {
	home, _ := os.UserHomeDir()
	out := proto.Dirs{Home: home}

	for _, key := range c.st.Recent() {
		if path, ok := dirs.FromRecentKey(key); ok && dirs.IsDir(path) {
			out.Recent = append(out.Recent, path)
		}
	}

	for _, path := range c.often() {
		if dirs.IsDir(path) {
			out.Often = append(out.Often, path)
		}
	}

	return out, nil
}

// ListDir is what directory dir of this machine holds, "~" being the home
// directory.
func (c *Core) ListDir(_, dir string) (proto.DirList, error) {
	path, err := dirs.Expand(dir)
	if err != nil {
		return proto.DirList{}, err
	}

	return dirs.List(path)
}

// CreateSession writes a new session record and starts its detached worker,
// whose shell runs in the request's directory with its environment and shell.
func (c *Core) CreateSession(req proto.CreateSession) (proto.Session, error) {
	id, err := c.newSessionID(req.ID)
	if err != nil {
		return proto.Session{}, err
	}

	// Refused here, where it can be said: a shell that can't start in it only
	// takes its worker down.
	if err := checkDir(req.Cwd); err != nil {
		return proto.Session{}, err
	}

	sess := store.Session{
		ID:        id,
		Name:      req.Name,
		Namespace: req.NS,
		Shell:     req.Shell, // empty: the worker picks the platform's default
		Cwd:       req.Cwd,
		CreatedAt: time.Now(),
		Forward:   req.Forward,
	}
	if err := c.saveNamed(sess); err != nil {
		return proto.Session{}, err
	}

	if err := Spawn(c.exe, c.st.Paths(), sess, req.Env); err != nil {
		err = c.whyNotStarted(sess.ID, err)
		_ = c.st.DeleteSession(sess.ID)

		return proto.Session{}, err
	}

	if sess, err = c.st.GetSession(sess.ID); err != nil {
		return proto.Session{}, errEndedAtOnce
	}

	return sess, nil
}

// saveNamed records the new session sess under the name it was given (see
// store.SessionName), or, given none, under the one the menu proposes.
func (c *Core) saveNamed(sess store.Session) error {
	c.nameMu.Lock()
	defer c.nameMu.Unlock()

	var err error

	if strings.TrimSpace(sess.Name) == "" {
		if sess.Name, err = c.ProposeName(sess.Namespace, sess.Cwd); err != nil {
			return err
		}
	}

	if sess.Name, err = store.SessionName(sess.Name); err != nil {
		return err
	}

	return c.st.SaveSession(sess)
}

// errEndedAtOnce is a new session whose shell left before anyone could see it,
// as one that can't read its configuration may.
var errEndedAtOnce = errors.New("the session ended as soon as it started: its shell left at once")

// endsNow reports whether new session id, whose worker can't be reached, is
// over: its worker is on its way out then, and the session's record goes a moment
// after its socket.
func (c *Core) endsNow(id string) bool {
	for deadline := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := c.st.GetSession(id); err != nil {
			return true
		}

		if time.Now().After(deadline) {
			return false
		}
	}
}

// whyNotStarted is why the worker of new session id, whose start failed with
// err, didn't start, as it said itself: its log goes with the session, so there
// is no use in naming it.
func (c *Core) whyNotStarted(id string, err error) error {
	if _, gerr := c.st.GetSession(id); gerr != nil {
		return errEndedAtOnce
	}

	said, _ := os.ReadFile(c.st.Paths().WorkerLogFile(id))

	lines := strings.Split(strings.TrimSpace(string(said)), "\n")
	if last := strings.TrimPrefix(lines[len(lines)-1], "tm worker: "); last != "" {
		return errors.New("the session didn't start: " + last)
	}

	return err
}

// checkDir refuses a directory a session can't start in: one that isn't there,
// is none, or can't be entered. "" is no directory asked for.
func checkDir(dir string) error {
	if dir == "" {
		return nil
	}

	if dirExists(dir) {
		// What is in it, itself too, is only seen by who may enter it.
		if _, err := os.Stat(dir + string(filepath.Separator) + "."); errors.Is(err, os.ErrPermission) {
			return errors.New("permission denied: " + dir)
		}

		return nil
	}

	if fileExists(dir) {
		return errors.New("not a directory: " + dir)
	}

	return errors.New("no such directory: " + dir)
}

// newSessionID is the id for a new session: want when the request picks one —
// it must be a plain name no session has — else a random UUID, so ids never
// collide without having to check the store.
func (c *Core) newSessionID(want string) (string, error) {
	if want == "" {
		return uuid.New().String(), nil
	}

	for _, r := range want {
		ok := r == '-' || r == '_' || r == '.' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		if !ok || want[0] == '.' {
			return "", errors.New("invalid session id: " + want)
		}
	}

	if _, err := c.st.GetSession(want); err == nil {
		return "", errors.New("session id already in use: " + want)
	}

	return want, nil
}

// RenameSession renames a session (see store.RenameSession).
func (c *Core) RenameSession(_, id, name string) error { return c.st.RenameSession(id, name) }

// SwitchSession hands the relay attached to session from over to another
// session: it dials from's worker, sends the switch request, and waits for the
// worker to forward it (signalled by the worker closing the connection).
func (c *Core) SwitchSession(from string, to proto.SwitchTarget) error {
	nc, err := proto.Dial(proto.SockAddr(c.st.Paths(), from))
	if err != nil {
		return err
	}

	defer func() { _ = nc.Close() }()

	if to.Name == "" {
		if s, gerr := c.st.GetSession(to.ID); gerr == nil {
			to.Name = s.Name
		}
	}

	conn := proto.NewConn(nc)
	if err := conn.Write(proto.MsgSwitch, to.Encode()); err != nil {
		return err
	}

	// Block until the worker has forwarded the request and closed, so the switch
	// is delivered before the caller moves on.
	_ = nc.SetReadDeadline(time.Now().Add(KillTimeout))
	_ = awaitClose(conn)

	return nil
}

// awaitClose blocks until the worker closes conn (or a read deadline set on the
// underlying connection expires), discarding any frames and returning the read
// error that ended the wait. The control requests (switch, kill) are
// acknowledged by the worker closing the connection once it has acted, so
// waiting for the close is how a sender knows its request was carried out.
func awaitClose(conn *proto.Conn) error {
	for {
		if _, _, err := conn.Read(); err != nil {
			return err
		}
	}
}

// KillTimeout bounds how long a worker control request (KillSession,
// ClearHistory) waits for the worker to act. A wedged worker — say, blocked
// writing output to a suspended client — would otherwise hang the menu
// forever. A var so tests can shorten it.
var KillTimeout = 5 * time.Second

// request sends one no-payload control request to a session's worker and waits
// for the worker to close the connection — its acknowledgement that it has acted
// — so the caller only carries on once the session is really gone (or really
// cleared). The wait is bounded by KillTimeout; act names the request in the
// timeout message ("timed out waiting for the session to ..."). A worker that
// can't be asked at all — the dial or the write failed — falls back to
// unreachable, which decides what to do from whether the session's process is
// still there (see requireDead).
//
// On timeout nothing is undone: the worker may still be mid-teardown, and if it
// truly is wedged the session is at least still visible (and retryable) rather
// than silently orphaned.
func (c *Core) request(id string, mt proto.MsgType, act string, unreachable func(string) error) error {
	nc, err := proto.Dial(proto.SockAddr(c.st.Paths(), id))
	if err != nil {
		return unreachable(id)
	}

	defer func() { _ = nc.Close() }()

	conn := proto.NewConn(nc)
	if err := conn.Write(mt, nil); err != nil {
		return unreachable(id)
	}

	_ = nc.SetReadDeadline(time.Now().Add(KillTimeout))

	if err := awaitClose(conn); errors.Is(err, os.ErrDeadlineExceeded) {
		return errors.New("timed out waiting for the session to " + act)
	}

	return nil
}

// requireDead reports an error unless the session's process is really gone. It
// guards the fallbacks for a worker that could not be asked: only a session whose
// process has exited is treated as dead — mirroring Reap — because a live worker
// can lose its socket file (e.g. to a /tmp cleaner pruning the runtime dir) while
// it and its shell run on, and acting behind its back would orphan the session
// (deleting its record) or leave it half-cleared (truncating a log it is still
// appending to).
func (c *Core) requireDead(id string) error {
	sess, err := c.st.GetSession(id)
	if err != nil {
		return err
	}

	if c.sessionLive(sess) {
		return errors.New("session is alive but unreachable (pid " + strconv.Itoa(sess.PID) + ")")
	}

	return nil
}

// KillSession ends a session by asking its worker to shut down, which kills the
// shell and removes the session's files. It blocks until teardown is done, so the
// caller rebuilds its list only after the session is gone.
func (c *Core) KillSession(_, id string) error {
	return c.request(id, proto.MsgKill, "shut down", c.killUnreachable)
}

// killUnreachable kills a session whose worker can't be asked: a dead one is
// simply removed from the store.
func (c *Core) killUnreachable(id string) error {
	if err := c.requireDead(id); err != nil {
		return err
	}

	return c.st.DeleteSession(id)
}

// ClearHistory wipes a session's recorded history by asking its worker to
// truncate the log file it records to, so nothing of the session's past (say, a
// secret echoed to the terminal) survives on disk or can be replayed on a later
// attach. The session keeps running.
func (c *Core) ClearHistory(_, id string) error {
	return c.request(id, proto.MsgClear, "clear its history", c.clearUnreachable)
}

// clearUnreachable clears a session whose worker can't be asked. A dead
// session's history is just its leftover log file, so that is truncated
// directly — the record itself is left for Reap.
func (c *Core) clearUnreachable(id string) error {
	if err := c.requireDead(id); err != nil {
		return err
	}

	if err := os.Truncate(c.st.Paths().LogFile(id), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if err := os.Remove(c.st.Paths().ScreenFile(id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	return nil
}

// sessionLive reports whether a session's worker is still running. A
// not-yet-recorded PID (<= 0, set only briefly while a session is spawning)
// counts as live so a session mid-spawn is never reaped.
//
// The worker's lock decides the rest (see lock.Probe): a worker takes it
// before its PID is recorded, so a recorded PID with a free lock means that
// worker has exited, however alive the PID looks — after a reboot, or once PIDs
// wrap, a dead session's PID can belong to an unrelated process, and trusting it
// would keep the session listed (and unkillable) forever. Only when the lock
// can't tell (a worker from a tm that predates it) does the PID alone decide.
func (c *Core) sessionLive(s store.Session) bool {
	if s.Stopped != "" {
		return false
	}

	if s.PID <= 0 {
		return true
	}

	switch lock.Probe(c.st.Paths().LockFile(s.ID)) {
	case lock.Held:
		return true
	case lock.Free:
		return false
	case lock.Unknown:
	}

	return processAlive(s.PID)
}

// unlockWait is how long a worker that died is given to lose its lock, and
// unlockPoll how often that is looked at (see awaitUnlocked).
const (
	unlockWait = 2 * time.Second
	unlockPoll = 5 * time.Millisecond
)

// awaitUnlocked waits for the lock of session id's worker, which died, to be
// free. A process that dies loses what it has open one descriptor at a time,
// in an order the system chooses — macOS starts with the last it opened — so
// the connection whose end says a worker died can end before its lock is free.
// A reap in between takes the session for one that is running (see
// sessionLive) and leaves it, and nothing says later that it isn't. Not for
// ever: a worker that lives after all keeps its lock, and its session.
func (c *Core) awaitUnlocked(id string) {
	path := c.st.Paths().LockFile(id)

	for end := time.Now().Add(unlockWait); lock.Probe(path) == lock.Held && time.Now().Before(end); {
		time.Sleep(unlockPoll)
	}
}

// Reap restarts the sessions whose worker died without ending them — the
// machine restarted, or the worker was killed — and stops those it can't
// restart (see stop), reporting how many it stopped. A session ends only when
// its shell exits or it is killed, and its worker then removes it itself, so a
// session still recorded with its worker gone was cut short: it restarts with
// its history, in the directory its shell last worked in (see restart). One that
// can't is kept, as nobody asked for its history to go, and is left alone from
// then on: the user starts it again (see Start), or kills it.
func (c *Core) Reap() (int, error) {
	// One at a time: two reaps restarting the same session would each start a
	// worker for it, and the one that lost the race would remove it.
	c.reapMu.Lock()
	defer c.reapMu.Unlock()

	sessions, err := c.st.ListSessions()
	if err != nil {
		return 0, err
	}

	stopped := 0

	for _, sess := range sessions {
		if sess.Stopped != "" || c.sessionLive(sess) {
			continue
		}

		err := errEndedAgain
		if sess.RestartedAt.IsZero() || time.Since(sess.RestartedAt) >= restartWindow {
			err = c.restart(sess)
		}

		if err != nil {
			c.stop(sess.ID, err)

			stopped++
		}
	}

	return stopped, nil
}

// Start restarts session id if it is stopped, reporting whether it was. Unlike
// Reap it tries however short ago the last restart was: the user asked.
func (c *Core) Start(id string) (bool, error) {
	c.reapMu.Lock()
	defer c.reapMu.Unlock()

	sess, _ := c.st.GetSession(id) // one that can't be read isn't stopped: attaching to it says why
	if sess.Stopped == "" {
		return false, nil
	}

	if err := c.restart(sess); err != nil {
		c.stop(id, err)

		return false, err
	}

	return true, nil
}

// stop records that session id, whose worker is gone, couldn't be restarted, and
// why. What its screen last showed goes to its history, which is all there is to
// see of it now. The record is read afresh: the worker may have written to it
// before it failed, or removed it, its shell having exited.
func (c *Core) stop(id string, why error) {
	log.Printf("stopped session %s: can't restart it: %v", id, why)

	sess, err := c.st.GetSession(id)
	if err != nil {
		return
	}

	sess.PID, sess.ShellPID = 0, 0
	sess.Stopped = why.Error()

	if err := c.st.SaveSession(sess); err != nil {
		log.Printf("stop session %s: %v", id, err)
	}

	if err := keepLastScreen(c.st.Paths(), id, ""); err != nil {
		log.Printf("stop session %s: keep its screen: %v", id, err)
	}
}

// restartWindow is how long after a restart a session's worker must stay up for
// the session to be restarted again, so a session whose worker can't stay up
// is stopped rather than restarted for ever.
const restartWindow = time.Minute

// errEndedAgain is why a session whose worker died within restartWindow isn't
// restarted.
var errEndedAgain = errors.New("its worker ended again within " + restartWindow.String() + " of a restart")

// restartedHint is the line a restart adds to a session's history, where its
// old shell's output ends and the new one's starts; dim, like the other notes tm
// puts in a session.
const restartedHint = "\x1b[38;5;245m[tm restarted this session]\x1b[0m\n"

// restart starts a new worker, and so a new shell, for dead session sess: in the
// directory its shell last worked in when that is still there, else where it
// started, else the home directory; with the environment of the server, as a
// session created from another machine has, since the one it was created with
// isn't kept. Its history carries on in the same log, with what its screen last
// showed and a note added.
func (c *Core) restart(sess store.Session) error {
	p := c.st.Paths()

	sess.Cwd = restartDir(p, sess)
	sess.PID, sess.ShellPID = 0, 0 // spawning: counts as live until the worker records itself
	sess.RestartedAt = time.Now()
	sess.Stopped = ""
	sess.Incompatible = false

	if err := c.st.SaveSession(sess); err != nil {
		return err
	}

	if err := keepLastScreen(p, sess.ID, restartedHint); err != nil {
		return err
	}

	if err := Spawn(c.exe, p, sess, nil); err != nil {
		return err
	}

	log.Printf("restarted session %s", sess.ID)

	if c.onRestart != nil {
		c.onRestart(sess.ID)
	}

	return nil
}

// restartDir is where a restarted session's shell starts (see restart).
func restartDir(p config.Paths, sess store.Session) string {
	if b, err := os.ReadFile(p.CwdFile(sess.ID)); err == nil && dirExists(string(b)) {
		return string(b)
	}

	if dirExists(sess.Cwd) {
		return sess.Cwd
	}

	home, _ := os.UserHomeDir()

	return home
}

// keepLastScreen moves what a dead session's screen last showed (see
// config.Paths.ScreenFile) to the end of its log, followed by hint: the new
// worker's screen starts blank, and the log is where history lives. A hint the
// log already ends with, left by a restart that came to nothing, isn't repeated.
func keepLastScreen(p config.Paths, id, hint string) error {
	screen, _ := os.ReadFile(p.ScreenFile(id))
	if len(screen) == 0 && (hint == "" || endsWith(p.LogFile(id), hint)) {
		return nil
	}

	f, err := os.OpenFile(p.LogFile(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}

	_, err = f.Write(append(screen, hint...))
	if cerr := f.Close(); err == nil {
		err = cerr
	}

	if err != nil {
		return err
	}

	_ = os.Remove(p.ScreenFile(id))

	return nil
}

// endsWith reports whether the file at path ends with tail.
func endsWith(path, tail string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}

	defer func() { _ = f.Close() }()

	if _, err := f.Seek(-int64(len(tail)), io.SeekEnd); err != nil {
		return false // shorter than tail
	}

	end, err := io.ReadAll(f)

	return err == nil && string(end) == tail
}

// Status snapshots tm as a whole and the sessions of namespace ns, as the store
// holds them: the menu reaps dead sessions as it opens, so this leaves that to it.
func (c *Core) Status(ns string, _ proto.Links) (proto.Status, error) {
	all, err := c.st.ListSessions()
	if err != nil {
		return proto.Status{}, err
	}

	names, err := c.Namespaces()
	if err != nil {
		return proto.Status{}, err
	}

	p := c.st.Paths()

	s := proto.Status{
		Sessions:   proto.CountRunning(all),
		Namespaces: len(names),
		Disk:       c.st.DiskUsage(),
		Home:       p.Home,
		Sockets:    p.Runtime,
	}

	for _, sess := range all {
		if ns != proto.AllNamespaces && sess.Namespace != ns {
			continue
		}

		s.Rows = append(s.Rows, proto.StatusRow{Session: sess, Disk: c.st.SessionDiskUsage(sess.ID)})
	}

	return s, nil
}

// Attach dials a session's worker and sends the attach request, returning the
// connection the session's output then flows on.
func (c *Core) Attach(_, id string, att proto.Attach) (*proto.Conn, error) {
	nc, err := proto.Dial(proto.SockAddr(c.st.Paths(), id))
	if err != nil {
		return nil, err
	}

	conn := proto.NewConn(nc)
	if err := conn.Write(proto.MsgAttach, att.Encode()); err != nil {
		_ = nc.Close()

		return nil, err
	}

	return conn, nil
}

// History opens a session's recorded history: the std.log its worker records
// (every line that scrolled off the session's screen), followed by what the
// screen shows now (see screenSnapshot), so a pager ends where the session is. A
// session whose worker is gone has only its log.
func (c *Core) History(ns, id string) (io.ReadCloser, error) {
	hist, _, err := c.HistoryTail(ns, id, 0)

	return hist, err
}

// HistoryTail is History for the recent end of a long one: with tail set, only
// the last tail bytes of the log are read, from the start of a line, and
// partial says whether that left older history out.
func (c *Core) HistoryTail(_, id string, tail int) (hist io.ReadCloser, partial bool, err error) {
	log, err := os.Open(c.st.Paths().LogFile(id))
	if err != nil {
		return nil, false, err
	}

	var past io.Reader = log

	if info, serr := log.Stat(); tail > 0 && serr == nil && info.Size() > int64(tail) {
		if _, serr := log.Seek(-int64(tail), io.SeekEnd); serr == nil {
			// From the start of a line: the one the cut landed in is dropped.
			br := bufio.NewReader(log)
			_, _ = br.ReadBytes('\n')

			past, partial = br, true
		}
	}

	return readCloser{io.MultiReader(past, bytes.NewReader(c.screenSnapshot(id))), log}, partial, nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

// screenSnapshot asks a session's worker for what its main screen shows, as
// history text (see proto.MsgScreen) — nil if the worker can't be reached or
// doesn't answer within KillTimeout.
func (c *Core) screenSnapshot(id string) []byte {
	nc, err := proto.Dial(proto.SockAddr(c.st.Paths(), id))
	if err != nil {
		return nil
	}

	defer func() { _ = nc.Close() }()

	conn := proto.NewConn(nc)
	if conn.Write(proto.MsgScreen, nil) != nil {
		return nil
	}

	_ = nc.SetReadDeadline(time.Now().Add(KillTimeout))

	var snap []byte

	for {
		mt, payload, err := conn.Read()
		if err != nil {
			return snap // the worker closes the connection once it has sent it all
		}

		if mt == proto.MsgOutput {
			snap = append(snap, payload...)
		}
	}
}
