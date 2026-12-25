package client_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// taking is a machine that is set as had, and refuses what refuse has a reason
// for.
type taking struct {
	client.ServerAPI

	had, refuse map[string]string
}

func (m taking) Configure(_ []string, name, value string) (proto.Configured, error) {
	if why := m.refuse[name]; why != "" {
		return proto.Configured{}, errors.New(why)
	}

	from := m.had[name]
	m.had[name] = value

	return proto.Configured{From: from, To: value}, nil
}

// What is changed on a machine is copied to another, the rest being left as it
// is there, and one the other doesn't take keeps none of the others from it.
func TestCopySettings(t *testing.T) {
	g := got.T(t)

	list := client.ChangedSettings([]proto.Setting{
		{Name: "a", Value: "1"}, {Name: "b", Default: "x"}, {Name: "c", Value: "3"}, {Name: "d", Value: "4"},
	})
	g.Eq(client.DescribeSettings(list), "a 1, c 3, d 4")

	const mine = "mine"

	m := taking{had: map[string]string{"b": mine, "c": "3"}}
	changed, err := client.CopySettings(m, nil, list)
	g.E(err)
	g.Eq(client.DescribeSettings(changed), "a 1, d 4")
	g.Eq(m.had, map[string]string{"a": "1", "b": mine, "c": "3", "d": "4"})

	m = taking{had: map[string]string{}, refuse: map[string]string{"a": "no", "c": "never"}}
	changed, err = client.CopySettings(m, nil, list)
	g.Eq(err.Error(), "a: no; c: never")
	g.Eq(client.DescribeSettings(changed), "d 4")

	// Refused for the same reason, it is about the machine.
	const old = "too old"

	m = taking{refuse: map[string]string{"a": old, "c": old, "d": old}}
	_, err = client.CopySettings(m, nil, list)
	g.Eq(err.Error(), old)

	g.Len(client.ChangedSettings([]proto.Setting{{Name: "b", Default: "x"}}), 0)

	// One at its default, asked for, is copied as that.
	m = taking{had: map[string]string{"b": mine}}
	_, err = client.CopySettings(m, nil, []proto.Setting{{Name: "b", Default: "x"}})
	g.E(err)
	g.Eq(m.had["b"], "default")
}

// Settings can be copied to every machine in reach but the one they are of, and
// to those that couldn't be asked, once: a namespace out of reach on a host that
// was reached by another is of that machine.
func TestCopyTargets(t *testing.T) {
	g := got.T(t)

	ns := func(id, host, state string) proto.Namespace {
		return proto.Namespace{ID: id, Name: id, State: state, Remote: &proto.Remote{Host: host}}
	}

	r := client.NewReach([]proto.Namespace{{ID: "me0", Name: "own", Default: true}, ns("a", "abox", "")})
	r.Answer(nil, proto.Machine{ID: "me", Host: "mybox", Connected: []proto.Namespace{ns("a", "abox", "")}}, nil)
	r.Answer([]string{"a"}, proto.Machine{ID: "ma", Host: "abox", Connected: []proto.Namespace{
		ns("a2", "abox", proto.StateOffline), ns("b", "bbox", proto.StateOffline),
	}}, nil)

	said := func(from client.ReachMachine) []string {
		targets := r.CopyTargets(from)
		out := make([]string, 0, len(targets))

		for _, t := range targets {
			label := t.Label + " " + strings.Join(t.Via, "/")
			if t.Offline {
				label += " offline"
			}

			out = append(out, label)
		}

		return out
	}

	g.Eq(said(r.Machines[0]), []string{"a a", "b a/b offline"})
	g.Eq(said(r.Machines[1]), []string{"own ", "b a/b offline"})
}
