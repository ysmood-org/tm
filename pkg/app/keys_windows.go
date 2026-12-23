//go:build windows

package app

// keyHold does nothing on Windows, whose console has no quit key for Ctrl-\ to
// be (see keys_unix.go).
type keyHold struct{}

func holdKeys() *keyHold { return &keyHold{} }

func (*keyHold) lend(run func()) { run() }

func (*keyHold) release() {}
