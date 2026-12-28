package client_test

import (
	"testing"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

// A machine let in is named by what it calls itself, by the label it is listed
// with, or by its id or the start of that; one that calls itself what another's id
// is doesn't pass for that one.
func TestResolveMachine(t *testing.T) {
	g := got.T(t)

	const (
		first, second, third, fourth = "f0f01", "f0f02", "b0b03", "c0c04"
		laptop, phone                = "laptop", "phone"
		unnamed                      = "unnamed (c0c0)" // the start of its id tells it apart
	)

	list := []proto.LetInMachine{
		{ID: first, Name: laptop},
		{ID: second, Name: phone},
		{ID: third, Name: phone},
		{ID: fourth},
		{ID: "d0d05", Name: first},
	}

	g.Eq(client.MachineNames(list), map[string]string{
		first: laptop, second: "phone (f0f0)", third: "phone (b0b0)", fourth: unnamed, "d0d05": first,
	})

	for s, id := range map[string]string{
		laptop: first, " " + first + " ": first, "phone (b0b0)": third, "c0": fourth, "unnamed": fourth, unnamed: fourth,
	} {
		m, found, err := client.ResolveMachine(list, s)
		g.E(err)
		g.True(found)
		g.Desc("%s", s).Eq(m.ID, id)
	}

	for _, s := range []string{phone, "f0f0"} {
		_, found, err := client.ResolveMachine(list, s)
		g.False(found)
		g.Has(err.Error(), "ambiguous")
	}

	for _, s := range []string{"", "elsewhere"} {
		_, found, err := client.ResolveMachine(list, s)
		g.E(err)
		g.False(found)
	}
}

// What the machines removed had let in is found however far on, and once, though
// they let in one another.
func TestLetInBy(t *testing.T) {
	g := got.T(t)

	list := []proto.LetInMachine{
		{ID: "c", By: "b"}, {ID: "a"}, {ID: "b", By: "a"}, {ID: "d"}, {ID: "e", By: "gone"},
	}

	ids := func(from ...string) []string {
		by := client.LetInBy(list, from)
		out := make([]string, 0, len(by))

		for _, m := range by {
			out = append(out, m.ID)
		}

		return out
	}

	g.Eq(ids("a"), []string{"c", "b"})
	g.Eq(ids("a", "b"), []string{"c"})
	g.Eq(ids("c", "d", "e"), []string{})
}
