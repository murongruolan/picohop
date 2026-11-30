package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

func TestExitLocationPublishesIPBeforeDetails(t *testing.T) {
	const ip = "203.0.113.7"
	var published atomic.Bool
	var requests atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !published.Load() || r.URL.Path != "/"+ip+"/json" {
			t.Errorf("lookup before publishing the detected IP or for the wrong IP: %s", r.URL.Path)
		}
		if requests.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			fmt.Fprintf(w, `{"ip":%q,"country":" jp ","city":"Tokyo "}`, ip)
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	defer finish()

	a := exitLocationTestApp(t, server, "n1", "n2")
	var testEvents atomic.Int32
	refreshed := make(chan struct{}, 1)
	unsub := a.Subscribe(func(e Event) {
		if e.Kind == EventTestDone {
			testEvents.Add(1)
			if e.Text == "n1\x00"+TestExit {
				published.Store(true)
			}
		}
		if e.Kind == EventNodes {
			select {
			case refreshed <- struct{}{}:
			default:
			}
		}
	})
	defer unsub()

	ctx, cancel := context.WithCancel(t.Context())
	a.writeTestResult(ctx, "n1", TestExit, false, measured{ok: true, exitIP: ip})
	cancel() // The batch context is done while the location request is still in flight.
	waitSignal(t, started, "exit location request")
	assertExitLocation(t, a, "n1", ip, ExitLocation{Pending: true})

	a.writeTestResult(t.Context(), "n2", TestExit, false, measured{ok: true, exitIP: ip})
	assertExitLocation(t, a, "n2", ip, ExitLocation{Pending: true})
	finish()
	waitSignal(t, refreshed, "location refresh event")
	want := ExitLocation{Country: "JP", City: "Tokyo"}
	assertExitLocation(t, a, "n1", ip, want)
	assertExitLocation(t, a, "n2", ip, want)
	if got := testEvents.Load(); got != 2 {
		t.Fatalf("got %d testDone events for two IP tests", got)
	}

	// A subsequent test reuses the completed cache as well as coalescing requests in flight.
	a.writeTestResult(t.Context(), "n1", TestExit, false, measured{ok: true, exitIP: ip})
	assertExitLocation(t, a, "n1", ip, want)
	if got := requests.Load(); got != 1 {
		t.Fatalf("looked up the same IP %d times", got)
	}
}

func TestExitLocationLateReplyCannotFollowNewIP(t *testing.T) {
	const oldIP, newIP = "203.0.113.7", "198.51.100.7"
	oldStarted, releaseOld := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + oldIP + "/json":
			close(oldStarted)
			select {
			case <-releaseOld:
				fmt.Fprint(w, `{"country":"JP","city":"Tokyo"}`)
			case <-r.Context().Done():
			}
		case "/" + newIP + "/json":
			fmt.Fprint(w, `{"country":"CA"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	var once sync.Once
	finishOld := func() { once.Do(func() { close(releaseOld) }) }
	defer finishOld()

	a := exitLocationTestApp(t, server, "n1")
	refreshed := make(chan struct{}, 2)
	unsub := a.Subscribe(func(e Event) {
		if e.Kind == EventNodes {
			refreshed <- struct{}{}
		}
	})
	defer unsub()

	a.writeTestResult(t.Context(), "n1", TestExit, false, measured{ok: true, exitIP: oldIP})
	waitSignal(t, oldStarted, "old IP lookup")
	a.writeTestResult(t.Context(), "n1", TestExit, false, measured{ok: true, exitIP: newIP})
	waitSignal(t, refreshed, "new IP location")
	assertExitLocation(t, a, "n1", newIP, ExitLocation{Country: "CA"})
	finishOld()
	waitSignal(t, refreshed, "late old IP location")
	assertExitLocation(t, a, "n1", newIP, ExitLocation{Country: "CA"})

	a.writeTestResult(t.Context(), "n1", TestExit, false, measured{})
	row := a.Nodes()[0]
	if row.ExitIP != "" || row.ExitLocation != nil {
		t.Fatalf("a failed IP test must clear the stale IP and tooltip: %+v", row)
	}
}

func TestExitLocationFailuresPreserveIP(t *testing.T) {
	const mismatch, limited, empty = "203.0.113.1", "203.0.113.2", "203.0.113.3"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + mismatch + "/json":
			fmt.Fprint(w, `{"ip":"203.0.113.100","country":"CN","city":"Beijing"}`)
		case "/" + limited + "/json":
			w.WriteHeader(http.StatusTooManyRequests)
		case "/" + empty + "/json":
			fmt.Fprint(w, `{"country":" ","city":" "}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	a := exitLocationTestApp(t, server, "n1")
	refreshed := make(chan struct{}, 1)
	unsub := a.Subscribe(func(e Event) {
		if e.Kind == EventNodes {
			refreshed <- struct{}{}
		}
	})
	defer unsub()
	for _, tc := range []struct{ ip, wantError string }{
		{mismatch, "返回的 IP 与出口 IP 不一致"},
		{limited, "429"},
		{empty, ""},
	} {
		a.writeTestResult(t.Context(), "n1", TestExit, false, measured{ok: true, exitIP: tc.ip})
		waitSignal(t, refreshed, "location result for "+tc.ip)
		row := a.Nodes()[0]
		loc := row.ExitLocation
		if row.ExitIP != tc.ip || loc == nil || loc.Pending || loc.Country != "" || loc.City != "" ||
			(tc.wantError == "" && loc.Error != "") || !strings.Contains(loc.Error, tc.wantError) {
			t.Fatalf("got IP %q and location %+v, want IP %q with error containing %q", row.ExitIP, loc, tc.ip, tc.wantError)
		}
	}

	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	loc := a.fetchExitLocation(ctx, server.URL+"/{ip}/json", empty)
	if loc.Error != "地区查询超时" {
		t.Fatalf("unexpected timeout result: %+v", loc)
	}
}

func exitLocationTestApp(t *testing.T, server *httptest.Server, ids ...string) *App {
	t.Helper()
	nodes := make([]config.Node, 0, len(ids))
	for _, id := range ids {
		nodes = append(nodes, config.Node{ID: id, Name: id, Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1})
	}
	a := newTestApp(t, nodes, config.Front{})
	a.enableExitLocationLookup(server.URL + "/{ip}/json")
	return a
}

func assertExitLocation(t *testing.T, a *App, id, ip string, want ExitLocation) {
	t.Helper()
	for _, row := range a.Nodes() {
		if row.ID == id {
			if row.ExitIP != ip || row.ExitLocation == nil || *row.ExitLocation != want {
				t.Fatalf("node %q: got IP %q and location %+v, want %q and %+v", id, row.ExitIP, row.ExitLocation, ip, want)
			}
			return
		}
	}
	t.Fatalf("missing node %q", id)
}
