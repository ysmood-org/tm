package app

import (
	"cmp"
	"fmt"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
)

// This file is `tm config`: what the menu's /configure and /remote-configure do.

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

// configured says what setting a setting came to.
func configured(name string, done proto.Configured) string {
	now := cmp.Or(done.To, settings.Unset)

	if done.To == done.From {
		return name + " was " + now + " already"
	}

	return "set " + name + " to " + now
}
