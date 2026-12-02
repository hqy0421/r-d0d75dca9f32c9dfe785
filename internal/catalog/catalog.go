// Package catalog resolves vehicle runs and reader station codes.
package catalog

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"
)

var operatingZone = time.FixedZone("UTC+08", 8*60*60)

// Alias maps a reader short code to a station. An empty Vehicle makes the
// mapping public; a non-empty Vehicle restricts it to that vehicle. A nil To
// keeps the mapping open-ended, while a set To bounds a construction-period
// temporary interval. Priority breaks precedence between simultaneously
// effective mappings; a higher value wins.
type Alias struct {
	Code     string     `json:"code"`
	Stop     string     `json:"stop"`
	From     time.Time  `json:"from"`
	To       *time.Time `json:"to,omitempty"`
	Vehicle  string     `json:"vehicle,omitempty"`
	Priority int        `json:"priority,omitempty"`
}

// Resolution is the outcome of resolving a reader code at one instant.
type Resolution struct {
	Stop       string
	OK         bool
	Ambiguous  bool
	Candidates []string
}

type Run struct {
	ID      string    `json:"id"`
	Route   string    `json:"route"`
	Carrier string    `json:"carrier"`
	Vehicle string    `json:"vehicle"`
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	Stops   []string  `json:"stops"`
}

type Catalog struct {
	Aliases map[string][]Alias `json:"aliases"`
	Runs    map[string]Run     `json:"runs"`
}

func New() Catalog {
	return Catalog{Aliases: make(map[string][]Alias), Runs: make(map[string]Run)}
}

func ServiceDay(at time.Time) string {
	return at.In(operatingZone).Add(-4 * time.Hour).Format(time.DateOnly)
}

func (r Run) Position(stop string) int {
	return slices.Index(r.Stops, stop)
}

func (c *Catalog) PutAlias(a Alias) error {
	if a.Code == "" || a.Stop == "" || a.From.IsZero() {
		return errors.New("code, stop and effective time are required")
	}
	if a.To != nil && !a.To.After(a.From) {
		return errors.New("temporary interval must end after its effective time")
	}
	a.From = a.From.UTC()
	if a.To != nil {
		to := a.To.UTC()
		a.To = &to
	}
	history := c.Aliases[a.Code]
	// Equal code, vehicle and effective time replace that exact mapping, so a
	// temporary interval can be corrected or closed without stacking entries.
	i := sort.Search(len(history), func(i int) bool {
		if !history[i].From.Equal(a.From) {
			return history[i].From.After(a.From)
		}
		return history[i].Vehicle > a.Vehicle
	})
	switch {
	case i < len(history) && history[i].From.Equal(a.From) && history[i].Vehicle == a.Vehicle:
		history[i] = a
	case i > 0 && history[i-1].From.Equal(a.From) && history[i-1].Vehicle == a.Vehicle:
		history[i-1] = a
	default:
		history = slices.Insert(history, i, a)
	}
	c.Aliases[a.Code] = history
	return nil
}

// Resolve applies every mapping effective at at for the given vehicle.
// Within one (vehicle, priority) group the most recently published entry
// wins. The highest-priority group decides: distinct stations there mean the
// code is ambiguous and must be reviewed rather than guessed.
func (c Catalog) Resolve(code, vehicle string, at time.Time) Resolution {
	history := c.Aliases[code]
	type groupKey struct {
		vehicle  string
		priority int
	}
	groups := make(map[groupKey]string)
	for _, a := range history {
		if a.From.After(at) || (a.To != nil && !a.To.IsZero() && !at.Before(*a.To)) {
			continue
		}
		if a.Vehicle != "" && a.Vehicle != vehicle {
			continue
		}
		key := groupKey{a.Vehicle, a.Priority}
		// History is ordered by From, so a later iteration always supersedes
		// the earlier entry inside the same vehicle/priority group.
		groups[key] = a.Stop
	}
	if len(groups) == 0 {
		return Resolution{}
	}
	bestPriority := 0
	first := true
	for key := range groups {
		if first || key.priority > bestPriority {
			bestPriority, first = key.priority, false
		}
	}
	seen := make(map[string]bool)
	candidates := make([]string, 0)
	for key, stop := range groups {
		if key.priority != bestPriority || seen[stop] {
			continue
		}
		seen[stop] = true
		candidates = append(candidates, stop)
	}
	slices.Sort(candidates)
	if len(candidates) > 1 {
		return Resolution{OK: true, Ambiguous: true, Candidates: candidates}
	}
	return Resolution{Stop: candidates[0], OK: true}
}

func (c *Catalog) PutRun(r Run) error {
	if r.ID == "" || r.Route == "" || r.Carrier == "" || r.Vehicle == "" ||
		r.Start.IsZero() || !r.End.After(r.Start) || len(r.Stops) < 2 || len(r.Stops) > 500 {
		return errors.New("run requires identity, route, carrier, vehicle, increasing times and 2–500 stops")
	}
	seen := make(map[string]bool, len(r.Stops))
	for _, stop := range r.Stops {
		if stop == "" || seen[stop] {
			return fmt.Errorf("invalid or repeated stop %q", stop)
		}
		seen[stop] = true
	}
	r.Start, r.End = r.Start.UTC(), r.End.UTC()
	r.Stops = slices.Clone(r.Stops)
	c.Runs[r.ID] = r
	return nil
}
