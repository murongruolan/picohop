package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// Regression invariants promoted from the isolated, reproducible audit.
func TestNodeLifecycleCloneHasNoFailureHistory(t *testing.T) {
	src := config.Node{ID: "source", Name: "source", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1}
	src.TestFailed, src.TestedAt, src.TestedAddr = true, time.Now(), src.TestKey()
	a := newTestApp(t, []config.Node{src}, config.Front{Type: config.FrontTypeDirect})
	dup, err := a.CloneNode(src.ID)
	if err != nil {
		t.Fatal(err)
	}
	preview := a.PreviewInvalidNodes()
	if slices.Contains(preview.IDs, dup.ID) {
		t.Fatalf("untested clone is offered for invalid-node removal: failed=%t testedAtZero=%t", dup.TestFailed, dup.TestedAt.IsZero())
	}
}

func TestNodeLifecycleCloneDoesNotRetireSubscriptionSource(t *testing.T) {
	src := subNode("source", "source", "127.0.0.1", 443)
	src.SubID, src.NameFromSub = "sub", src.Name
	a := newTestApp(t, []config.Node{src}, config.Front{Type: config.FrontTypeDirect})
	a.mu.Lock()
	a.cfg.Subscriptions = []config.Subscription{{ID: "sub", Name: "synthetic"}}
	a.mu.Unlock()
	dup, err := a.CloneNode(src.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	st := mergeSubNodes(a.cfg, "sub", []config.Node{src})
	a.mu.Unlock()
	original, _ := a.GetNode(src.ID)
	if original.SubMissing {
		removed, clearErr := a.ClearMissingNodes("sub")
		_, stillExists := a.GetNode(src.ID)
		t.Fatalf("refresh marks the still-present original as missing after clone: cloneSubID=%q missing=%d cleanupRemoved=%d originalSurvived=%t cleanupErr=%v", dup.SubID, st.Missing, removed, stillExists, clearErr)
	}
}

func TestNodeLifecycleStaleEditDoesNotRestoreDeletedSubscription(t *testing.T) {
	src := subNode("source", "source", "127.0.0.1", 443)
	src.SubID, src.NameFromSub = "sub", src.Name
	a := newTestApp(t, []config.Node{src}, config.Front{Type: config.FrontTypeDirect})
	a.mu.Lock()
	a.cfg.Subscriptions = []config.Subscription{{ID: "sub", Name: "synthetic"}}
	a.mu.Unlock()
	stale, _ := a.GetNode(src.ID)
	if err := a.DeleteSubscription("sub", false); err != nil {
		t.Fatal(err)
	}
	stale.Remark = "only the remark was edited"
	if _, err := a.UpdateNode(stale); err != nil {
		return // Explicit stale-version rejection is safe too.
	}
	current, _ := a.GetNode(src.ID)
	if current.SubID != "" {
		t.Fatalf("stale remark edit restored orphan subscription ownership: subID=%q subscriptions=%d", current.SubID, len(a.Subscriptions()))
	}
}

func TestNodeLifecycleBatchRejectsAmbiguousID(t *testing.T) {
	a := newTestApp(t, []config.Node{
		{ID: "duplicate", Name: "first", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1},
		{ID: "other", Name: "other", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 2},
		{ID: "duplicate", Name: "last", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 3},
	}, config.Front{Type: config.FrontTypeDirect})
	count, err := a.UpdateNodesBatch([]string{"duplicate", "other"}, map[string]json.RawMessage{"remark": json.RawMessage(`"edited"`)})
	if err == nil {
		nodes := a.NodeConfigs()
		t.Fatalf("ambiguous batch succeeded: updated=%d firstRemark=%q lastRemark=%q", count, nodes[0].Remark, nodes[2].Remark)
	}
}

func TestNodeLifecycleDeleteRejectsAmbiguousID(t *testing.T) {
	a := newTestApp(t, []config.Node{
		{ID: "duplicate", Name: "first", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1},
		{ID: "duplicate", Name: "last", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 2},
	}, config.Front{Type: config.FrontTypeDirect})
	if err := a.DeleteNodes([]string{"duplicate"}); err == nil {
		t.Fatalf("ambiguous deletion succeeded: remaining=%d (started with two records)", a.CountNodes())
	}
}

func TestNodeLifecycleRefreshCannotResurrectDeletedSubscription(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var released sync.Once
	releaseResponse := func() { released.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprintln(w, "proxies:\n  - name: synthetic\n    type: socks5\n    server: 127.0.0.1\n    port: 1")
	}))
	defer srv.Close()
	defer releaseResponse()
	a := newSubTestApp(t, []config.Subscription{{ID: "sub", Name: "synthetic", URL: srv.URL, Disabled: true}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := a.RefreshSubscription(ctx, "sub"); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("synthetic refresh did not enter the local server")
	}
	if err := a.DeleteSubscription("sub", true); err != nil {
		t.Fatal(err)
	}
	releaseResponse()
	select {
	case err := <-done:
		if err != nil {
			return // Refusing a refresh whose subscription was deleted is safe.
		}
	case <-ctx.Done():
		t.Fatal("synthetic refresh failed to finish")
	}
	if nodes := a.NodeConfigs(); len(nodes) != 0 {
		t.Fatalf("completed refresh recreated nodes after deleting their subscription: nodes=%d subID=%q subscriptions=%d", len(nodes), nodes[0].SubID, len(a.Subscriptions()))
	}
}

func TestNodeLifecycleCosmeticEditKeepsRunningListener(t *testing.T) {
	for _, field := range []string{"name", "remark", "no-change"} {
		t.Run(field, func(t *testing.T) {
			base := freeBase(t, 27600, 1)
			src := config.Node{ID: "source", Name: "source", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, ListenHost: "127.0.0.1", ListenPort: base}
			a := newTestApp(t, []config.Node{src}, config.Front{Type: config.FrontTypeDirect})
			if err := a.Activate([]string{src.ID}); err != nil {
				t.Fatal(err)
			}
			before := a.serverOf(src.ID)
			conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", base), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			if _, err := conn.Write([]byte{5, 1, 0}); err != nil {
				t.Fatal(err)
			}
			var response [2]byte
			if _, err := io.ReadFull(conn, response[:]); err != nil || response != [2]byte{5, 0} {
				t.Fatalf("synthetic SOCKS greeting failed: response=%v err=%v", response, err)
			}
			edit, _ := a.GetNode(src.ID)
			switch field {
			case "name":
				edit.Name = "renamed"
			case "remark":
				edit.Remark = "new remark"
			}
			if _, err := a.UpdateNode(edit); err != nil {
				t.Fatal(err)
			}
			if a.serverOf(src.ID) != before || !before.Running() {
				_, streamErr := conn.Read(response[:1])
				t.Fatalf("%s edit replaced the listener and closed existing stream: %v", field, streamErr)
			}
		})
	}
}
