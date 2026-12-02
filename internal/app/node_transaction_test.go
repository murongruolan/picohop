package app

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

func editForTest(t *testing.T, a *App, id string) NodeEdit {
	t.Helper()
	edit, err := a.GetNodeForEdit(id)
	if err != nil {
		t.Fatal(err)
	}
	return edit
}

func configBytesForTest(t *testing.T, a *App) []byte {
	t.Helper()
	data, err := os.ReadFile(a.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestNodeEditRejectsStaleConfigurationBeforeAnySideEffect(t *testing.T) {
	for _, mutation := range []string{"edit", "batch", "move", "refresh", "delete-subscription"} {
		t.Run(mutation, func(t *testing.T) {
			srv := subServer(t, "proxies:\n  - name: provider\n    type: socks5\n    server: 127.0.0.1\n    port: 1")
			n := config.Node{ID: "source", Name: "original", NameFromSub: "original", SubID: "sub", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, ListenPort: freeBase(t, 28100, 1)}
			a := newTestApp(t, []config.Node{n, {ID: "other", Name: "other", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 2}}, config.Front{})
			a.mu.Lock()
			a.cfg.Subscriptions = []config.Subscription{{ID: "sub", Name: "sub", URL: srv.URL}, {ID: "target", Name: "target"}}
			a.mu.Unlock()
			if err := a.Activate([]string{n.ID}); err != nil {
				t.Fatal(err)
			}
			stale := editForTest(t, a, n.ID)
			var err error
			switch mutation {
			case "edit":
				current := editForTest(t, a, n.ID)
				current.Remark = "new remark"
				_, err = a.UpdateNodeForEdit(current)
			case "batch":
				_, err = a.UpdateNodesBatch([]string{n.ID, "other"}, map[string]json.RawMessage{"remark": json.RawMessage(`"new batch remark"`)})
			case "move":
				err = a.MoveNodes([]string{n.ID}, "target", "")
			case "refresh":
				_, err = a.RefreshSubscription(context.Background(), "sub")
			case "delete-subscription":
				err = a.DeleteSubscription("sub", false)
			}
			if err != nil {
				t.Fatal(err)
			}
			before, disk, listener := a.NodeConfigs(), configBytesForTest(t, a), a.serverOf(n.ID)
			target := ""
			stale.ListenPort, stale.TargetGroup, stale.ConfirmUnassign = 0, &target, true
			if _, err := a.UpdateNodeForEdit(stale); err == nil || !strings.Contains(err.Error(), "已变化") {
				t.Fatalf("stale save: %v", err)
			}
			if !reflect.DeepEqual(before, a.NodeConfigs()) || !bytes.Equal(disk, configBytesForTest(t, a)) || listener != a.serverOf(n.ID) || !listener.Running() {
				t.Fatal("a stale unassign/extract changed config or stopped a listener")
			}
		})
	}
}

func TestNodeEditTransportAndRuntimeChanges(t *testing.T) {
	a := newTestApp(t, []config.Node{{ID: "n", Name: "node", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1}}, config.Front{})
	edit := editForTest(t, a, "n")
	data, err := json.Marshal(edit)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["id"] != "n" || wire["editToken"] == "" || wire["Node"] != nil {
		t.Fatalf("non-flat editor DTO: %s", data)
	}
	var transported NodeEdit
	if err := json.Unmarshal(data, &transported); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a.mu.Lock()
	n := &a.cfg.Nodes[0]
	n.Active, n.UpBytes, n.DownBytes, n.LastUsed = true, 123, 456, now
	n.RealMs, n.SpeedMBps, n.LatencyAt, n.SpeedAt = 42, 3.5, now, now
	n.TestFailed, n.TestedAt, n.TestedAddr = true, now, n.TestKey()
	a.mu.Unlock()
	transported.Remark = "safe remark"
	transported.ListenPort = 20001
	if _, err := a.UpdateNodeForEdit(transported); err != nil {
		t.Fatal(err)
	}
	got := nodeByID(t, a, "n")
	if !got.Active || got.UpBytes != 123 || got.DownBytes != 456 || got.RealMs != 42 || got.SpeedMBps != 3.5 || !got.TestFailed || !got.LastUsed.Equal(now) || !got.TestedAt.Equal(now) {
		t.Fatalf("runtime state overwritten: %+v", got)
	}
	disk := configBytesForTest(t, a)
	for _, key := range []string{"editToken", "targetGroup", "confirmUnassign"} {
		if bytes.Contains(disk, []byte(key)) {
			t.Fatalf("editor metadata persisted: %s", key)
		}
	}
	if _, err := a.UpdateNodeForEdit(NodeEdit{Node: got}); err == nil {
		t.Fatal("missing edit token accepted")
	}
}

func TestNodeEditUnassignIsConfirmedAndAtomic(t *testing.T) {
	base := freeBase(t, 28300, 2)
	a := newTestApp(t, []config.Node{
		{ID: "a", Name: "front", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, ListenPort: base},
		{ID: "b", Name: "dependent", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, ListenPort: base + 1, Front: "a"},
	}, config.Front{})
	if err := a.Activate([]string{"b"}); err != nil {
		t.Fatal(err)
	}
	front, dependent := a.serverOf("a"), a.serverOf("b")
	edit := editForTest(t, a, "a")
	edit.ListenPort = 0
	before, disk := a.NodeConfigs(), configBytesForTest(t, a)
	assertUnchanged := func() {
		t.Helper()
		if !reflect.DeepEqual(before, a.NodeConfigs()) || !bytes.Equal(disk, configBytesForTest(t, a)) || !front.Running() || !dependent.Running() {
			t.Fatal("rejected transaction modified config or running chain")
		}
	}
	if _, err := a.UpdateNodeForEdit(edit); err == nil {
		t.Fatal("running unassign without confirmation accepted")
	}
	assertUnchanged()
	edit.ConfirmUnassign = true
	missing := "deleted-group"
	edit.TargetGroup = &missing
	if _, err := a.UpdateNodeForEdit(edit); err == nil {
		t.Fatal("deleted target group accepted")
	}
	assertUnchanged()
	edit.TargetGroup = nil
	path := a.cfgPath
	a.mu.Lock()
	a.cfgPath = t.TempDir() // A directory cannot be atomically replaced by config.json.
	a.mu.Unlock()
	_, err := a.UpdateNodeForEdit(edit)
	a.mu.Lock()
	a.cfgPath = path
	a.mu.Unlock()
	if err == nil {
		t.Fatal("disk failure not reported")
	}
	assertUnchanged()
	if _, err := a.UpdateNodeForEdit(edit); err != nil {
		t.Fatal(err)
	}
	if front.Running() || dependent.Running() {
		t.Fatal("confirmed unassign left chain running")
	}
	if nodeByID(t, a, "a").ListenPort != 0 || nodeByID(t, a, "a").Active || nodeByID(t, a, "b").Active {
		t.Fatal("unassign state not committed")
	}
}

func TestNodeNetworkChangesStillRestartOnlyTheEditedListener(t *testing.T) {
	base := freeBase(t, 28700, 2)
	a := newTestApp(t, []config.Node{
		{ID: "edited", Name: "edited", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, ListenPort: base},
		{ID: "other", Name: "other", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 2, ListenPort: base + 1},
	}, config.Front{})
	if err := a.Activate([]string{"edited", "other"}); err != nil {
		t.Fatal(err)
	}
	other := a.serverOf("other")
	for _, field := range []string{"server", "port", "password", "listenAuth"} {
		before := a.serverOf("edited")
		edit := editForTest(t, a, "edited")
		switch field {
		case "server":
			edit.Server = "localhost"
		case "port":
			edit.Port = 3
		case "password":
			edit.Password = "synthetic-password"
		case "listenAuth":
			edit.ListenUsername, edit.ListenPassword = "local-user", "local-password"
		}
		if _, err := a.UpdateNodeForEdit(edit); err != nil {
			t.Fatal(err)
		}
		current := a.serverOf("edited")
		if current == nil || current == before || !current.Running() || before.Running() || a.serverOf("other") != other || !other.Running() {
			t.Fatalf("%s restart scope incorrect", field)
		}
	}
}

func TestNodeCloneIsIndependentAndRetainsGroup(t *testing.T) {
	srv := subServer(t, subYAML)
	a := newSubTestApp(t, nil)
	if _, err := a.ImportSubscription(context.Background(), ImportSubscriptionRequest{URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	src := a.NodeConfigs()[0]
	a.mu.Lock()
	n := &a.cfg.Nodes[0]
	n.TLS.ALPN = []string{"h3"}
	n.TestFailed, n.TestedAt, n.TestedAddr = true, time.Now(), n.TestKey()
	n.LatencyFailed, n.SpeedFailed, n.LatencyAt, n.SpeedAt = true, true, time.Now(), time.Now()
	n.RealMs, n.SpeedMBps, n.UpBytes, n.LastUsed = 100, 5, 1000, time.Now()
	a.mu.Unlock()
	dup, err := a.CloneNode(src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID == src.ID || dup.SubID != "" || dup.Group != src.SubID || dup.SubOrder != 0 || dup.SubMissing || dup.NameFromSub != "" || dup.Active || dup.TestFailed || !dup.TestedAt.IsZero() || dup.TestedAddr != "" || dup.LatencyFailed || dup.SpeedFailed || !dup.LatencyAt.IsZero() || !dup.SpeedAt.IsZero() || dup.RealMs != 0 || dup.SpeedMBps != 0 || dup.UpBytes != 0 || !dup.LastUsed.IsZero() {
		t.Fatalf("clone inherited lifecycle or ownership: %+v", dup)
	}
	dup.TLS.ALPN[0] = "edited"
	for _, id := range []string{src.ID, dup.ID} {
		stored := nodeByID(t, a, id)
		if stored.TLS.ALPN[0] != "h3" {
			t.Fatal("clone returned shared nested config")
		}
		stored.TLS.ALPN[0] = "snapshot"
		again := nodeByID(t, a, id)
		if again.TLS.ALPN[0] != "h3" {
			t.Fatal("GetNode returned shared config")
		}
	}
	if _, err := a.RefreshSubscription(context.Background(), src.SubID); err != nil {
		t.Fatal(err)
	}
	if count, err := a.ClearMissingNodes(src.SubID); err != nil || count != 0 {
		t.Fatalf("refresh/cleanup: %d, %v", count, err)
	}
	if nodeByID(t, a, src.ID).SubMissing {
		t.Fatal("source incorrectly retired")
	}
	if err := a.DeleteSubscription(src.SubID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.GetNode(src.ID); ok {
		t.Fatal("subscription source not removed")
	}
	if got := nodeByID(t, a, dup.ID); got.SubID != "" || got.Group != "" {
		t.Fatal("independent clone lost or left in deleted group")
	}
}

func TestNodeSnapshotsDeepCopyWireGuard(t *testing.T) {
	a := newTestApp(t, []config.Node{{ID: "wg", Name: "wg", Protocol: config.ProtocolWireGuard, Server: "127.0.0.1", Port: 1, WireGuard: &config.WireGuardConfig{DNSServers: []string{"127.0.0.1"}}}}, config.Front{})
	dup, err := a.CloneNode("wg")
	if err != nil {
		t.Fatal(err)
	}
	dup.WireGuard.DNSServers[0] = "changed"
	snapshot := nodeByID(t, a, "wg")
	snapshot.WireGuard.DNSServers[0] = "changed"
	all := a.NodeConfigs()
	all[0].WireGuard.DNSServers[0] = "changed"
	for _, id := range []string{"wg", dup.ID} {
		if nodeByID(t, a, id).WireGuard.DNSServers[0] != "127.0.0.1" {
			t.Fatal("nested WireGuard state shared across snapshot or clone")
		}
	}
}

func TestNodeAmbiguousIDsRejectWholeOperations(t *testing.T) {
	for _, op := range []string{"get", "clone", "move", "delete", "batch-get", "batch-save", "activate", "dependency", "deactivate", "unassign", "stats", "test", "test-write", "delete-sub", "clear-missing"} {
		t.Run(op, func(t *testing.T) {
			a := newTestApp(t, []config.Node{
				{ID: "duplicate", Name: "first", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, SubID: "sub", SubMissing: true},
				{ID: "safe", Name: "safe", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 2},
				{ID: "duplicate", Name: "last", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 3},
				{ID: "dependent", Name: "dependent", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 4, Front: "duplicate"},
			}, config.Front{})
			a.mu.Lock()
			a.cfg.Subscriptions = []config.Subscription{{ID: "sub", Name: "sub"}}
			a.mu.Unlock()
			if err := a.Save(); err != nil {
				t.Fatal(err)
			}
			before, disk := a.NodeConfigs(), configBytesForTest(t, a)
			var err error
			switch op {
			case "get":
				_, err = a.GetNodeForEdit("duplicate")
			case "clone":
				_, err = a.CloneNode("duplicate")
			case "move":
				err = a.MoveNodes([]string{"safe", "duplicate"}, "", "")
			case "delete":
				err = a.DeleteNodes([]string{"safe", "duplicate"})
			case "batch-get":
				_, err = a.GetBatchNodeEdit([]string{"safe", "duplicate"})
			case "batch-save":
				_, err = a.UpdateNodesBatch([]string{"safe", "duplicate"}, map[string]json.RawMessage{"remark": json.RawMessage(`"change"`)})
			case "activate":
				err = a.Activate([]string{"safe", "duplicate"})
			case "dependency":
				_, err = a.PlanActivation([]string{"dependent"})
			case "deactivate":
				err = a.Deactivate([]string{"safe", "duplicate"})
			case "unassign":
				_, err = a.UnassignNodePorts([]string{"safe", "duplicate"})
			case "stats":
				err = a.ResetTodayStats([]string{"safe", "duplicate"})
			case "test":
				err = a.TestNodes([]string{"safe", "duplicate"}, TestTCP)
			case "test-write":
				a.updateTest("duplicate", TestTCP, true, measured{})
				err = ambiguousNodeID() // Background result writes have no error return.
			case "delete-sub":
				err = a.DeleteSubscription("sub", true)
			case "clear-missing":
				_, err = a.ClearMissingNodes("sub")
			}
			if err == nil {
				t.Fatal("ambiguous operation accepted")
			}
			if !reflect.DeepEqual(before, a.NodeConfigs()) || !bytes.Equal(disk, configBytesForTest(t, a)) || a.Testing() {
				t.Fatal("rejected operation changed nodes, disk, or test state")
			}
			// Unrelated broken IDs must not disable a known-good node.
			edit := editForTest(t, a, "safe")
			edit.Remark = "safe edit"
			if _, err := a.UpdateNodeForEdit(edit); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNodeAmbiguityRefusalKeepsExistingListener(t *testing.T) {
	base := freeBase(t, 28900, 1)
	a := newTestApp(t, []config.Node{{ID: "duplicate", Name: "original", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1, ListenPort: base}}, config.Front{})
	if err := a.Activate([]string{"duplicate"}); err != nil {
		t.Fatal(err)
	}
	edit := editForTest(t, a, "duplicate")
	listener := a.serverOf("duplicate")
	a.mu.Lock()
	second := a.cfg.Nodes[0]
	second.Name, second.ListenPort, second.Active = "historical duplicate", 0, false
	a.cfg.Nodes = append(a.cfg.Nodes, second)
	a.mu.Unlock()
	if err := a.Save(); err != nil {
		t.Fatal(err)
	}
	before, disk := a.NodeConfigs(), configBytesForTest(t, a)
	for _, run := range []func() error{
		func() error { return a.DeleteNodes([]string{"duplicate"}) },
		func() error { return a.Deactivate([]string{"duplicate"}) },
		func() error { _, err := a.UnassignNodePorts([]string{"duplicate"}); return err },
		func() error { _, err := a.UpdateNodeForEdit(edit); return err },
		func() error { _, err := a.CloneNode("duplicate"); return err },
		func() error { _, _, err := a.EnsureGlobalNodePort("duplicate"); return err },
	} {
		if err := run(); err == nil {
			t.Fatal("ambiguous operation accepted")
		}
		if !reflect.DeepEqual(before, a.NodeConfigs()) || !bytes.Equal(disk, configBytesForTest(t, a)) || a.serverOf("duplicate") != listener || !listener.Running() {
			t.Fatal("refused ambiguous operation disrupted original listener")
		}
	}
}

func TestNodeAmbiguousFrontCannotBeSelected(t *testing.T) {
	a := newTestApp(t, []config.Node{
		{ID: "a", Name: "a", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 1},
		{ID: "b", Name: "b", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 2},
		{ID: "duplicate", Name: "front one", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 3, ListenPort: 30001},
		{ID: "duplicate", Name: "front two", Protocol: config.ProtocolSOCKS5, Server: "127.0.0.1", Port: 4, ListenPort: 30002},
	}, config.Front{})
	disk := configBytesForTest(t, a)
	edit := editForTest(t, a, "a")
	edit.Front = "duplicate"
	if _, err := a.UpdateNodeForEdit(edit); err == nil {
		t.Fatal("editor accepted ambiguous front")
	}
	fields := batchTestFields(t, a, "a", "b")
	for _, option := range fields["front"].Options {
		if option.Value == "duplicate" {
			t.Fatal("batch editor offered ambiguous front")
		}
	}
	if _, err := a.UpdateNodesBatch([]string{"a", "b"}, map[string]json.RawMessage{"front": json.RawMessage(`"duplicate"`)}); err == nil {
		t.Fatal("batch save accepted ambiguous front")
	}
	if !bytes.Equal(disk, configBytesForTest(t, a)) {
		t.Fatal("rejected front change wrote config")
	}
	a.mu.Lock()
	a.cfg.Settings.GlobalNodeID, a.cfg.Settings.GlobalNodePort = "duplicate", 30003
	spec := a.globalPortSpecLocked()
	a.mu.Unlock()
	if spec.LookupOK {
		t.Fatal("global port resolved ambiguous ID")
	}
}
