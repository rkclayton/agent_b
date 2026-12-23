package broker

import "time"

// routeTally is link.session's `routes`: how many times this end's session came to each
// route since the last record, and how long the latest took. Three fixed words at most.
type routeTally map[string]map[string]int64

func (t *routeTally) add(route string, took time.Duration) {
	if *t == nil {
		*t = routeTally{}
	}
	entry := (*t)[route]
	if entry == nil {
		entry = map[string]int64{}
		(*t)[route] = entry
	}
	entry["count"] = min(entry["count"]+1, 100_000)
	delete(entry, "ms")
	if took > 0 { // a route whose start was not seen states no time
		entry["ms"] = min(max(took.Milliseconds(), 1), 600_000)
	}
}

// into puts the tally on a record and starts the next one.
func (t *routeTally) into(record map[string]any) {
	if len(*t) > 0 {
		record["routes"] = map[string]map[string]int64(*t)
	}
	*t = nil
}
