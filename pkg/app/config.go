package app

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
)

// This file is `tm config`: what the menu's /configure, /remote-configure and
// /copy-settings do.

// machineConfig is how a machine is set, as `tm config list --remote --json`
// writes it: its settings, or why it couldn't say.
type machineConfig struct {
	Machine  string          `json:"machine"`
	Settings []proto.Setting `json:"settings,omitempty"`
	Error    string          `json:"error,omitempty"`
}

// ConfigList is `tm config list`: how this machine's tm is set, as /configure
// lists it.
func ConfigList(asJSON bool) error {
	return command(func(c *client.Client) error {
		list, err := c.Config(nil)
		if err != nil {
			return err
		}

		if asJSON {
			return printJSON(stdout, list)
		}

		cells := make([][]string, 0, len(list))
		for _, s := range list {
			cells = append(cells, []string{s.Name, settingValue(s), s.Usage})
		}

		return printTable(stdout, []string{"SETTING", "VALUE", ""}, cells)
	})
}

// RemoteConfigList is `tm config list --remote`: how tm is set on the machine of
// each namespace connected from another one, or of each that nsVals names.
func RemoteConfigList(nsVals []string, asJSON bool) error {
	return command(func(c *client.Client) error {
		machines, err := connectedMachines(c, nsVals, "plain tm config lists this one's")
		if err != nil {
			return err
		}

		rows := make([]machineConfig, len(machines))

		each(len(machines), func(i int) {
			rows[i].Machine = machines[i].Label

			err := machines[i].err
			if err == nil {
				rows[i].Settings, err = c.Config(machines[i].Via)
			}

			if err != nil {
				rows[i].Error = err.Error()
			}
		})

		if asJSON {
			err = printJSON(stdout, rows)
		} else {
			var cells [][]string

			for _, r := range rows {
				if r.Error != "" {
					cells = append(cells, []string{r.Machine, "-", r.Error})
				}

				for _, s := range r.Settings {
					cells = append(cells, []string{r.Machine, s.Name, settingValue(s)})
				}
			}

			err = printTable(stdout, []string{"MACHINE", "SETTING", "VALUE"}, cells)
		}

		failed := 0

		for _, r := range rows {
			if r.Error != "" {
				failed++
			}
		}

		if err == nil && failed > 0 {
			err = fmt.Errorf("%d not listed", failed)
		}

		return err
	})
}

// settingValue is what setting s is set to, for a list.
func settingValue(s proto.Setting) string {
	if s.Value == "" {
		return s.Default + " (default)"
	}

	return s.Value
}

// ConfigGet is `tm config get`: what this machine's setting name is set to,
// alone, as `tm config set` takes it.
func ConfigGet(name string) error {
	return command(func(c *client.Client) error {
		value, err := settingOn(c, nil, name)
		if err != nil {
			return err
		}

		_, err = fmt.Fprintln(stdout, value)

		return err
	})
}

// RemoteConfigGet is `tm config get --remote`: what setting name is set to on the
// machine of each namespace connected from another one, or of each that nsVals
// names, a line each (see onMachines).
func RemoteConfigGet(name string, nsVals []string) error {
	return command(func(c *client.Client) error {
		machines, err := connectedMachines(c, nsVals, "plain tm config get says this one's")
		if err != nil {
			return err
		}

		return onMachines(machines, "not known", func(via []string) (string, error) { return settingOn(c, via, name) })
	})
}

// settingOn is what setting name is set to on the machine at the end of path via,
// "default" for its default.
func settingOn(c *client.Client, via []string, name string) (string, error) {
	all, err := c.Config(via)
	if err != nil {
		return "", err
	}

	list, err := pickSettings(all, []string{name})
	if err != nil {
		return "", err
	}

	return cmp.Or(list[0].Value, settings.Unset), nil
}

// ConfigSet is `tm config set`: it sets this machine's setting name to value,
// as /configure does.
func ConfigSet(name, value string) error {
	// What is wrong with what was typed is the command's to say, with status 2.
	it, err := settings.Find(name)
	if err != nil {
		return UsageError{err}
	}

	if _, err := it.Parse(value); err != nil {
		return UsageError{err}
	}

	return command(func(c *client.Client) error {
		done, err := c.Configure(nil, name, value)
		if err != nil {
			return err
		}

		_, err = fmt.Fprintln(stdout, configured(name, done))

		return err
	})
}

