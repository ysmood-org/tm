package worker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/settings"
	"github.com/ysmood-org/tm/pkg/store"
	"github.com/ysmood/got"
)

// A session that runs goes by the history-limit setting as it changes, and by
// the default once it is unset. The file is read only when it is another.
func TestKeepLimit(t *testing.T) {
	g := got.T(t)
	p := config.Paths{Home: t.TempDir()}
	st := store.New(p)

	sb, err := newScrollback(filepath.Join(t.TempDir(), "std.log"), 80, 24)
	g.E(err)
	g.Cleanup(func() { _ = sb.Close() })

	w := &Worker{paths: p, sb: sb}

	g.Nil(w.keepLimit(nil))
	g.Eq(sb.limit, settings.Values{}.HistoryLimit())

	g.E(st.SaveSettings(settings.Values{settings.HistoryLimit: "2MiB"}))

	set := w.keepLimit(nil)

	g.Eq(sb.limit, int64(2<<20))

	g.E(st.SaveSettings(settings.Values{settings.HistoryLimit: "3GiB"}))

	set = w.keepLimit(set)

	g.Eq(sb.limit, int64(3<<30))

	sb.SetLimit(1)

	set = w.keepLimit(set)

	g.Eq(sb.limit, int64(1))

	// What can't be read leaves it as it is.
	g.E(os.WriteFile(p.SettingsFile(), []byte("{"), 0o600))

	set = w.keepLimit(set)

	g.Eq(sb.limit, int64(1))

	g.E(os.Remove(p.SettingsFile()))
	g.Nil(w.keepLimit(set))
	g.Eq(sb.limit, settings.Values{}.HistoryLimit())
}
