package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/langerma/dumpstore/internal/broker"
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

// TestGetEventsSubscribedBeforeHeaders covers #235: once the client has
// the 200, its subscriptions exist, so an event published right away is
// delivered. The handler used to flush the headers first and subscribe
// after, and the integration test slept 500 ms to cover that window. The
// probe records the subscriber count at the first Flush, the moment the
// client can see the response, so the order is checked exactly.
func TestGetEventsSubscribedBeforeHeaders(t *testing.T) {
	b := broker.New()
	h := &Handler{broker: b}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &flushProbe{ResponseRecorder: httptest.NewRecorder(), atFlush: -1, flushed: make(chan struct{})}
	w.count = func() int { return b.Subscribers("pool.query") }
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.getEvents(w, httptest.NewRequest("GET", "/?topics=pool.query", nil).WithContext(ctx))
	}()
	select {
	case <-w.flushed:
	case <-time.After(5 * time.Second):
		t.Fatal("handler never flushed")
	}
	cancel()
	<-done
	if w.atFlush != 1 {
		t.Fatalf("%d subscribers when the headers were flushed, want 1", w.atFlush)
	}
}

// flushProbe records count() at the first Flush.
type flushProbe struct {
	*httptest.ResponseRecorder
	count   func() int
	atFlush int
	flushed chan struct{}
}

func (p *flushProbe) Flush() {
	if p.atFlush < 0 {
		p.atFlush = p.count()
		close(p.flushed)
	}
	p.ResponseRecorder.Flush()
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

// TestTypedAdapterRequiresJSONBody covers #219: a body declared as anything
// but JSON is refused with 415, so a cross-site page can't send one without
// a CORS preflight (which fails). An absent optional body needs no header.
func TestTypedAdapterRequiresJSONBody(t *testing.T) {
	type req struct {
		Body struct {
			Key string `json:"key"`
		} `body:""`
	}
	mux := http.NewServeMux()
	mux.Handle("POST /x", typed(func(_ context.Context, _ req) (struct{}, error) { return struct{}{}, nil }, 0))
	for ct, want := range map[string]int{
		"application/json":                  http.StatusOK,
		"application/json; charset=utf-8":   http.StatusOK,
		"text/plain":                        http.StatusUnsupportedMediaType,
		"application/x-www-form-urlencoded": http.StatusUnsupportedMediaType,
		"multipart/form-data; boundary=x":   http.StatusUnsupportedMediaType,
		"":                                  http.StatusUnsupportedMediaType,
	} {
		r := httptest.NewRequest("POST", "/x", strings.NewReader(`{"key":"v"}`))
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("Content-Type %q: %d %q, want %d", ct, w.Code, w.Body.String(), want)
		}
	}

	type opt struct {
		Body struct {
			Key string `json:"key"`
		} `body:"optional"`
	}
	mux.Handle("POST /opt", typed(func(_ context.Context, _ opt) (struct{}, error) { return struct{}{}, nil }, 0))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/opt", nil))
	if w.Code != http.StatusOK {
		t.Errorf("empty optional body without Content-Type: %d %q, want 200", w.Code, w.Body.String())
	}
}
