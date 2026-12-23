package client_test

import (
	"slices"
	"testing"

	"github.com/ysmood-org/tm/pkg/client"
	"github.com/ysmood-org/tm/pkg/proto"
	"github.com/ysmood/got"
)

const (
	nsWork = "work"
	devbox = "devbox"
)

func TestResolveNamespace(t *testing.T) {
	g := got.T(t)

	list := []proto.Namespace{
		{ID: "3f2a0000", Name: nsWork},
		{ID: "3f2b0000", Name: "play"},
		{ID: "9c000000", Name: nsWork, Remote: &proto.Remote{Host: devbox}},
	}

	ns, found, err := client.ResolveNamespace(list, "play")
	g.E(err)
	g.True(found)
	g.Eq(ns.ID, "3f2b0000")

	ns, found, err = client.ResolveNamespace(list, "9c")
	g.E(err)
	g.True(found)
	g.Eq(ns.ID, "9c000000")

	_, found, err = client.ResolveNamespace(list, "nope")
	g.E(err)
	g.False(found)

	// An ambiguous value is an error naming the candidates.
	_, _, err = client.ResolveNamespace(list, "3f")
	g.Err(err)
	g.Has(err.Error(), nsWork)
	g.Has(err.Error(), "play")

	_, _, err = client.ResolveNamespace(list, nsWork)
	g.Err(err)
	g.Has(err.Error(), "work (3f2a), work (9c00)")
}

// A value with space around it is what is inside it, and one that is only space
// names nothing: not the first namespace, nor every one.
func TestResolveNamespaceBlank(t *testing.T) {
	g := got.T(t)

	const workID, projectID = "5b1e0000", "7d440000"

	list := []proto.Namespace{{ID: workID, Name: nsWork}, {ID: projectID, Name: "my project"}}

	for _, blank := range []string{"", "  ", "\n"} {
		_, found, err := client.ResolveNamespace(list, blank)
		g.E(err)
		g.Desc("%q", blank).False(found)
	}

	for val, id := range map[string]string{
		" work\n": workID, "my project": projectID, workID: workID,
	} {
		ns, found, err := client.ResolveNamespace(list, val)
		g.E(err)
		g.Desc("%q", val).True(found)
		g.Desc("%q", val).Eq(ns.ID, id)
	}

	_, found, err := client.ResolveNamespace(nil, nsWork)
	g.E(err)
	g.False(found)
}

// A name that is the start of an id, another's or its own, is still that name;
// the id is named with more of it, and a whole id is no name.
func TestResolveNamespaceNamedLikeAnID(t *testing.T) {
	g := got.T(t)

	const idA, idAB, named = "a1b2c3d4", "a1ffffff", "77770000"

	list := []proto.Namespace{
		{ID: idA, Name: nsWork}, {ID: idAB, Name: "music"}, {ID: named, Name: "a"}, {ID: "88880000", Name: idA},
	}

	for val, id := range map[string]string{"a": named, "a1b": idA, "a1f": idAB, "7": named, idA: idA} {
		ns, found, err := client.ResolveNamespace(list, val)
		g.Desc("%q", val).E(err)
		g.Desc("%q", val).True(found)
		g.Desc("%q", val).Eq(ns.ID, id)
	}

	_, _, err := client.ResolveNamespace(list, "a1")
	g.Eq(err.Error(), "namespace a1 is ambiguous: work (a1b2), music (a1ff)")

	// Two of one name are told apart by more of the id, never by a third's.
	_, _, err = client.ResolveNamespace(slices.Concat(list, []proto.Namespace{
		{ID: "99990000", Name: "a", Remote: &proto.Remote{Host: devbox}},
	}), "a")
	g.Eq(err.Error(), "namespace a is ambiguous: a (7777), a (9999)")
}

// Only namespaces that share a name get a suffix: the start of their id, long
// enough to tell them apart, wherever they live.
func TestDisplayNames(t *testing.T) {
	g := got.T(t)

	list := []proto.Namespace{
		{ID: "aaaa1", Name: nsWork},
		{ID: "bbbb1", Name: nsWork, Remote: &proto.Remote{Host: devbox}},
		{ID: "cccc1", Name: "solo"},
		{ID: "dddd1", Name: "ubuntu", Remote: &proto.Remote{Host: "vm"}},
		{ID: "dddd2", Name: "ubuntu", Remote: &proto.Remote{Host: "vm"}},
	}

	names := client.DisplayNames(list)
	g.Eq(names["aaaa1"], "work (aaaa)")
	g.Eq(names["bbbb1"], "work (bbbb)")
	g.Eq(names["cccc1"], "solo")
	g.Eq(names["dddd1"], "ubuntu (dddd1)")
	g.Eq(names["dddd2"], "ubuntu (dddd2)")
}

// Sessions that share a name within a namespace get the start of their id; the
// same name in another namespace is no clash, the namespace tells them apart.
func TestSessionNames(t *testing.T) {
	g := got.T(t)

	list := []proto.Session{
		{ID: "3f2a0000-1111", Namespace: "a", Name: "tm"},
		{ID: "3f2a0000-2222", Namespace: "a", Name: "tm"},
		{ID: "9c1e0000", Namespace: "a", Name: "solo"},
		{ID: "77770000", Namespace: "b", Name: "tm"},
		{ID: "s1", Namespace: "b", Name: "x"},
		{ID: "s12345", Namespace: "b", Name: "x"},
	}

	names := client.SessionNames(list)
	g.Eq(names["3f2a0000-1111"], "tm (3f2a0000-1)")
	g.Eq(names["3f2a0000-2222"], "tm (3f2a0000-2)")
	g.Eq(names["9c1e0000"], "solo")
	g.Eq(names["77770000"], "tm")
	g.Eq(names["s1"], "x (s1)")
	g.Eq(names["s12345"], "x (s123)")
}

// A session is named by its id, the start of it, its name, or the label that
// tells it from another of its name.
func TestResolveSession(t *testing.T) {
	g := got.T(t)

	const apiWork, shortID, webID = "3f2a1111", "9c1d", "abcd3333"

	list := []proto.Session{
		{ID: apiWork, Name: "api", Namespace: nsWork},
		{ID: "9c1d2222", Name: "api", Namespace: "play"},
		{ID: shortID, Name: "short", Namespace: nsWork},
		{ID: webID, Name: "web (1)", Namespace: nsWork},
	}

	for sel, id := range map[string]string{
		apiWork:   apiWork,
		"3f2a":       apiWork,
		"api (3f2a)": apiWork,
		"api (9c1d)": "9c1d2222",
		"short":      shortID,
		// A whole id, though another's begins with it.
		shortID:    shortID,
		"web (1)": webID,
		" abcd ":  webID,
	} {
		s, found, err := client.ResolveSession(list, sel)
		g.Desc("%q", sel).E(err)
		g.Desc("%q", sel).True(found)
		g.Desc("%q", sel).Eq(s.ID, id)
	}

	// Too short for the start of an id, and nothing's name.
	for _, sel := range []string{"3f2", "nope", "api (zzzz)", ""} {
		_, found, err := client.ResolveSession(list, sel)
		g.Desc("%q", sel).E(err)
		g.Desc("%q", sel).False(found)
	}

	_, _, err := client.ResolveSession(list, "api")
	g.Eq(err.Error(), "session api is ambiguous: api (3f2a), api (9c1d)")

	_, _, err = client.ResolveSession(list, "9c1d2")
	g.E(err)
}
