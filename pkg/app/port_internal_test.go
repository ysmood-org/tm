package app

import (
	"testing"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// peer is what these tests call the other machine's namespace.
const peer = "lab"

// What `tm port forward` forwards is completed as the menu completes it, and
// listens on the target's port when it is told nowhere else; the session is
// named after the two ports, as the menu proposes.
func TestForwardOf(t *testing.T) {
	g := got.T(t)

	const web = "localhost:8080"

	f, err := forwardOf(ForwardArgs{Target: "8080"})
	g.E(err)
	g.Eq(f, proto.Forward{Listen: "127.0.0.1:8080", Target: web})
	g.Eq(forwardName(f, peer), "8080 -> lab:8080")

	f, err = forwardOf(ForwardArgs{Target: "db:5432", Listen: ":15432", Reverse: true})
	g.E(err)
	g.Eq(f, proto.Forward{Remote: true, Listen: ":15432", Target: "db:5432"})
	g.Eq(forwardName(f, peer), "lab:15432 -> 5432")

	for _, o := range []ForwardArgs{{Target: "web"}, {Target: "8080", Listen: "x:y"}, {Target: ":80"}, {}} {
		_, err = forwardOf(o)
		g.Desc("%+v", o).Err(err)
	}
}

// The side of a copy that is on another machine is written as scp writes it.
func TestFarPath(t *testing.T) {
	g := got.T(t)

	for arg, want := range map[string][2]string{
		"lab:work":    {peer, "~/work"},
		"lab:":        {peer, "~"},
		"lab:~":       {peer, "~"},
		"lab:~/x":     {peer, "~/x"},
		"lab:/var/x":  {peer, "/var/x"},
		`lab:C:\logs`: {peer, `C:\logs`},
		"my box:a b":  {"my box", "~/a b"},
	} {
		ns, path, far := farPath(arg)
		g.Desc("%q", arg).True(far)
		g.Desc("%q", arg).Eq([2]string{ns, farAbs(path)}, want)
	}

	for _, arg := range []string{"notes.txt", "./a:b", "/tmp/a:b", ":x", "", "."} {
		_, path, far := farPath(arg)
		g.Desc("%q", arg).False(far)
		g.Eq(path, arg)
	}

	g.Eq(lastElem("/var/log/app/"), "app")
	g.Eq(lastElem(`C:\logs\app.log`), "app.log")
	g.Eq(lastElem("notes.txt"), "notes.txt")
}
