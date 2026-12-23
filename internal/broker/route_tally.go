package broker

import (
	"slices"
	"time"
)

// routeTally is route.use: how many times this end's session came to each route since
// the last report, and the times it took. Three fixed words at most.
type routeTally map[string]*routeUse

type routeUse struct {
	count int64
	took  [64]int64 // the latest, in a ring
	timed int
}

func (t *routeTally) add(route string, took time.Duration) {
	if *t == nil {
		*t = routeTally{}
	}
	use := (*t)[route]
	if use == nil {
		use = &routeUse{}
		(*t)[route] = use
	}
	use.count = min(use.count+1, 10_000)
	if took > 0 { // a route whose start was not seen has no time to state
		use.took[use.timed%len(use.took)] = min(max(took.Milliseconds(), 1), 600_000)
		use.timed++
	}
}

// take returns one route.use per route used and starts the next tally. A route that
// was never timed is left out: the receiver needs a time and 0 would be a false one.
func (t *routeTally) take() []map[string]any {
	var events []map[string]any
	for _, route := range []string{RouteLAN, RouteDirect, RouteRelay} {
		if use := (*t)[route]; use != nil && use.timed > 0 {
			took := slices.Clone(use.took[:min(use.timed, len(use.took))])
			slices.Sort(took)
			events = append(events, map[string]any{"route": route, "count": use.count, "ms": took[(len(took)-1)/2]})
		}
	}
	*t = nil
	return events
}
