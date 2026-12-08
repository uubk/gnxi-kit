package gnmi

import (
	"strings"
	"sync/atomic"

	gpb "github.com/openconfig/gnmi/proto/gnmi"
)

// subscriptionModes are the modes of a subscription list, by their number.
var subscriptionModes = []gpb.SubscriptionList_Mode{gpb.SubscriptionList_STREAM, gpb.SubscriptionList_ONCE, gpb.SubscriptionList_POLL}

// SubscriptionCount counts the open subscriptions of each mode.
type SubscriptionCount struct{ modes [3]atomic.Int64 }

// Open counts a subscription of the mode until the function it returns is
// called. A mode without a number of its own is served as a stream.
func (c *SubscriptionCount) Open(mode gpb.SubscriptionList_Mode) (closed func()) {
	i := int(mode)
	if i < 0 || i >= len(c.modes) {
		i = int(gpb.SubscriptionList_STREAM)
	}
	c.modes[i].Add(1)
	return func() { c.modes[i].Add(-1) }
}

// Subscriptions counts the open subscriptions by mode: stream, once, poll.
func (c *SubscriptionCount) Subscriptions() map[string]int64 {
	out := map[string]int64{}
	for _, m := range subscriptionModes {
		out[strings.ToLower(m.String())] = c.modes[m].Load()
	}
	return out
}
