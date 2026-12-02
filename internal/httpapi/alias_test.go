package httpapi_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"fareweave/internal/catalog"
	"fareweave/internal/clearing"
	"fareweave/internal/events"
	"fareweave/internal/httpapi"
	"fareweave/internal/journey"
	"fareweave/internal/ledger"
)

func mustTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func untilTime(t *testing.T, value string) *time.Time {
	t.Helper()
	parsed := mustTime(t, value)
	return &parsed
}

func send(t *testing.T, h http.Handler, method, path string, body any, want int) []byte {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, reader))
	if rec.Code != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	return rec.Body.Bytes()
}

func shuttleHandler(t *testing.T) http.Handler {
	t.Helper()
	store, err := ledger.Open(filepath.Join(t.TempDir(), "state.json"), "2026-02")
	if err != nil {
		t.Fatal(err)
	}
	return httpapi.New(store, fixedNow)
}

// TestTemporaryAliasAmbiguityKeepsPaidBoardingOutOfPreview drives the full
// construction-period rule through the HTTP desk: an equal-priority conflict
// marks the tap for review and its paid boarding must never reach settlement.
func TestTemporaryAliasAmbiguityKeepsPaidBoardingOutOfPreview(t *testing.T) {
	h := shuttleHandler(t)

	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-x", Stop: "junction", From: mustTime(t, "2025-01-01T00:00:00+08:00"),
	}, http.StatusNoContent)
	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42",
		From: mustTime(t, "2026-02-10T00:00:00+08:00"),
		To:   untilTime(t, "2026-02-12T00:00:00+08:00"),
	}, http.StatusNoContent)
	send(t, h, "PUT", "/catalog/runs", catalog.Run{
		ID: "B-0210", Route: "S4", Carrier: "birch", Vehicle: "S42",
		Start: mustTime(t, "2026-02-10T08:00:00+08:00"),
		End:   mustTime(t, "2026-02-10T10:00:00+08:00"),
		Stops: []string{"junction", "worksite", "south"},
	}, http.StatusNoContent)

	ambiguous := parse[events.Assignment](t, send(t, h, "POST", "/taps", events.Tap{
		ID: "shuttle-board", Card: "card-7", RunID: "B-0210", Vehicle: "S42",
		Reader: "S42-front", Code: "dock-x",
		At:   mustTime(t, "2026-02-10T09:00:00+08:00"),
		Kind: events.Board,
		Paid: 600,
	}, http.StatusCreated))
	check(t, "ambiguous issue", ambiguous.Issue, "ambiguous_stop")
	check(t, "ambiguous candidates", ambiguous.Candidates, []string{"junction", "worksite"})
	if ambiguous.Stop != "" || ambiguous.Position != -1 {
		t.Fatalf("ambiguous tap must not claim a stop: %+v", ambiguous)
	}

	rebuilt := parse[journey.Result](t, send(t, h, "GET", "/journeys/card-7", nil, http.StatusOK))
	if len(rebuilt.Journeys) != 0 || len(rebuilt.Issues) != 1 {
		t.Fatalf("pending review tap cannot open a journey: %+v", rebuilt)
	}
	check(t, "journey issue code", rebuilt.Issues[0].Code, "ambiguous_stop")

	preview := parse[clearing.Report](t, send(t, h, "GET", "/cycles/2026-02/preview", nil, http.StatusOK))
	if len(preview.Postings) != 0 || len(preview.Totals) != 0 {
		t.Fatalf("paid boarding under review must not enter the trial: %+v", preview)
	}
	if len(preview.Issues) != 1 || preview.Issues[0].Code != "ambiguous_stop" {
		t.Fatalf("trial must still surface the review item: %+v", preview.Issues)
	}

	// Raising the shuttle mapping above the public priority resolves the
	// conflict; the same raw evidence now settles without any new tap arriving.
	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42", Priority: 10,
		From: mustTime(t, "2026-02-10T00:00:00+08:00"),
		To:   untilTime(t, "2026-02-12T00:00:00+08:00"),
	}, http.StatusNoContent)
	resolved := parse[events.Assignment](t, send(t, h, "GET", "/taps/shuttle-board", nil, http.StatusOK))
	check(t, "resolved raw tap untouched", resolved.Tap, ambiguous.Tap)
	check(t, "resolved stop", resolved.Stop, "worksite")
	check(t, "resolved issue", resolved.Issue, "")
	preview = parse[clearing.Report](t, send(t, h, "GET", "/cycles/2026-02/preview", nil, http.StatusOK))
	check(t, "resolved trial totals", preview.Totals, clearing.Allocation{"birch": 600})
}

