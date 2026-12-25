package tui

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/ysmood-org/tm/pkg/attach"
)

// showRemoteUpgrade is /remote-upgrade: it has the machine of every connected
// namespace upgrade its tm (see fleetTask), as /self-upgrade does this
// machine's: each installs the latest release itself and restarts its server
// from it, its sessions running on. This machine's tm is left to /self-upgrade.
func (m Model) showRemoteUpgrade() (tea.Model, tea.Cmd) {
	api := m.api

	return m.startFleet(fleetTask{
		title:  "tm - remote upgrade",
		doing:  "Upgrading tm on",
		footer: "each installs the latest release and restarts its server; its sessions keep running",
		do: func(via []string) (string, bool, error) {
			up, err := api.UpgradeMachine(via)

			return up.To, up.To != up.From, err
		},
		done:   attach.UpgradedMachineNotice,
		failed: attach.NotUpgradedNotice,
		status: upgradesStatus,
	})
}

// upgradesStatus is what the header says after a /remote-upgrade that
// upgraded so many machines, failed to upgrade so many, and found so many on
// the latest release already.
func upgradesStatus(upgraded, failed, latest int) string {
	parts := []string{"upgraded tm on no machine"}
	if upgraded > 0 {
		parts[0] = "upgraded tm on " + count(upgraded, "machine")
	}

	if failed > 0 {
		parts = append(parts, strconv.Itoa(failed)+" not upgraded")
	}

	if latest > 0 {
		parts = append(parts, strconv.Itoa(latest)+" on the latest release already")
	}

	return strings.Join(parts, ", ")
}