// RemoteConfigSet is `tm config set --remote`: it sets setting name to value on
// the machine of each namespace connected from another one, or of each that
// nsVals names, as /remote-configure does (see onMachines). Whether there is
// such a setting, and what it takes, is for each machine to say: its tm may be
// another than this one.
func RemoteConfigSet(name, value string, nsVals []string) error {
	return command(func(c *client.Client) error {
		machines, err := connectedMachines(c, nsVals, "plain tm config set sets this one's")
		if err != nil {
			return err
		}

		return onMachines(machines, "not set", func(via []string) (string, error) {
			done, err := c.Configure(via, name, value)

			return configured(name, done), err
		})
	})
}

// ConfigCopyArgs is what `tm config copy` was asked for.
type ConfigCopyArgs struct {
	// Settings names the settings to copy: with none, those changed from their
	// defaults.
	Settings []string
	// From is the machine whose they are, and To those to copy them to, as `tm
	// namespace reach` names them; "*" is every one.
	From string
	To   []string
}

// ConfigCopy is `tm config copy`: it copies settings of a machine in reach to
// others, as /copy-settings does. How it went is said for each machine.
func ConfigCopy(o ConfigCopyArgs) error {
	return command(func(c *client.Client) error {
		r, err := client.Walk(c)
		if err != nil {
			return err
		}

		from, err := reachMachine(r, o.From)
		if err != nil {
			return err
		}

		to, err := copyTargets(r, from, o.To)
		if err != nil {
			return err
		}

		all, err := c.Config(from.Via)
		if err != nil {
			return err
		}

		list, err := pickSettings(all, o.Settings)
		if err != nil {
			return err
		}

		if len(list) == 0 {
			return fmt.Errorf("no setting of %s is changed from its default: name those to copy all the same",
				reachLabel(r, from))
		}

		return onMachines(to, "not all copied", func(via []string) (string, error) {
			changed, err := client.CopySettings(c, via, list)
			if len(changed) == 0 {
				return "had them already", err
			}

			return "copied " + client.DescribeSettings(changed), err
		})
	})
}

// copyTargets is the machines vals name, to copy the settings of from to.
func copyTargets(r *client.Reach, from client.ReachMachine, vals []string) ([]machine, error) {
	var out []machine

	add := func(mc client.ReachMachine, err error) {
		if !slices.ContainsFunc(out, func(m machine) bool { return slices.Equal(m.Via, mc.Via) }) {
			out = append(out, machine{client.MachineTarget{Label: reachLabel(r, mc), Via: mc.Via}, err})
		}
	}

	for _, val := range vals {
		if val == proto.AllNamespaces {
			for _, t := range r.CopyTargets(from) {
				if t.Offline {
					add(t.ReachMachine, errors.New("it is "+proto.StateOffline))
				} else {
					add(t.ReachMachine, nil)
				}
			}

			continue
		}

		mc, err := reachMachine(r, val)
		if err != nil {
			return nil, err
		}

		if mc.ID == from.ID {
			return nil, usagef("the settings are copied from %s: name another machine to copy them to", val)
		}

		add(mc, nil)
	}

	if len(out) == 0 {
		return nil, errors.New("no other machine is in reach (see tm namespace reach)")
	}

	return out, nil
}

// reachLabel is what machine mc is called where how something went there is
// said: the way it is named, and its host.
func reachLabel(r *client.Reach, mc client.ReachMachine) string {
	if len(mc.Via) == 0 {
		return mc.Label
	}

	return machinePath(r, mc) + " @ " + mc.Host
}

// pickSettings is those of list that names names, or with none those changed
// from their defaults.
func pickSettings(list []proto.Setting, names []string) ([]proto.Setting, error) {
	if len(names) == 0 {
		return client.ChangedSettings(list), nil
	}

	out := make([]proto.Setting, 0, len(names))

	for _, name := range names {
		i := slices.IndexFunc(list, func(s proto.Setting) bool { return s.Name == name })
		if i < 0 {
			return nil, usagef("no setting %q: there is %s", name, strings.Join(settingNames(list), ", "))
		}

		out = append(out, list[i])
	}

	return out, nil
}

// settingNames is what the settings of list are called.
func settingNames(list []proto.Setting) []string {
	names := make([]string, 0, len(list))
	for _, s := range list {
		names = append(names, s.Name)
	}

	return names
}

// configured says what setting a setting came to.
func configured(name string, done proto.Configured) string {
	now := cmp.Or(done.To, settings.Unset)

	if done.To == done.From {
		return name + " was " + now + " already"
	}

	return "set " + name + " to " + now + " (was " + cmp.Or(done.From, settings.Unset) + ")"
}
