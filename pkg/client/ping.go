package client

import "github.com/ysmood-org/tm/pkg/proto"

// Pinged is a namespace of another machine that is pinged, for /ping and `tm
// namespace ping`: how its machine is reached, or why it isn't.
type Pinged struct {
	proto.Link

	NS  proto.Namespace
	Err error
	// Waiting is set until it answered, or failed to, for the first time.
	Waiting bool
}
