package tui

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
	"github.com/ysmood/got"
)

// configured is a machine asked to set a setting, by the path to it.
type configured struct{ via, name, value string }

// configMenu is the menu of upgradeMenu, whose machines take the settings they
// are asked to set, but for those p.fail names, and note them in asked.
func configMenu(g got.G, t *testing.T, p *park, asked *[]configured) Model {
	m := upgradeMenu(g, t, p)
	api := m.api.(fakeAPI)

	api.config = func(via []string) ([]proto.Setting, error) {
		idle := "2h"
		if len(via) > 0 && via[0] == nsQuay {
			idle = ""
		}

		return []proto.Setting{
			{Name: settings.IdleTimeout, Value: idle, Default: "5m", Usage: "how long it stays"},
			{Name: settings.Relay, Default: "none", Usage: "relays of your own"},
		}, nil
	}
	api.configure = func(via []string, name, value string) (proto.Configured, error) {
		ns := strings.Join(via, "/")
		*asked = append(*asked, configured{ns, name, value})

		if why := p.fail[p.machines[ns].ID]; why != "" {
			return proto.Configured{}, errors.New(why)
		}

		if value == settings.Unset {
			value = ""
		}

		if p.answers[p.machines[ns].ID].From == newer { // set so already
			return proto.Configured{From: value, To: value}, nil
		}

		return proto.Configured{To: value}, nil
	}

	return send(New(api), tea.WindowSizeMsg{Width: 100, Height: 40})
}

// enter runs the command typed so far, or takes the row or the value, and what
// that has going in the background.
func enter(m Model) Model {
	next, cmd := m.Update(keyEnterMsg)

	return settle(next.(Model), cmd)
}

// /configure lists the settings with what each is set to, asks for the picked
// one's value, with the one it has filled in, and sets it. What the setting
// doesn't take keeps the prompt open.
func TestConfig(t *testing.T) {
	g := got.T(t)

	var asked []configured

	p := yards()
	m := enter(typeStr(configMenu(g, t, p, &asked), "/configure"))
	g.Eq(m.pickFor, pickSetting)

	view := ansi.Strip(m.View().Content)
	g.Has(view, "how long it stays")
	g.False(strings.Contains(view, "2h")) // what it is set to is said once it is picked

	m = enter(typeStr(m, "idle"))
	g.Eq(m.mode, modeInput)
	g.Eq(m.input.Value(), "2h")
	g.True(m.input.selected)

	view = ansi.Strip(m.View().Content)
	g.Has(view, "Set idle-timeout to: 2h")
	g.Has(view, "takes a duration, such as 30m or 2h, or default: 5m")
	g.Has(view, "now: 2h")

	bad := enter(typeStr(m, "soon"))
	g.Eq(bad.mode, modeInput)
	g.Has(bad.status, "that is no duration")
	g.Len(asked, 0)

	m = enter(typeStr(m, "30m"))
	g.Eq(m.pickFor, pickMenu)
	g.Eq(m.status, "set idle-timeout to 30m (was default)")
	g.Eq(asked, []configured{{"", settings.IdleTimeout, "30m"}})

	// What this machine finds wrong with it is said over the prompt, too.
	p.fail[""] = "the relay list can't be fetched there"
	m = enter(typeStr(enter(typeStr(enter(typeStr(m, "/configure")), "relay")), "https://relay.example"))
	g.Eq(m.mode, modeInput)
	g.Eq(m.status, p.fail[""])

	// esc goes back a step at a time.
	m = send(m, keyEscMsg)
	g.Eq(m.pickFor, pickSetting)
	m = send(m, keyEscMsg)
	g.Eq(m.pickFor, pickMenu)
}

