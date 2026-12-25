package tui

import (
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
		do: func(via []string) (fleetAnswer, error) {
			up, err := api.UpgradeMachine(via)

			return fleetAnswer{now: up.To, changed: up.To != up.From}, err
		},
		done:   attach.UpgradedMachineNotice,
		failed: attach.NotUpgradedNotice,
		status: func(done, failed, same int) string {
			return fleetStatus("upgraded tm on", done, failed, same, "not upgraded", "on the latest release already")
		},
	})
}
