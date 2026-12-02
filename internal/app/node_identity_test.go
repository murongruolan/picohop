package app

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

func TestAddNodeCreatesIndependentIdentity(t *testing.T) {
	for _, autoPort := range []bool{false, true} {
		t.Run(fmt.Sprintf("autoPort=%t", autoPort), func(t *testing.T) {
			base := freeBase(t, 25300, 2)
			a := newTestApp(t, []config.Node{{
				ID: "existing", Name: "existing HY2", Protocol: config.ProtocolHysteria2,
				Server: "127.0.0.1", Port: 1, Password: "synthetic", ListenPort: base,
				CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			}}, config.Front{Type: config.FrontTypeDirect})
			before := a.NodeConfigs()[0]
			input := before
			input.Name, input.Protocol, input.Port = "new SOCKS5", config.ProtocolSOCKS5, 2
			input.ListenPort = base + 1
			if autoPort {
				input.ListenPort = 0
			}
			input.Active = true
			input.LastUsed, input.LatencyAt, input.SpeedAt, input.TestedAt = before.CreatedAt, before.CreatedAt, before.CreatedAt, before.CreatedAt
			input.LatencyKind, input.LatencyMs, input.RealMs, input.SpeedMBps = TestReal, 12, 23, 4.5
			input.LatencyFailed, input.SpeedFailed, input.TestFailed = true, true, true
			input.TestedAddr, input.StatsDay, input.UpBytes, input.DownBytes = "copied", "2025-01-01", 100, 200
			input.SubID, input.SubOrder, input.SubMissing, input.NameFromSub = "copied-sub", 7, true, "copied-name"
			started := time.Now()
			created, err := a.AddNode(input)
			if err != nil {
				t.Fatal(err)
			}
			if created.ID == "" || created.ID == before.ID {
				t.Fatalf("creation reused the source identity: %q", created.ID)
			}
			if created.CreatedAt.Before(started) || created.Active || !created.LastUsed.IsZero() {
				t.Fatal("creation inherited lifecycle state")
			}
			if created.SubID != "" || created.SubOrder != 0 || created.SubMissing || created.NameFromSub != "" {
				t.Fatal("manual creation inherited subscription ownership")
			}
			if created.LatencyKind != "" || created.LatencyMs != 0 || created.RealMs != 0 || created.SpeedMBps != 0 ||
				!created.LatencyAt.IsZero() || !created.SpeedAt.IsZero() || !created.TestedAt.IsZero() ||
				created.LatencyFailed || created.SpeedFailed || created.TestFailed || created.TestedAddr != "" ||
				created.StatsDay != config.Today() || created.UpBytes != 0 || created.DownBytes != 0 {
				t.Fatal("creation inherited runtime/test/traffic state")
			}
			if created.ListenPort == 0 || created.ListenPort == before.ListenPort {
				t.Fatal("creation reused the source local port")
			}
			created.Name = "renamed new node"
			if _, err := a.UpdateNode(created); err != nil {
				t.Fatal(err)
			}
			original, ok := a.GetNode(before.ID)
			if !ok || !reflect.DeepEqual(original, before) {
				t.Fatal("renaming the new node changed the existing node")
			}
			persisted, err := config.Load(a.cfgPath)
			if err != nil {
				t.Fatal(err)
			}
			if len(persisted.Nodes) != 2 || persisted.Nodes[0].ID == persisted.Nodes[1].ID || persisted.Nodes[0].Name != before.Name || persisted.Nodes[1].Name != created.Name {
				t.Fatal("independent identities did not survive persistence")
			}
		})
	}
}

func TestAddNodeConcurrentCallerIDsStayIndependent(t *testing.T) {
	a := newTestApp(t, nil, config.Front{Type: config.FrontTypeDirect})
	const count = 12
	results := make(chan config.Node, count)
	errors := make(chan error, count)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			n, err := a.AddNode(config.Node{ID: "same-client-id", Name: fmt.Sprintf("new-%d", i), Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 29000 + i})
			if err != nil {
				errors <- err
				return
			}
			results <- n
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	close(errors)
	for err := range errors {
		t.Error(err)
	}
	ids, ports := map[string]bool{}, map[int]bool{}
	for n := range results {
		if n.ID == "" || n.ID == "same-client-id" || ids[n.ID] || ports[n.ListenPort] {
			t.Fatal("concurrent creations share a caller identity or local port")
		}
		ids[n.ID], ports[n.ListenPort] = true, true
	}
	if len(ids) != count || a.CountNodes() != count {
		t.Fatalf("created %d/%d independent nodes", len(ids), count)
	}
}

func TestUpdateNodeRejectsAmbiguousIdentity(t *testing.T) {
	a := newTestApp(t, []config.Node{
		{ID: "duplicate", Name: "original", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1},
		{ID: "duplicate", Name: "new", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 2},
	}, config.Front{Type: config.FrontTypeDirect})
	before := a.NodeConfigs()
	data, err := os.ReadFile(a.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	n := before[1]
	n.Name = "must not rename the first match"
	if _, err := a.UpdateNode(n); err == nil || !strings.Contains(err.Error(), "ID") {
		t.Fatalf("ambiguous edit must fail explicitly: %v", err)
	}
	if !reflect.DeepEqual(a.NodeConfigs(), before) {
		t.Fatal("ambiguous edit mutated in-memory configuration")
	}
	after, err := os.ReadFile(a.cfgPath)
	if err != nil || string(after) != string(data) {
		t.Fatal("ambiguous edit changed persisted configuration")
	}
}
