package client

import (
	"errors"
	"strings"

	"github.com/ysmood-org/tm/pkg/proto"
)

// ResolveNamespace finds the namespace s names among list: s may be a
// namespace's name or a prefix of its id. It reports found=false when nothing
// matches, and an error naming the candidates when more than one does. A name is
// taken for one first: a short one, such as "a", is the start of many an id, and
// which ids there are is not for the user to know. A whole id is never ambiguous,
// whatever is called that.
func ResolveNamespace(list []proto.Namespace, s string) (ns proto.Namespace, found bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return proto.Namespace{}, false, nil
	}

	var hits, byID []proto.Namespace

	for _, n := range list {
		switch {
		case n.ID == s:
			return n, true, nil
		case n.Name == s:
			hits = append(hits, n)
		case strings.HasPrefix(n.ID, s):
			byID = append(byID, n)
		}
	}

	if len(hits) == 0 {
		hits = byID
	}

	switch len(hits) {
	case 0:
		return proto.Namespace{}, false, nil
	case 1:
		return hits[0], true, nil
	}

	ids := make([]string, 0, len(hits))
	for _, n := range hits {
		ids = append(ids, n.ID)
	}

	short := shortIDs(ids)
	cands := make([]string, 0, len(hits))

	for _, n := range hits {
		cands = append(cands, withID(n.Name, short[n.ID]))
	}

	return proto.Namespace{}, false, errors.New("namespace " + s + " is ambiguous: " + strings.Join(cands, ", "))
}

// DisplayNames maps each namespace's id to the label it is shown with: its name,
// unless another namespace in list shares the name, when it carries the start of
// its id too, enough to tell them apart: "work (3f2a)".
func DisplayNames(list []proto.Namespace) map[string]string {
	groups := map[string][]string{}
	for _, n := range list {
		groups[n.Name] = append(groups[n.Name], n.ID)
	}

	out := make(map[string]string, len(list))
	for name, ids := range groups {
		label(out, name, ids)
	}

	return out
}

// SessionNames maps each session's id to the label it is shown with: its name,
// unless another session of the same namespace in list shares the name, when it
// carries the start of its id too, as DisplayNames does for namespaces.
func SessionNames(list []proto.Session) map[string]string {
	type key struct{ ns, name string }

	groups := map[key][]string{}

	for _, s := range list {
		k := key{s.Namespace, s.Name}
		groups[k] = append(groups[k], s.ID)
	}

	out := make(map[string]string, len(list))
	for k, ids := range groups {
		label(out, k.name, ids)
	}

	return out
}

// SessionLabel looks session id up and returns the label it is shown with among
// its namespace's sessions (see SessionNames); just its name when they can't be
// listed.
//
// The list comes first: for a namespace of another machine the server has it at
// hand, where asking for the session is a round trip there. The session is asked
// for when it isn't among those of ns: it moved to another namespace, say, as
// its own was dropped.
func SessionLabel(api SessionAPI, ns, id string) (string, error) {
	if list, err := api.Sessions(ns); err == nil {
		if l, ok := SessionNames(list)[id]; ok {
			return l, nil
		}
	}

	s, err := api.Session(ns, id)
	if err != nil {
		return "", err
	}

	if list, err := api.Sessions(s.Namespace); err == nil {
		if l, ok := SessionNames(list)[s.ID]; ok {
			return l, nil
		}
	}

	return s.Name, nil
}

// label records in out the label of each of ids, the ids of the things sharing
// name: the name alone when it is the only one, else the name with the start of
// its id that tells it from the others.
func label(out map[string]string, name string, ids []string) {
	if len(ids) == 1 {
		out[ids[0]] = name

		return
	}

	for id, short := range shortIDs(ids) {
		out[id] = withID(name, short)
	}
}

// withID is a name followed by the start of an id: "work (3f2a)".
func withID(name, short string) string { return name + " (" + short + ")" }

// minShortID is the fewest characters of an id shown to tell it apart.
const minShortID = 4

// shortIDs maps each of ids, which are distinct, to its shortest start — at least
// minShortID characters, or the whole id when it is shorter — that no other id in
// ids shares.
func shortIDs(ids []string) map[string]string {
	longest := 0
	for _, id := range ids {
		longest = max(longest, len(id))
	}

	n := minShortID

	for ; n < longest; n++ {
		seen := map[string]bool{}
		clash := false

		for _, id := range ids {
			p := id[:min(n, len(id))]
			if seen[p] {
				clash = true

				break
			}

			seen[p] = true
		}

		if !clash {
			break
		}
	}

	out := make(map[string]string, len(ids))
	for _, id := range ids {
		out[id] = id[:min(n, len(id))]
	}

	return out
}

// DefaultNamespace finds the local namespace tm starts in among list.
func DefaultNamespace(list []proto.Namespace) (proto.Namespace, bool) {
	for _, n := range list {
		if n.Default && !n.IsRemote() {
			return n, true
		}
	}

	return proto.Namespace{}, false
}

// ResolveSession finds the session s names among list: s may be a session's
// id, the start of one (minShortID characters or more), its name, or a label
// that tells sessions of one name apart, as SessionNames makes them and as
// the error here lists them: "api (3f2a)". It reports found=false when
// nothing matches, and an error naming the candidates when more than one
// does. A whole id is never ambiguous, whatever else it is the start of.
func ResolveSession(list []proto.Session, s string) (sess proto.Session, found bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return proto.Session{}, false, nil
	}

	name, short, labeled := cutLabel(s)

	var hits []proto.Session

	for _, c := range list {
		switch {
		case c.ID == s:
			return c, true, nil
		case c.Name == s, len(s) >= minShortID && strings.HasPrefix(c.ID, s),
			labeled && c.Name == name && strings.HasPrefix(c.ID, short):
			hits = append(hits, c)
		}
	}

	switch len(hits) {
	case 0:
		return proto.Session{}, false, nil
	case 1:
		return hits[0], true, nil
	}

	ids := make([]string, 0, len(hits))
	for _, c := range hits {
		ids = append(ids, c.ID)
	}

	shorts := shortIDs(ids)
	cands := make([]string, 0, len(hits))

	for _, c := range hits {
		cands = append(cands, withID(c.Name, shorts[c.ID]))
	}

	return proto.Session{}, false, errors.New("session " + s + " is ambiguous: " + strings.Join(cands, ", "))
}

// cutLabel takes a label withID made apart: the name, and the start of the id.
func cutLabel(s string) (name, short string, ok bool) {
	rest, ok := strings.CutSuffix(s, ")")
	if !ok {
		return "", "", false
	}

	i := strings.LastIndex(rest, " (")
	if i < 0 || i+2 == len(rest) {
		return "", "", false
	}

	return rest[:i], rest[i+2:], true
}
