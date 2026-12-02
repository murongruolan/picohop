package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

const transactionSubBody = "proxies:\n  - name: %s\n    type: socks5\n    server: 127.0.0.1\n    port: 2\n"

func blockedSubscriptionServer(t *testing.T, firstStatus, secondStatus int) (*httptest.Server, <-chan struct{}, func()) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	var requests atomic.Int32
	unblock := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(firstStatus)
			fmt.Fprintf(w, transactionSubBody, "older")
		} else {
			w.WriteHeader(secondStatus)
			fmt.Fprintf(w, transactionSubBody, "newer")
		}
	}))
	t.Cleanup(func() { unblock(); srv.Close() })
	return srv, entered, unblock
}

func refreshInBackground(t *testing.T, a *App, entered <-chan struct{}) <-chan error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { _, err := a.RefreshSubscription(ctx, "sub"); done <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("refresh did not reach local subscription server")
	}
	return done
}

func awaitRefresh(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("refresh did not finish")
		return nil
	}
}

func TestSubscriptionRefreshCannotOutliveDeletion(t *testing.T) {
	for _, alsoNodes := range []bool{false, true} {
		t.Run(fmt.Sprintf("alsoNodes=%t", alsoNodes), func(t *testing.T) {
			srv, entered, release := blockedSubscriptionServer(t, 200, 200)
			a := newSubTestApp(t, []config.Subscription{{ID: "sub", Name: "sub", URL: srv.URL}})
			a.mu.Lock()
			a.cfg.Nodes = []config.Node{{ID: "old", Name: "old", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, SubID: "sub", NameFromSub: "old", SubOrder: 2, SubMissing: true}}
			a.mu.Unlock()
			done := refreshInBackground(t, a, entered)
			if err := a.DeleteSubscription("sub", alsoNodes); err != nil {
				t.Fatal(err)
			}
			before, disk := a.NodeConfigs(), configBytesForTest(t, a)
			release()
			if err := awaitRefresh(t, done); err == nil {
				t.Fatal("late refresh accepted")
			}
			if !reflect.DeepEqual(before, a.NodeConfigs()) || !bytes.Equal(disk, configBytesForTest(t, a)) {
				t.Fatal("late refresh changed deletion result")
			}
			if len(a.Subscriptions()) != 0 {
				t.Fatal("subscription resurrected")
			}
			if !alsoNodes {
				n := nodeByID(t, a, "old")
				if n.SubID != "" || n.SubOrder != 0 || n.NameFromSub != "" || n.SubMissing {
					t.Fatal("retained node still has subscription ownership")
				}
			} else if a.CountNodes() != 0 {
				t.Fatal("subscription nodes were not deleted")
			}
		})
	}
}

func TestSubscriptionRefreshRejectsReorderedResults(t *testing.T) {
	for _, statuses := range [][2]int{{200, 200}, {500, 200}, {200, 500}, {500, 500}} {
		t.Run(fmt.Sprint(statuses), func(t *testing.T) {
			srv, entered, release := blockedSubscriptionServer(t, statuses[0], statuses[1])
			a := newSubTestApp(t, []config.Subscription{{ID: "sub", Name: "sub", URL: srv.URL}})
			done := refreshInBackground(t, a, entered)
			_, err := a.RefreshSubscription(context.Background(), "sub")
			if (err == nil) != (statuses[1] == 200) {
				t.Fatalf("newer result: %v", err)
			}
			before, disk := a.NodeConfigs(), configBytesForTest(t, a)
			release()
			if err := awaitRefresh(t, done); err == nil {
				t.Fatal("older response overwrote newer result")
			}
			if !reflect.DeepEqual(before, a.NodeConfigs()) || !bytes.Equal(disk, configBytesForTest(t, a)) {
				t.Fatal("older result or error changed config")
			}
			if statuses[1] == 200 && (len(before) != 1 || before[0].Name != "newer") {
				t.Fatal("newest nodes not retained")
			}
		})
	}
}