// /remote-configure says how the machine of every connected namespace is set, and
// sets a setting on each, once, saying how that went.
func TestRemoteConfig(t *testing.T) {
	g := got.T(t)

	var asked []configured

	p := yards()

	g.False(slices.Contains(rows(New(newAPI(newStore(g, t)))), "/remote-configure"))

	m := configMenu(g, t, p, &asked)
	g.True(slices.Contains(rows(m), "/remote-configure"))

	m = enter(typeStr(m, "/remote-configure"))
	g.Eq(rows(m), []string{settings.IdleTimeout, settings.Relay})
	g.Len(p.asked, 0) // nobody is waited for yet

	// Once a setting is picked they are asked how they are set, each once. What
	// they differ in isn't filled in, but said; vault is off.
	next, cmd := typeStr(m, "idle").Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.mode, modeProgress)

	m = settle(m, cmd)
	g.Eq(m.mode, modeInput)
	g.Eq(m.input.Value(), "")

	view := ansi.Strip(m.View().Content)
	g.Has(view, "Set idle-timeout on the connected machines to:")
	g.Has(view, "now: 2h on far @ devbox, 5m (default) on quay @ qbox, not known on vault @ vbox")
	g.Len(p.asked, 4)

	// Another one picked, they are known.
	m = send(m, keyEscMsg)
	g.Eq(m.pickFor, pickSetting)

	m = send(typeStr(m, "relay"), keyEnterMsg)
	g.Eq(m.input.Value(), settings.Unset)
	g.True(m.input.selected)
	g.Has(ansi.Strip(m.View().Content), "now: none (default) on 2 machines, not known on vault @ vbox")
	g.Len(p.asked, 4)

	// Nothing typed sets nothing, on any of them.
	m = enter(send(m, keyBackspaceMsg))
	g.Eq(m.mode, modeInput)
	g.Has(m.status, `relay takes the URL of a relay list (a DERP map), or "default"`)
	g.Len(asked, 0)

	next, cmd = typeStr(m, "https://relay.example/derp.json").Update(keyEnterMsg)
	m = next.(Model)
	g.Eq(m.mode, modeProgress)
	g.Has(ansi.Strip(m.View().Content), "tm - remote config")

	m = settle(m, cmd)
	g.Eq(m.pickFor, pickMenu)
	g.Eq(asked, []configured{
		{nsFar, settings.Relay, "https://relay.example/derp.json"},
		{nsQuay, settings.Relay, "https://relay.example/derp.json"},
	})
	g.Eq(m.status, "set relay on 1 machine, 1 not set, 1 had it so already")
	g.Eq(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm did not set relay on vault @ vbox: namespace vault is offline]\n"+
			"[tm set relay on far @ devbox to https://relay.example/derp.json (was default)]")

	// Back to the default, which one of them refuses.
	p.fail["mx"] = "tm there is too old for this"
	m = enter(typeStr(enter(typeStr(enter(typeStr(m, "/remote-configure")), "relay")), settings.Unset))
	g.Eq(m.status, "set relay on no machine, 2 not set, 1 had it so already")
	g.Has(ansi.Strip(strings.Join(m.notices, "\n")),
		"[tm did not set relay on far @ devbox: tm there is too old for this]")
}

// Many machines that are each set another way are told in a few values, for the
// menu to stay short, and none is left out of the count.
func TestConfigValuesBounded(t *testing.T) {
	g := got.T(t)

	c := configPlan{remote: true}
	for _, v := range []string{"1h", "2h", "", "3h", "4h", "2h"} {
		c.jobs = append(c.jobs, fleetJob{
			label: "m" + v, set: []proto.Setting{{Name: "a", Value: v, Default: "5m"}},
		})
	}

	g.Eq(c.now(proto.Setting{Name: "a"}), "1h on m1h, 2h on 2 machines, 5m (default) on m, others on 2 machines")

	_, same := c.shared(proto.Setting{Name: "a"})
	g.False(same)
}

// Esc gives up asking the machines how they are set, for the list again.
func TestRemoteConfigGivenUp(t *testing.T) {
	g := got.T(t)

	var asked []configured

	m := enter(typeStr(configMenu(g, t, yards(), &asked), "/remote-config"))

	next, cmd := typeStr(m, "relay").Update(keyEnterMsg)
	m = next.(Model)
	g.Has(ansi.Strip(m.View().Content), "tm - remote config")

	m = settle(send(m, keyEscMsg), cmd)
	g.Eq(m.mode, modePick)
	g.Eq(m.pickFor, pickSetting)
}

// The prompt and the list fit a short, narrow terminal.
func TestConfigNarrow(t *testing.T) {
	g := got.T(t)

	var asked []configured

	m := send(configMenu(g, t, yards(), &asked), tea.WindowSizeMsg{Width: 40, Height: 12})
	fits := func(m Model) {
		g.Helper()

		lines := strings.Split(ansi.Strip(m.View().Content), "\n")
		g.Lte(len(lines), 12)

		for _, l := range lines {
			g.Lte(ansi.StringWidth(l), 40)
		}
	}

	m = enter(typeStr(m, "/remote-configure"))
	fits(m)
	fits(enter(typeStr(m, "relay")))
}
