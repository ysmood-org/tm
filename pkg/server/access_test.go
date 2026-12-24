//go:build unix

package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ysmood/got"

	"github.com/ysmood-org/tm/pkg/proto"
)

// Whether the server may open what macOS guards is told by the first guarded
// folder there is: refused, it lacks Full Disk Access. With none of them there
// is no telling, and nothing is said.
func TestRefused(t *testing.T) {
	g := got.T(t)

	if os.Geteuid() == 0 {
		g.Skip("root is refused nothing")
	}

	dir := t.TempDir()
	open, shut, missing := filepath.Join(dir, "open"), filepath.Join(dir, "shut"), filepath.Join(dir, "missing")

	g.E(os.Mkdir(open, 0o755))
	g.E(os.Mkdir(shut, 0o000))

	g.True(refused([]string{missing, shut, open}))
	g.False(refused([]string{missing, open, shut}))
	g.False(refused([]string{missing}))
	g.False(refused(nil))
}

// What the machine lets the server reach is told to the machine's own clients,
// on its own and in /status.
func TestServerAccess(t *testing.T) {
	want := proto.Access{NoFullDisk: true, Exe: "/somewhere/tm"}
	ts := setupServerWith(t, func(s *Server) { s.access = func() proto.Access { return want } })

	acc, err := ts.c.Access()
	ts.E(err)
	ts.Eq(acc, want)

	st, err := ts.c.Status(proto.AllNamespaces, proto.LinksAll)
	ts.E(err)
	ts.True(st.NoFullDiskAccess)
}
