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
