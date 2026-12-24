package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/config"
	"github.com/ysmood-org/tm/pkg/lock"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/tui"
)

// This file is `tm status` and `tm upgrade`: what the menu's /status,
// /self-upgrade and /remote-upgrade do.

// StatusCommand is `tm status`: what /status pages — tm as a whole, then the
// sessions of the namespace nsVal names, every one for "*", and with none
// named the one the menu would open in. On a terminal it is drawn as the
// menu draws it; anywhere else it is plain text, or with asJSON what the
// server said, for a script.
func StatusCommand(nsVal string, asJSON bool) error {
	return command(func(c *client.Client) error {
		scope, err := listScope(c, nsVal)
		if err != nil {
			return err
		}

		if asJSON {
			st, err := c.Status(scope, proto.LinksAll)
			if err != nil {
				return err
			}

			return printJSON(stdout, st)
		}

		return printPage(func(width int) (string, error) {
			return tui.StatusPage(c, scope, os.Getenv(config.EnvSession), width)
		})
	})
}

// printPage prints one of the menu's pages, which draw makes for a width: as
// the menu draws it on a terminal, and as plain text anywhere else.
func printPage(draw func(width int) (string, error)) error {
	width, styled := 80, term.IsTerminal(os.Stdout.Fd())

	if w, _, err := term.GetSize(os.Stdout.Fd()); styled && err == nil && w > 0 {
		width = w
	}

	page, err := draw(width)
	if err != nil {
		return err
	}

	if !styled {
		page = ansi.Strip(page)
	}

	_, err = io.WriteString(stdout, page+"\n")

	return err
}

// upgradeTimeout bounds finding, downloading and installing a release.
const upgradeTimeout = 5 * time.Minute

// UpgradeCommand is `tm upgrade`: it installs tm's latest release over this
// tm, as /self-upgrade does, and restarts the server from it when one runs.
// The sessions keep running.
func UpgradeCommand() error {
	up := newUpgrader()
	if up == nil {
		return errors.New("this tm can't upgrade itself")
	}

	ctx, cancel := context.WithTimeout(context.Background(), upgradeTimeout)
	defer cancel()

	from, to, err := up.Upgrade(ctx)
	if err != nil {
		return err
	}

	if to == from {
		_, err = fmt.Fprintf(stdout, "tm %s is the latest release\n", from)

		return err
	}

	if _, err := fmt.Fprintf(stdout, "upgraded tm from %s to %s\n", from, to); err != nil {
		return err
	}

	p, err := config.New()
	if err != nil {
		return err
	}

	// With no server running there is none to restart: the next tm starts the
	// new one.
	if lock.Probe(p.ServerLock()) != lock.Held {
		return nil
	}

	if err := restartServer(p); err != nil {
		return fmt.Errorf("the server didn't restart from it (run tm server restart): %w", err)
	}

	return nil
}

// RemoteUpgrade is `tm upgrade --remote`: it has the machine of each
// namespace connected from another one — or of each that nsVals names —
// install tm's latest release and restart its server from it, as
// /remote-upgrade does: each machine once, however many of its namespaces
// are connected, all at the same time. How it went is said for each.
func RemoteUpgrade(nsVals []string) error {
	return command(func(c *client.Client) error {
		list, err := c.Namespaces()
		if err != nil {
			return err
		}

		remotes, err := remoteNamespaces(c, list, nsVals)
		if err != nil {
			return err
		}

		asks := make([]client.MachineAsk, len(remotes))
		each(len(remotes), func(i int) {
			asks[i].NS = remotes[i]
			asks[i].Machine, asks[i].Err = c.Machine([]string{remotes[i].ID})
		})

		names := client.DisplayNames(list)
		label := func(id string) string { return names[id] }
		failed := 0

		for _, ask := range asks {
			if ask.Err != nil {
				failed++

				_, _ = fmt.Fprintf(stdout, "%s: not upgraded: %v\n", ask.Label(label(ask.NS.ID)), ask.Err)
			}
		}

		machines := client.Machines(asks, label)
		ups, errs := make([]proto.Upgraded, len(machines)), make([]error, len(machines))

		each(len(machines), func(i int) { ups[i], errs[i] = c.UpgradeMachine(machines[i].Via) })

		for i, mc := range machines {
			switch {
			case errs[i] != nil:
				failed++

				_, _ = fmt.Fprintf(stdout, "%s: not upgraded: %v\n", mc.Label, errs[i])
			case ups[i].To == ups[i].From:
				_, _ = fmt.Fprintf(stdout, "%s: tm %s is the latest release\n", mc.Label, ups[i].From)
			default:
				_, _ = fmt.Fprintf(stdout, "%s: upgraded tm from %s to %s\n", mc.Label, ups[i].From, ups[i].To)
			}
		}

		if failed > 0 {
			return fmt.Errorf("%d not upgraded", failed)
		}

		return nil
	})
}

// remoteNamespaces is the namespaces connected from other machines among
// list: those nsVals names, or every one when it names none.
func remoteNamespaces(c *client.Client, list []proto.Namespace, nsVals []string) ([]proto.Namespace, error) {
	var out []proto.Namespace

	for _, val := range nsVals {
		ns, err := namespaceNamed(c, val)
		if err != nil {
			return nil, err
		}

		if !ns.IsRemote() {
			return nil, usagef("namespace %s is this machine's: plain tm upgrade upgrades this one", ns.Name)
		}

		out = append(out, ns)
	}

	if len(nsVals) > 0 {
		return out, nil
	}

	for _, ns := range list {
		if ns.IsRemote() {
			out = append(out, ns)
		}
	}

	if len(out) == 0 {
		return nil, errors.New("no namespace of another machine is connected")
	}

	return out, nil
}

// each runs do for 0 to n-1, all at the same time, and waits for them.
func each(n int, do func(i int)) {
	var wg sync.WaitGroup

	for i := range n {
		wg.Go(func() { do(i) })
	}

	wg.Wait()
}
