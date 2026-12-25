// Package settings is what can be set about a machine's tm: the settings there
// are, what each takes, and their values as the home keeps them.
//
// A setting is one entry of All, and a method of Values that reads it for the
// part of tm it is about. The commands, the menu and the requests that set it —
// on this machine, or on those of the connected namespaces — know nothing of
// it but its name, so a new one needs nothing else.
package settings

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// The names of the settings.
const (
	Relay        = "relay"
	IdleTimeout  = "idle-timeout"
	HistoryLimit = "history-limit"
)

// Unset is the value that sets a setting back to its default.
const Unset = "default"

// What the settings with a default of their own are when nothing is set.
const (
	defaultIdle    = 5 * time.Minute
	defaultHistory = 500 << 20 // 500 MiB
)

// Setting is one thing that can be set.
type Setting struct {
	Name string
	// Default is what it is when it isn't set, in words or as a value it takes.
	Default string
	// Takes is what it can be set to, and Usage what it does.
	Takes string
	Usage string
	// parse checks a value, and returns it the way it is kept: two ways to
	// write one value are one value.
	parse func(value string) (string, error)
}

// All is every setting there is, by name.
var All = []Setting{
	{
		Name: HistoryLimit, Default: size(defaultHistory),
		Takes: "a size, such as 200MiB or 2GiB",
		Usage: "how large a session's history may grow before its oldest half is dropped",
		parse: parseSize,
	},
	{
		Name: IdleTimeout, Default: duration(defaultIdle),
		Takes: "a duration, such as 30m or 2h",
		Usage: "how long a namespace of another machine stays connected with nothing using it",
		parse: parseIdle,
	},
	{
		Name: Relay, Default: "tailcat's relays",
		Takes: "the URL of a relay list (a DERP map)",
		Usage: "relays of your own to share namespaces through first, the default ones being the fallback",
		parse: parseURL,
	},
}

// Find is the setting called name.
func Find(name string) (Setting, error) {
	names := make([]string, 0, len(All))

	for _, s := range All {
		if s.Name == name {
			return s, nil
		}

		names = append(names, s.Name)
	}

	return Setting{}, fmt.Errorf("no setting %q: there is %s", name, strings.Join(names, ", "))
}

// Parse checks value, as a user writes it, and returns it the way it is kept:
// "" for the default, whether it is asked for as such or spelled out.
func (s Setting) Parse(value string) (string, error) {
	value = strings.TrimSpace(value)

	switch value {
	case "":
		return "", fmt.Errorf("%s takes %s, or %q", s.Name, s.Takes, Unset)
	case Unset:
		return "", nil
	}

	kept, err := s.parse(value)
	if err != nil {
		return "", fmt.Errorf("%s takes %s, or %q: %w", s.Name, s.Takes, Unset, err)
	}

	if kept == s.Default {
		return "", nil
	}

	return kept, nil
}

// Values is what is set, by the name of the setting. One that isn't set is not
// in it, and one this tm doesn't know — a newer tm's — is kept as it is.
type Values map[string]string

// Get is the value of the setting called name, "" when it has its default. A
// value the setting doesn't take, which only an editor can have written, is as
// good as none.
func (v Values) Get(name string) string {
	s, err := Find(name)
	if err != nil || v[name] == "" {
		return ""
	}

	kept, err := s.Parse(v[name])
	if err != nil {
		return ""
	}

	return kept
}

// With is v with the setting called name set to value, as Parse returned it.
func (v Values) With(name, value string) Values {
	out := Values{}
	maps.Copy(out, v)

	if value == "" {
		delete(out, name)
	} else {
		out[name] = value
	}

	return out
}

// Relay is the URL of the relay list to share namespaces through first, "" for
// none.
func (v Values) Relay() string { return v.Get(Relay) }

// IdleTimeout is how long a namespace of another machine stays connected with
// nothing using it.
func (v Values) IdleTimeout() time.Duration {
	if d, err := time.ParseDuration(v.Get(IdleTimeout)); err == nil {
		return d
	}

	return defaultIdle
}

// HistoryLimit is how many bytes a session's log may grow to.
func (v Values) HistoryLimit() int64 {
	if n, err := bytes(v.Get(HistoryLimit)); err == nil {
		return n
	}

	return defaultHistory
}

func parseURL(value string) (string, error) {
	u, err := url.Parse(value)
	if err != nil {
		// Its own words repeat the URL, which may hold a password.
		return "", errors.New("that is no URL")
	}

	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("it has to start with https:// or http://")
	}

	return u.String(), nil
}

// minIdle is the shortest idle-timeout: with less a namespace would be let go
// between two looks at it.
const minIdle = 30 * time.Second

func parseIdle(value string) (string, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return "", errors.New("that is no duration")
	}

	if d < minIdle {
		return "", errors.New("at least " + duration(minIdle))
	}

	return duration(d), nil
}

// duration writes d without the zeros time.Duration ends with: "5m", not
// "5m0s".
func duration(d time.Duration) string {
	s := d.String()

	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}

	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}

	return s
}

// units is the units a size is written in, the largest first.
var units = []struct {
	name string
	size int64
}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}}

// minHistory is the smallest history-limit: a few screenfuls, colors and all.
const minHistory = 1 << 20

func parseSize(value string) (string, error) {
	n, err := bytes(value)
	if err != nil {
		return "", err
	}

	if n < minHistory {
		return "", errors.New("at least " + size(minHistory))
	}

	return size(n), nil
}

// bytes reads a size: a whole number and its unit, of which the first letter
// will do ("2G"). It has to have one: "500" could be meant as anything.
func bytes(value string) (int64, error) {
	digits := strings.TrimRight(value, "GgMmKkIiBb ")
	unit := strings.ToLower(strings.TrimSpace(value[len(digits):]))

	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("that is no size")
	}

	for _, u := range units {
		name := strings.ToLower(u.name)
		if unit != name && unit != name[:1] && unit != name[:1]+"b" {
			continue
		}

		if n > math.MaxInt64/u.size {
			return 0, errors.New("that is too large")
		}

		return n * u.size, nil
	}

	return 0, errors.New("it needs a unit: KiB, MiB or GiB")
}

// size writes n bytes in the largest unit it is a whole number of.
func size(n int64) string {
	for _, u := range units {
		if n%u.size == 0 {
			return strconv.FormatInt(n/u.size, 10) + u.name
		}
	}

	return strconv.FormatInt(n, 10) + "B"
}
