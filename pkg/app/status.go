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
// server said, for a script. A namespace of another machine that isn't connected
// isn't for this, and its sessions are said not to be known.
func StatusCommand(nsVal string, asJSON bool) error {
	return command(func(c *client.Client) error {
		scope := nsVal

		if scope != proto.AllNamespaces {
			ns, err := namespaceOr(c, nsVal)
			if err != nil {
				return err
			}

			scope = ns.ID // as it is: looking at tm connects nothing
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
// /remote-upgrade does (see onMachines). How it went is said for each.
func RemoteUpgrade(nsVals []string) error {
	return command(func(c *client.Client) error {
		machines, err := connectedMachines(c, nsVals, "plain tm upgrade upgrades this one")
		if err != nil {
			return err
		}

		return onMachines(machines, "not upgraded", func(via []string) (string, error) {
			up, err := c.UpgradeMachine(via)

			switch {
			case err != nil:
				return "", err
			case up.To == up.From:
				return "tm " + up.From + " is the latest release", nil
			}

			return "upgraded tm from " + up.From + " to " + up.To, nil
		})
	})
}

// each runs do for 0 to n-1, all at the same time, and waits for them.
func each(n int, do func(i int)) {
	var wg sync.WaitGroup

	for i := range n {
		wg.Go(func() { do(i) })
	}

	wg.Wait()
}
