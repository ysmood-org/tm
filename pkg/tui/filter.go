package tui

import (
	"cmp"
	"math"
	"slices"
	"unicode"

	"github.com/sahilm/fuzzy"
)

// rankItems returns the indices of items matching query, best match first. An
// empty query keeps the original order. Every item — the fixed /commands and
// the sessions alike — is fuzzy-matched on its text, so typing a few characters
// in any order narrows the list the same way everywhere: "ns" surfaces
// /new-session, "ds" surfaces /detach-session. The matcher favors a letter that
// starts a word, and both "/" and "-" count as word boundaries to it, so each
// word of a command is easy to reach: "h" finds /help ahead of /clear-history.
//
// In every list, recently used items go first, as in VS Code's quick picks,
// most recent first (see pickerItem.recent) — and in the main menu, sessions
// before commands. With no query that is within each group, so the sessions
// stay on top; with one, only those it matches from the start of a word go
// first — a fuzzy match can pick its letters from anywhere, and "h" should
// still find /help ahead of a recently used /share-namespace.
//
// With no query, the ports other machines forward through this one follow the
// first session (see liftPeers).
//
// What a query matches only by a row's other texts (see pickerItem.also) — a
// session by its directory, a namespace by its host — comes after everything it
// matches by name: a path is long enough for a few letters to be in most.
func rankItems(items []pickerItem, query string) []int {
	if query == "" {
		idx := make([]int, len(items))
		for i := range idx {
			idx[i] = i
		}

		// The main menu, the one list with commands, lists its sessions before
		// them: sorting by group keeps them so.
		slices.SortStableFunc(idx, func(a, b int) int {
			return cmp.Or(byPinned(items[a], items[b]), byGroup(items[a], items[b]), byRecent(items[a], items[b]))
		})

		return liftPeers(items, idx)
	}

	texts := make([]string, len(items))
	for i, it := range items {
		texts[i] = it.matchText()
	}

	var lifted, rest []int

	for _, m := range fuzzy.Find(query, texts) {
		if items[m.Index].recent > 0 && matchesWord(texts[m.Index], query) {
			lifted = append(lifted, m.Index)
		} else {
			rest = append(rest, m.Index)
		}
	}

	slices.SortStableFunc(lifted, func(a, b int) int {
		return cmp.Or(byGroup(items[a], items[b]), byRecent(items[a], items[b]))
	})

	named := slices.Concat(lifted, rest)

	return append(named, rankAlso(items, query, named)...)
}

// liftPeers moves the sessions other machines run (see pickerItem.peer) in idx,
// the order of items, to right after the first session. They can't be attached
// to, which is what counts as using one, so they would stay below every session
// that was: out of sight, once those fill the list. The first row stays the
// session used last, for Enter to go back to.
func liftPeers(items []pickerItem, idx []int) []int {
	var peers, rest []int

	for _, i := range idx {
		if items[i].peer {
			peers = append(peers, i)
		} else {
			rest = append(rest, i)
		}
	}

	at := 0
	if len(rest) > 0 && !items[rest[0]].isCmd {
		at = 1
	}

	return slices.Insert(rest, at, peers...)
}

// rankAlso returns the indices of the items query matches by one of their other
// texts (see pickerItem.also), best match first, leaving out those in named.
func rankAlso(items []pickerItem, query string, named []int) []int {
	var (
		texts []string
		owner []int // the item each of texts is of
	)

	for i, it := range items {
		if slices.Contains(named, i) {
			continue
		}

		for _, text := range it.also {
			texts, owner = append(texts, text), append(owner, i)
		}
	}

	var out []int

	for _, m := range fuzzy.Find(query, texts) {
		if i := owner[m.Index]; !slices.Contains(out, i) {
			out = append(out, i)
		}
	}

	return out
}

// byPinned orders a pinned item first (see pickerItem.pinned).
func byPinned(a, b pickerItem) int {
	switch {
	case a.pinned == b.pinned:
		return 0
	case a.pinned:
		return -1
	default:
		return 1
	}
}

// byGroup orders sessions before commands.
func byGroup(a, b pickerItem) int {
	switch {
	case a.isCmd == b.isCmd:
		return 0
	case b.isCmd:
		return -1
	default:
		return 1
	}
}

// byRecent orders the more recently used item first, and any recent one before
// the rest.
func byRecent(a, b pickerItem) int {
	rank := func(it pickerItem) int {
		if it.recent > 0 {
			return it.recent
		}

		return math.MaxInt
	}

	return cmp.Compare(rank(a), rank(b))
}

// matchesWord reports whether query's letters appear in order in text from the
// start of one of its words, ignoring case: "hi" in "/clear-history", but not
// "h" in "/share-namespace".
func matchesWord(text, query string) bool {
	t, q := []rune(text), []rune(query)

	for i := range t {
		startsWord := i == 0 || !isWordRune(t[i-1])
		if startsWord && isSubsequence(q, t[i:]) {
			return true
		}
	}

	return false
}

// isSubsequence reports whether q's runes appear in t in order, ignoring case,
// the first of them at t's start.
func isSubsequence(q, t []rune) bool {
	if len(q) == 0 || len(t) == 0 || unicode.ToLower(q[0]) != unicode.ToLower(t[0]) {
		return false
	}

	j := 0

	for _, r := range t {
		if j < len(q) && unicode.ToLower(r) == unicode.ToLower(q[j]) {
			j++
		}
	}

	return j == len(q)
}
