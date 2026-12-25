package client

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood-org/tm/pkg/settings"
)

// This file copies how one machine's tm is set to others, for `tm config copy`
// and /copy-settings: any of the machines in reach to any of the others (see
// Reach).

// ChangedSettings is those of list that are changed from their defaults: what
// is copied unless more is asked for. The rest stay as they are on the other
// machines, which may have changed them.
func ChangedSettings(list []proto.Setting) []proto.Setting {
	return slices.DeleteFunc(slices.Clone(list), func(s proto.Setting) bool { return s.Value == "" })
}

// CopySettings sets each of list on the machine at the end of path via, and
// returns those that weren't set so there already. One the machine doesn't take
// keeps none of the others from it: err says which it didn't, and why.
func CopySettings(api ServerAPI, via []string, list []proto.Setting) (changed []proto.Setting, err error) {
	var names, reasons []string

	for _, s := range list {
		done, err := api.Configure(via, s.Name, cmp.Or(s.Value, settings.Unset))

		switch {
		case err != nil:
			names, reasons = append(names, s.Name), append(reasons, err.Error())
		case done.From != done.To:
			changed = append(changed, s)
		}
	}

	switch {
	case len(reasons) == 0:
		return changed, nil
	case len(reasons) == len(list) && len(slices.Compact(slices.Clone(reasons))) == 1:
		// About the machine, rather than one of the settings: its tm is too old.
		return nil, errors.New(reasons[0])
	}

	for i, name := range names {
		reasons[i] = name + ": " + reasons[i]
	}

	return changed, errors.New(strings.Join(reasons, "; "))
}

// DescribeSettings is list on one line: "idle-timeout 30m, relay default".
func DescribeSettings(list []proto.Setting) string {
	said := make([]string, 0, len(list))
	for _, s := range list {
		said = append(said, s.Name+" "+cmp.Or(s.Value, settings.Unset))
	}

	return strings.Join(said, ", ")
}

// CopyTarget is a machine settings can be copied to. Offline says it couldn't be
// asked which it is.
type CopyTarget struct {
	ReachMachine

	Offline bool
}

// CopyTargets is the machines the settings of from can be copied to: every other
// one in reach, then those that couldn't be asked, each by the namespace that
// leads to it — but one on the host of a machine that was reached another way,
// which it is likely to be.
func (r *Reach) CopyTargets(from ReachMachine) []CopyTarget {
	var out []CopyTarget

	hosts := map[string]bool{}

	for _, mc := range r.Machines {
		hosts[mc.Host] = true

		if mc.ID != from.ID {
			out = append(out, CopyTarget{ReachMachine: mc})
		}
	}

	for _, src := range r.Sources {
		if !src.Offline || src.NS.Remote == nil || hosts[src.NS.Remote.Host] || len(src.From) >= proto.MaxHops {
			continue
		}

		out = append(out, CopyTarget{Offline: true,
			Label: r.Name(src.NS), Host: src.NS.Remote.Host,
			Via: append(slices.Clone(src.From), src.NS.ID), Far: r.Path(src.From, " > ")})
	}

	return out
}
