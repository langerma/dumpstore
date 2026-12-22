package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dumpstore/internal/broker"
)

// TestTypedAdapterBodyLimit covers #280: a JSON body over maxBodyBytes is
// refused with 413 instead of being buffered whole by a root process.
func TestTypedAdapterBodyLimit(t *testing.T) {
	type req struct {
		Body struct {
			Key string `json:"key"`
		} `body:""`
	}
	ok := func(r req) (struct{}, error) { return struct{}{}, nil }

	big := `{"key":"` + strings.Repeat("x", maxBodyBytes) + `"}`
	rec := serveTyped(ok, "POST /x", "POST", "/x", big)
	if rec.Code != http.StatusRequestEntityTooLarge || !strings.Contains(rec.Body.String(), "request body larger than") {
		t.Fatalf("oversized body: %d %q", rec.Code, rec.Body.String())
	}

	fits := `{"key":"` + strings.Repeat("x", maxBodyBytes-20) + `"}`
	if rec := serveTyped(ok, "POST /x", "POST", "/x", fits); rec.Code != http.StatusOK {
		t.Fatalf("body under the cap: %d %q", rec.Code, rec.Body.String())
	}
}

// TestGetEventsDedupesTopics covers #280: "?topics=pool.query,pool.query" used to
// subscribe twice and keep only the second channel in its map, so the first
// was never read or unsubscribed. After the client goes away, no subscriber
// may be left.
func TestGetEventsDedupesTopics(t *testing.T) {
	b := broker.New()
	h := &Handler{broker: b}
	srv := httptest.NewServer(http.HandlerFunc(h.getEvents))
	defer srv.Close()

	// Deferred after srv.Close, so it runs first even when a check fails:
	// srv.Close waits for the handler, which ends when the request does.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/?topics=pool.query,pool.query,%20pool.query,dataset.query", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	waitFor(t, func() bool { return b.Subscribers("pool.query") == 1 && b.Subscribers("dataset.query") == 1 },
		"one subscriber per topic while connected")
	cancel()
	resp.Body.Close()
	waitFor(t, func() bool { return b.Subscribers("pool.query") == 0 && b.Subscribers("dataset.query") == 0 },
		"no subscriber left after disconnect")
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
