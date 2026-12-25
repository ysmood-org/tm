package settings_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ysmood-org/tm/pkg/settings"
	"github.com/ysmood/got"
)

// A value is kept the one way it is written whichever way it is typed, the
// default as none, and what a setting doesn't take is refused with what it does.
func TestParse(t *testing.T) {
	g := got.T(t)

	for _, c := range []struct{ name, value, kept, says string }{
		{settings.Relay, " https://relay.example/derp.json ", "https://relay.example/derp.json", ""},
		{settings.Relay, "http://10.0.0.5:8080", "http://10.0.0.5:8080", ""},
		{settings.Relay, settings.Unset, "", ""},
		{settings.Relay, "", "", `relay takes the URL of a relay list (a DERP map), or "default"`},
		{settings.Relay, "relay.example", "", "it has to start with https:// or http://"},
		{settings.Relay, "ftp://relay.example", "", "it has to start with"},
		{settings.Relay, "https://", "", "it has to start with"},
		{settings.Relay, "https://me:secret@%zz", "", "that is no URL"},

		{settings.IdleTimeout, "30m0s", "30m", ""},
		{settings.IdleTimeout, "120m", "2h", ""},
		{settings.IdleTimeout, "90s", "1m30s", ""},
		{settings.IdleTimeout, "300s", "", ""}, // the default, spelled out
		{settings.IdleTimeout, "5", "", "that is no duration"},
		{settings.IdleTimeout, "1s", "", "at least 30s"},
		{settings.IdleTimeout, "-1h", "", "at least 30s"},

		{settings.HistoryLimit, "2G", "2GiB", ""},
		{settings.HistoryLimit, "2048 mb", "2GiB", ""},
		{settings.HistoryLimit, "1536MiB", "1536MiB", ""},
		{settings.HistoryLimit, "500MiB", "", ""},
		{settings.HistoryLimit, "500", "", "it needs a unit"},
		{settings.HistoryLimit, "MiB", "", "that is no size"},
		{settings.HistoryLimit, "1.5G", "", "that is no size"},
		{settings.HistoryLimit, "5K", "", "at least 1MiB"},
		{settings.HistoryLimit, "9999999999999G", "", "that is too large"},
	} {
		s, err := settings.Find(c.name)
		g.E(err)

		kept, err := s.Parse(c.value)
		g.Desc("%s %q", c.name, c.value).Eq(kept, c.kept)

		if c.says == "" {
			g.Desc("%s %q", c.name, c.value).E(err)
		} else {
			g.Has(err.Error(), c.says)
			g.False(strings.Contains(err.Error(), "secret"))
		}
	}

	_, err := settings.Find("rely")
	g.Eq(err.Error(), `no setting "rely": there is history-limit, idle-timeout, relay`)
}

// Every setting takes the default it says it has, but one that has none to
// write, and they are listed by name.
func TestDefaults(t *testing.T) {
	g := got.T(t)

	var none settings.Values

	g.Eq(none.Relay(), "")
	g.Eq(none.IdleTimeout(), 5*time.Minute)
	g.Eq(none.HistoryLimit(), int64(500<<20))

	names := make([]string, 0, len(settings.All))

	for _, s := range settings.All {
		names = append(names, s.Name)

		if s.Name == settings.Relay {
			continue
		}

		kept, err := s.Parse(s.Default)
		g.E(err)
		g.Eq(kept, "")
	}

	g.True(slices.IsSorted(names))
}

// What is set is read as what it stands for. A value that isn't one, which an
// editor may have left, is the default, and a setting of a newer tm is kept.
func TestValues(t *testing.T) {
	g := got.T(t)

	v := settings.Values{settings.IdleTimeout: "a while", "newer": "x"}
	g.Eq(v.IdleTimeout(), 5*time.Minute)
	g.Eq(v.Get("newer"), "")

	set := v.With(settings.IdleTimeout, "30m").With(settings.HistoryLimit, "2GiB")
	g.Eq(set.IdleTimeout(), 30*time.Minute)
	g.Eq(set.HistoryLimit(), int64(2<<30))
	g.Eq(set["newer"], "x")

	g.Eq(v[settings.IdleTimeout], "a while") // v is as it was
	g.Len(set.With(settings.IdleTimeout, ""), 2)
}
