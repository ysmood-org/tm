//go:build unix

package app_test

import (
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/config"
)

// connect has b connect to the namespace a shares at addr, and waits for the
// namespace's tunnel to come up.
func connect(a, b *tmEnv, addr string) {
	b.Helper()

	c := b.client()

	_, err := c.Connect(addr)
	b.E(err)

	b.True(gone(func() bool {
		_, err := c.Sessions(a.ns)

		return err == nil
	}))
}

// /history on a session of another machine opens at once on the recent end of
// a long history, at its bottom, and has the whole of it a key away, which a
// search goes through to the end.
func TestRemoteHistoryOpensOnTheRecentEnd(t *testing.T) {
	a, b, addr := sharedPair(t)
	connect(a, b, addr)

	// Far more history than is fetched first.
	sess := a.attachRelay("aaa")
	sess.write("echo FIRST-$((1+1)); seq 1 90000; echo LAST-$((2+2))" + keyEnter)
	sess.must("LAST-4")
	sess.detach()
	sess.waitExit()

	b.env = append(b.env, styledEnv, config.EnvNamespace+"="+a.ns)

	tm := b.start()
	tm.must(renameRow)

	chooser := tm.mark()
	tm.write("/hi" + keyEnter)
	tm.mustFrom(chooser, "aaa")

	pager := tm.mark()
	tm.write(keyEnter)
	tm.mustFromRemote(pager, "recent history | tab: all history")

	tm.mustFromRemote(pager, "LAST-4")
	recent := tm.since(pager)
	b.Desc("the recent end must not hold the start of the history").False(strings.Contains(recent, "FIRST-2"))

	whole := tm.mark()
	tm.write("\t")
	tm.mustFromRemote(whole, "FIRST-2")

	found := tm.mark()
	tm.write("/last-4" + keyEnter)
	tm.mustFromRemote(found, "\x1b[7mLAST-4")

	tm.quitPage("Show history of: ")
	tm.write(keyEsc)
	tm.waitExit()
}
