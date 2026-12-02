package catalog

import (
	"testing"
	"time"
)

func at(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return t
}

func until(value string) *time.Time {
	t := at(value)
	return &t
}

func TestResolveFallsBackToPublicAliasOutsideTemporaryInterval(t *testing.T) {
	c := New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Public mapping of the borrowed short code.
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "junction", From: at("2025-01-01T00:00:00Z")}))
	// The construction shuttle borrows the same code inside a temporary window.
	must(c.PutAlias(Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42", Priority: 10,
		From: at("2026-02-01T00:00:00Z"), To: until("2026-02-08T00:00:00Z"),
	}))

	cases := []struct {
		name     string
		vehicle  string
		when     time.Time
		wantStop string
		wantOK   bool
	}{
		{"shuttle inside interval uses its own stop", "S42", at("2026-02-01T01:00:00Z"), "worksite", true},
		{"interval start is inclusive", "S42", at("2026-02-01T00:00:00Z"), "worksite", true},
		{"other vehicle never sees the restricted stop", "N27", at("2026-02-01T01:00:00Z"), "junction", true},
		{"interval end restores the public mapping", "S42", at("2026-02-08T00:00:00Z"), "junction", true},
		{"after the interval the public mapping holds", "S42", at("2026-03-01T00:00:00Z"), "junction", true},
		{"before the interval the public mapping holds", "S42", at("2026-01-31T23:59:00Z"), "junction", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := c.Resolve("dock-x", tc.vehicle, tc.when)
			if got.OK != tc.wantOK || got.Stop != tc.wantStop || got.Ambiguous {
				t.Fatalf("Resolve = %+v, want stop %q", got, tc.wantStop)
			}
		})
	}
}

func TestResolveUnknownCodeBeforeFirstEffectiveTime(t *testing.T) {
	c := New()
	if err := c.PutAlias(Alias{Code: "dock-n", Stop: "north", From: at("2026-01-01T00:00:00Z")}); err != nil {
		t.Fatal(err)
	}
	if got := c.Resolve("dock-n", "N27", at("2025-12-31T23:59:00Z")); got.OK {
		t.Fatalf("expected no mapping, got %+v", got)
	}
}

func TestResolveLatestEntryWinsWithinVehicleAndPriorityGroup(t *testing.T) {
	c := New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.PutAlias(Alias{Code: "dock-n", Stop: "north", From: at("2025-01-01T00:00:00Z")}))
	// A correction republished later with the same key must replace, not stack.
	must(c.PutAlias(Alias{Code: "dock-n", Stop: "north-gate", From: at("2025-01-01T00:00:00Z")}))
	must(c.PutAlias(Alias{Code: "dock-n", Stop: "quay", From: at("2026-03-01T00:00:00Z")}))

	if got := c.Resolve("dock-n", "", at("2026-02-01T00:00:00Z")); got.Stop != "north-gate" || got.Ambiguous {
		t.Fatalf("replacement mapping = %+v, want north-gate", got)
	}
	if got := c.Resolve("dock-n", "", at("2026-04-01T00:00:00Z")); got.Stop != "quay" || got.Ambiguous {
		t.Fatalf("latest mapping = %+v, want quay", got)
	}
}

func TestResolveSamePriorityDifferentStopsIsAmbiguous(t *testing.T) {
	c := New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "junction", From: at("2025-01-01T00:00:00Z")}))
	must(c.PutAlias(Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42",
		From: at("2026-02-01T00:00:00Z"), To: until("2026-02-08T00:00:00Z"),
	}))

	got := c.Resolve("dock-x", "S42", at("2026-02-02T00:00:00Z"))
	if !got.OK || !got.Ambiguous {
		t.Fatalf("expected ambiguity, got %+v", got)
	}
	wantCandidates := []string{"junction", "worksite"}
	if len(got.Candidates) != 2 || got.Candidates[0] != wantCandidates[0] || got.Candidates[1] != wantCandidates[1] {
		t.Fatalf("candidates = %v, want %v", got.Candidates, wantCandidates)
	}
	if got.Stop != "" {
		t.Fatalf("ambiguous resolution must not name a stop, got %q", got.Stop)
	}

	// Once the interval closes, only the public mapping remains effective.
	if later := c.Resolve("dock-x", "S42", at("2026-02-09T00:00:00Z")); later.Ambiguous || later.Stop != "junction" {
		t.Fatalf("post-interval resolution = %+v, want junction", later)
	}
}

func TestResolveHigherPriorityRemovesAmbiguity(t *testing.T) {
	c := New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "junction", From: at("2025-01-01T00:00:00Z")}))
	must(c.PutAlias(Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42",
		From: at("2026-02-01T00:00:00Z"), To: until("2026-02-08T00:00:00Z"),
	}))
	must(c.PutAlias(Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42", Priority: 5,
		From: at("2026-02-01T00:00:00Z"), To: until("2026-02-08T00:00:00Z"),
	}))

	got := c.Resolve("dock-x", "S42", at("2026-02-02T00:00:00Z"))
	if got.Ambiguous || got.Stop != "worksite" {
		t.Fatalf("higher-priority mapping = %+v, want worksite without ambiguity", got)
	}
}

func TestResolveNegativePrioritiesSelectTheHighest(t *testing.T) {
	c := New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "south", Priority: -10, From: at("2025-01-01T00:00:00Z")}))
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "north", Priority: -5, From: at("2025-01-01T00:00:00Z")}))
	if got := c.Resolve("dock-x", "", at("2026-01-01T00:00:00Z")); got.Ambiguous || got.Stop != "north" {
		t.Fatalf("negative-priority resolution = %+v, want north", got)
	}
}

func TestPutAliasRejectsReversedOrEmptyInterval(t *testing.T) {
	c := New()
	err := c.PutAlias(Alias{
		Code: "dock-x", Stop: "worksite",
		From: at("2026-02-08T00:00:00Z"), To: until("2026-02-01T00:00:00Z"),
	})
	if err == nil {
		t.Fatal("expected rejection of an interval ending before it starts")
	}
}

func TestPutAliasKeepsVehicleScopedAndPublicHistorySeparate(t *testing.T) {
	c := New()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	from := at("2026-02-01T00:00:00Z")
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "junction", From: from}))
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "worksite", Vehicle: "S42", From: from}))
	// Re-publishing the public entry replaces only the public row.
	must(c.PutAlias(Alias{Code: "dock-x", Stop: "junction-plaza", From: from}))

	history := c.Aliases["dock-x"]
	if len(history) != 2 {
		t.Fatalf("history = %+v, want two separately keyed rows", history)
	}
	if got := c.Resolve("dock-x", "S42", at("2026-02-02T00:00:00Z")); !got.Ambiguous {
		t.Fatalf("scoped and public rows at equal priority must conflict, got %+v", got)
	}
	if got := c.Resolve("dock-x", "N27", at("2026-02-02T00:00:00Z")); got.Stop != "junction-plaza" || got.Ambiguous {
		t.Fatalf("other vehicle = %+v, want junction-plaza", got)
	}
}
