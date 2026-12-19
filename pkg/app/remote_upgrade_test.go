//go:build unix

package app_test

import (
	"testing"
)

// /remote-upgrade has the machine of each connected namespace upgrade its
// tm, and says how that went for each: x, which w connected, runs a tm built
// from the checkout — as the tests do — which is no release, so it is left
// alone, and says so.
func TestRemoteUpgradeDevBuild(t *testing.T) {
	x := setupTM(t)
	opt := x.withRelay(t)

	w := x.otherHome()
	w.useRelay(opt)

	named(map[string]*tmEnv{"desk": w, "rack": x})

	x.spawn("xxx")
	w.connects(x)

	tm := w.start()
	tm.must(menuRow)

	mark := tm.mark()
	tm.write("/remote-upgrade" + keyEnter)
	tm.mustFromRemote(mark, "[tm did not upgrade ")
	tm.mustFrom(mark, "rack @ ")
	// After the machine's name, which is as long as that of the machine the
	// test runs on: on the next row, or over two.
	tm.mustWrapped("isn't a release build")
	tm.mustScreen("upgraded tm on no machine, 1 not upgraded")

	// x's server was left running: its session is still listed.
	tm.write("xxx")
	tm.mustScreen("xxx")

	tm.write(keyCtrlC)
	tm.waitExit()
}