func TestSubscriptionRefreshChecksEffectiveSource(t *testing.T) {
	for _, change := range []string{"name", "ua", "proxy", "disabled", "default-ua", "url", "ua-roundtrip"} {
		t.Run(change, func(t *testing.T) {
			srv, entered, release := blockedSubscriptionServer(t, 200, 200)
			a := newSubTestApp(t, []config.Subscription{{ID: "sub", Name: "sub", URL: srv.URL}})
			done := refreshInBackground(t, a, entered)
			sub := a.Subscriptions()[0].Subscription
			switch change {
			case "name":
				sub.Name = "renamed"
			case "ua", "ua-roundtrip":
				sub.UserAgent = "changed-agent"
			case "proxy":
				sub.ViaProxy = true
			case "disabled":
				sub.Disabled = true
			case "default-ua":
				s := a.Settings()
				s.SubscriptionUserAgent = "new-default-agent"
				if err := a.SetSettings(s); err != nil {
					t.Fatal(err)
				}
			case "url":
				a.mu.Lock()
				a.cfg.Subscriptions[0].URL = srv.URL + "/new-source"
				a.mu.Unlock()
				if err := a.Save(); err != nil {
					t.Fatal(err)
				}
			}
			if change != "url" && change != "default-ua" {
				if _, err := a.SaveSubscriptionMeta(sub); err != nil {
					t.Fatal(err)
				}
				if change == "ua-roundtrip" {
					sub.UserAgent = ""
					if _, err := a.SaveSubscriptionMeta(sub); err != nil {
						t.Fatal(err)
					}
				}
			}
			before, disk := a.NodeConfigs(), configBytesForTest(t, a)
			release()
			err := awaitRefresh(t, done)
			if change == "name" {
				if err != nil || a.CountNodes() != 1 || a.Subscriptions()[0].Subscription.Name != "renamed" {
					t.Fatalf("cosmetic rename should not invalidate fetch: %v", err)
				}
			} else {
				if err == nil || !reflect.DeepEqual(before, a.NodeConfigs()) || !bytes.Equal(disk, configBytesForTest(t, a)) {
					t.Fatalf("source change accepted or had side effects: %v", err)
				}
			}
		})
	}
}

func TestNodeDeletionAndSubscriptionWritesRollbackOnDiskFailure(t *testing.T) {
	for _, operation := range []string{"delete", "delete-sub", "keep-sub-nodes", "clear-missing", "meta", "refresh"} {
		t.Run(operation, func(t *testing.T) {
			srv := subServer(t, fmt.Sprintf(transactionSubBody, "incoming"))
			a := newSubTestApp(t, []config.Subscription{{ID: "sub", Name: "sub", URL: srv.URL}})
			a.mu.Lock()
			a.cfg.Nodes = []config.Node{{ID: "n", Name: "n", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, SubID: "sub", SubMissing: true, ListenPort: freeBase(t, 28500, 1)}}
			a.mu.Unlock()
			if err := a.Activate([]string{"n"}); err != nil {
				t.Fatal(err)
			}
			before, disk, listener := a.NodeConfigs(), configBytesForTest(t, a), a.serverOf("n")
			subs := a.Subscriptions()
			path := a.cfgPath
			a.mu.Lock()
			a.cfgPath = t.TempDir()
			a.mu.Unlock()
			var err error
			switch operation {
			case "delete":
				err = a.DeleteNodes([]string{"n"})
			case "delete-sub":
				err = a.DeleteSubscription("sub", true)
			case "keep-sub-nodes":
				err = a.DeleteSubscription("sub", false)
			case "clear-missing":
				_, err = a.ClearMissingNodes("sub")
			case "meta":
				s := subs[0].Subscription
				s.Name = "changed"
				_, err = a.SaveSubscriptionMeta(s)
			case "refresh":
				_, err = a.RefreshSubscription(context.Background(), "sub")
			}
			a.mu.Lock()
			a.cfgPath = path
			a.mu.Unlock()
			if err == nil {
				t.Fatal("disk failure not reported")
			}
			if !reflect.DeepEqual(before, a.NodeConfigs()) || !reflect.DeepEqual(subs, a.Subscriptions()) || !bytes.Equal(disk, configBytesForTest(t, a)) || listener != a.serverOf("n") || !listener.Running() {
				t.Fatal("failed commit changed config or running listener")
			}
		})
	}
}

func TestSubscriptionRefreshCancellationDoesNotPersistFailure(t *testing.T) {
	srv, entered, release := blockedSubscriptionServer(t, 200, 200)
	a := newSubTestApp(t, []config.Subscription{{ID: "sub", Name: "sub", URL: srv.URL}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := a.RefreshSubscription(ctx, "sub"); done <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("request not received")
	}
	disk := configBytesForTest(t, a)
	cancel()
	release()
	if err := awaitRefresh(t, done); err == nil || !strings.Contains(err.Error(), "canceled") {
		t.Fatalf("canceled refresh: %v", err)
	}
	if !bytes.Equal(disk, configBytesForTest(t, a)) || a.CountNodes() != 0 {
		t.Fatal("canceled fetch wrote config")
	}
}
