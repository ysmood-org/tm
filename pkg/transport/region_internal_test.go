package transport

import (
	"testing"

	"github.com/ysmood/got"
	"tailscale.com/tailcfg"
)

// A relay region goes by its name and its code, by the one of them its list
// has, or by its host, and never does anything to the terminal it is shown on.
func TestRegionName(t *testing.T) {
	g := got.T(t)

	nodes := []*tailcfg.DERPNode{nil, {HostName: "stun.example", STUNOnly: true}, {HostName: "relay.example"}}

	const tokyo, tok = "Tokyo", "tok"

	for _, c := range []struct{ name, code, want string }{
		{tokyo, tok, "Tokyo (tok)"},
		{tok, tok, tok},
		{"", tok, tok},
		{tokyo, "", tokyo},
		{"", "", "relay.example"},
		{"To\x1b[2Jkyo\n", "t\tok", "To[2Jkyo (tok)"},
	} {
		g.Eq(regionName(&tailcfg.DERPRegion{RegionID: 901, RegionName: c.name, RegionCode: c.code, Nodes: nodes}), c.want)
	}

	g.Eq(regionName(nil), "")
	g.Eq(relayHost(&tailcfg.DERPRegion{}), "")
}