// TestTemporaryIntervalExpiryRestoresPublicMapping proves the borrowed code
// resolves to the vehicle stop only inside the configured window.
func TestTemporaryIntervalExpiryRestoresPublicMapping(t *testing.T) {
	h := shuttleHandler(t)
	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-x", Stop: "junction", From: mustTime(t, "2025-01-01T00:00:00+08:00"),
	}, http.StatusNoContent)
	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42", Priority: 10,
		From: mustTime(t, "2026-02-10T00:00:00+08:00"),
		To:   untilTime(t, "2026-02-12T00:00:00+08:00"),
	}, http.StatusNoContent)
	send(t, h, "PUT", "/catalog/runs", catalog.Run{
		ID: "B-0213", Route: "S4", Carrier: "birch", Vehicle: "S42",
		Start: mustTime(t, "2026-02-13T08:00:00+08:00"),
		End:   mustTime(t, "2026-02-13T10:00:00+08:00"),
		Stops: []string{"junction", "south"},
	}, http.StatusNoContent)

	after := parse[events.Assignment](t, send(t, h, "POST", "/taps", events.Tap{
		ID: "post-window", Card: "card-8", RunID: "B-0213", Vehicle: "S42",
		Reader: "S42-front", Code: "dock-x",
		At:   mustTime(t, "2026-02-13T09:00:00+08:00"),
		Kind: events.Board,
		Paid: 100,
	}, http.StatusCreated))
	check(t, "restored public stop", after.Stop, "junction")
	check(t, "no issue after interval", after.Issue, "")
}

// TestAliasCorrectionReattributesAtTapInstant shows that republishing a
// mapping never edits raw evidence: every inspection recomputes the stop and
// the carrier money using the tap's own instant, including taps settled late.
func TestAliasCorrectionReattributesAtTapInstant(t *testing.T) {
	h := shuttleHandler(t)
	// Initially only public mappings exist.
	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-x", Stop: "junction", From: mustTime(t, "2025-01-01T00:00:00+08:00"),
	}, http.StatusNoContent)
	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-s", Stop: "south", From: mustTime(t, "2025-01-01T00:00:00+08:00"),
	}, http.StatusNoContent)
	send(t, h, "PUT", "/catalog/runs", catalog.Run{
		ID: "B-0210", Route: "S4", Carrier: "birch", Vehicle: "S42",
		Start: mustTime(t, "2026-02-10T08:00:00+08:00"),
		End:   mustTime(t, "2026-02-10T10:00:00+08:00"),
		Stops: []string{"junction", "worksite", "south"},
	}, http.StatusNoContent)

	tap := events.Tap{
		ID: "instant-check", Card: "card-9", RunID: "B-0210", Vehicle: "S42",
		Reader: "S42-front", Code: "dock-x",
		At:   mustTime(t, "2026-02-10T09:00:00+08:00"),
		Kind: events.Board,
		Paid: 300,
	}
	first := parse[events.Assignment](t, send(t, h, "POST", "/taps", tap, http.StatusCreated))
	check(t, "initial public resolution", first.Stop, "junction")
	send(t, h, "POST", "/taps", events.Tap{
		ID: "instant-alight", Card: "card-9", RunID: "B-0210", Vehicle: "S42",
		Reader: "S42-rear", Code: "dock-s",
		At:   mustTime(t, "2026-02-10T09:40:00+08:00"),
		Kind: events.Alight,
	}, http.StatusCreated)

	// A high-priority temporary window covers the board instant but not the
	// present day: historical attribution must still follow the tap instant.
	send(t, h, "PUT", "/catalog/aliases", catalog.Alias{
		Code: "dock-x", Stop: "worksite", Vehicle: "S42", Priority: 10,
		From: mustTime(t, "2026-02-10T08:30:00+08:00"),
		To:   untilTime(t, "2026-02-10T09:30:00+08:00"),
	}, http.StatusNoContent)
	again := parse[events.Assignment](t, send(t, h, "GET", "/taps/instant-check", nil, http.StatusOK))
	// Stored evidence normalizes the occurrence time to UTC; the payload itself is untouched.
	storedTap := tap
	storedTap.At = tap.At.UTC()
	check(t, "raw evidence preserved", again.Tap, storedTap)
	check(t, "re-resolved at tap instant", again.Stop, "worksite")
	check(t, "re-resolved position", again.Position, 1)

	rebuilt := parse[journey.Result](t, send(t, h, "GET", "/journeys/card-9", nil, http.StatusOK))
	if len(rebuilt.Issues) != 0 || len(rebuilt.Journeys) != 1 {
		t.Fatalf("corrected evidence must rebuild a clean journey: %+v", rebuilt)
	}
	preview := parse[clearing.Report](t, send(t, h, "GET", "/cycles/2026-02/preview", nil, http.StatusOK))
	check(t, "reattributed money", preview.Totals, clearing.Allocation{"birch": 300})
	if len(preview.Issues) != 0 {
		t.Fatalf("corrected evidence must clear cleanly: %+v", preview.Issues)
	}
}
