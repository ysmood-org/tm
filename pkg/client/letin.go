package client

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/ysmood-org/tm/pkg/proto"
)

// unnamed is what a machine is called that never said its name: its tm is from
// before it does, or it hasn't connected since.
const unnamed = "unnamed"

// MachineNames maps the id of each machine in list, those let into a namespace,
// to the label it is shown with: the name it gave, with the start of its id when
// another has the same, as DisplayNames has it for namespaces. One that gave none
// always has the start of its id.
func MachineNames(list []proto.LetInMachine) map[string]string {
	groups := map[string][]string{}
	for _, m := range list {
		groups[m.Name] = append(groups[m.Name], m.ID)
	}

	out := make(map[string]string, len(list))

	for id, short := range shortIDs(groups[""]) {
		out[id] = withID(unnamed, short)
	}

	delete(groups, "")

	for name, ids := range groups {
		label(out, name, ids)
	}

	return out
}

// ResolveMachine finds the machine s names among list: s may be the label it is
// shown with (see MachineNames), its name, its id, or the start of that. It
// reports found=false when nothing matches, and an error naming the candidates
// when more than one does. A name is taken for one first, as ResolveNamespace
// takes it: what a machine calls itself is its own to say, and must not pass for
// the id of another, so a whole id comes before that.
func ResolveMachine(list []proto.LetInMachine, s string) (m proto.LetInMachine, found bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return proto.LetInMachine{}, false, nil
	}

	names := MachineNames(list)

	for _, is := range []func(proto.LetInMachine) bool{
		func(m proto.LetInMachine) bool { return m.ID == s },
		func(m proto.LetInMachine) bool { return cmp.Or(m.Name, unnamed) == s },
		func(m proto.LetInMachine) bool { return names[m.ID] == s },
		func(m proto.LetInMachine) bool { return strings.HasPrefix(m.ID, s) },
	} {
		var hits []proto.LetInMachine

		for _, m := range list {
			if is(m) {
				hits = append(hits, m)
			}
		}

		switch {
		case len(hits) == 1:
			return hits[0], true, nil
		case len(hits) > 1:
			cands := make([]string, 0, len(hits))
			for _, m := range hits {
				cands = append(cands, names[m.ID])
			}

			return proto.LetInMachine{}, false, errors.New("machine " + s + " is ambiguous: " + strings.Join(cands, ", "))
		}
	}

	return proto.LetInMachine{}, false, nil
}

// LetInBy is the machines of list that those with ids had let in, by passing the
// namespace on, and those that these had, and so on, but for the ones among ids.
func LetInBy(list []proto.LetInMachine, ids []string) []proto.LetInMachine {
	from := slices.Clone(ids)

	for more := true; more; {
		more = false

		for _, m := range list {
			if m.By != "" && slices.Contains(from, m.By) && !slices.Contains(from, m.ID) {
				from, more = append(from, m.ID), true
			}
		}
	}

	var out []proto.LetInMachine

	for _, m := range list {
		if slices.Contains(from, m.ID) && !slices.Contains(ids, m.ID) {
			out = append(out, m)
		}
	}

	return out
}
