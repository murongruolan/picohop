package app

import (
	"encoding/base64"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/share"
	"github.com/murongruolan/picohop/internal/subscribe"
)

// Synthetic equivalent of shared relay/account links with different SNI/WS routes.
const routeLinkA = "vless://11111111-2222-3333-4444-555555555555@relay.example:443?encryption=none&security=tls&sni=route-a.example&fp=safari&insecure=0&allowInsecure=0&type=ws&host=route-a.example&path=%2F#route-a"
const routeLinkB = "vless://11111111-2222-3333-4444-555555555555@relay.example:443?fp=safari&host=route-b.example&path=%2F&security=tls&sni=route-b.example&type=ws#route-b"

func TestRouteLinkDefaultsHaveSameIdentity(t *testing.T) {
	a, err := share.Decode(routeLinkA)
	if err != nil {
		t.Fatal(err)
	}
	b, err := share.Decode(strings.ReplaceAll(routeLinkB, "route-b", "route-a"))
	if err != nil {
		t.Fatal(err)
	}
	if a.IdentityKey() != b.IdentityKey() {
		t.Fatal("query order or explicit encryption/insecure defaults changed identity")
	}
}

func TestAddNodeSharedRelayRoutes(t *testing.T) {
	for _, autoPort := range []bool{false, true} {
		name := "explicit port"
		if autoPort {
			name = "automatic port"
		}
		t.Run(name, func(t *testing.T) {
			base := freeBase(t, 26100, 3)
			a := newTestApp(t, nil, config.Front{Type: config.FrontTypeDirect})
			for i, link := range []string{routeLinkA, routeLinkB} {
				n, err := share.Decode(link)
				if err != nil {
					t.Fatal(err)
				}
				if !autoPort {
					n.ListenPort = base + i
				}
				if _, err := a.AddNode(n); err != nil {
					t.Fatalf("distinct route %d was rejected: %v", i, err)
				}
			}
			before := a.NodeConfigs()
			dup, err := share.Decode(routeLinkB + "-renamed")
			if err != nil {
				t.Fatal(err)
			}
			dup.ListenPort = base + 2
			if _, err := a.AddNode(dup); err == nil {
				t.Fatal("a true duplicate with a different name/port was accepted")
			}
			if !reflect.DeepEqual(before, a.NodeConfigs()) {
				t.Fatal("rejecting a duplicate changed stored nodes")
			}
			persisted, err := config.Load(a.cfgPath)
			if err != nil || len(persisted.Nodes) != 2 || persisted.Nodes[0].ID == persisted.Nodes[1].ID {
				t.Fatalf("routes were not persisted independently: %v", err)
			}
		})
	}
}

func TestAddNodeConcurrentDuplicateRoutes(t *testing.T) {
	a := newTestApp(t, nil, config.Front{Type: config.FrontTypeDirect})
	n, err := share.Decode(routeLinkA)
	if err != nil {
		t.Fatal(err)
	}
	const count = 12
	start := make(chan struct{})
	results := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := a.AddNode(n)
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	succeeded := 0
	for err := range results {
		if err == nil {
			succeeded++
		} else if !strings.Contains(err.Error(), "已存在相同节点") {
			t.Fatalf("unexpected import error: %v", err)
		}
	}
	if succeeded != 1 || a.CountNodes() != 1 {
		t.Fatalf("concurrent duplicate imports created %d records, %d successful requests", a.CountNodes(), succeeded)
	}
}

func TestAddNodeRechecksRouteAfterPortProbe(t *testing.T) {
	base := freeBase(t, 26200, 3)
	a := newTestApp(t, nil, config.Front{Type: config.FrontTypeDirect})
	a.mu.Lock()
	a.cfg.Settings.PortStart = base
	a.mu.Unlock()
	n, err := share.Decode(routeLinkA)
	if err != nil {
		t.Fatal(err)
	}
	probing, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finished := make(chan error, 1)
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	portProbe = func(_ string, _ int) bool {
		close(probing)
		<-release
		return false
	}
	defer func() { portProbe = nil }()
	go func() {
		defer close(done)
		_, err := a.AddNode(n)
		finished <- err
	}()
	defer func() {
		unblock()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("blocked import did not finish")
		}
	}()
	select {
	case <-probing:
	case <-time.After(5 * time.Second):
		t.Fatal("import did not reach port probing")
	}
	n.ListenPort = base + 1
	if _, err := a.AddNode(n); err != nil {
		t.Fatal(err)
	}
	unblock()
	select {
	case err := <-finished:
		if err == nil || !strings.Contains(err.Error(), "已存在相同节点") {
			t.Fatalf("late duplicate was not rejected: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late import did not return")
	}
	if a.CountNodes() != 1 {
		t.Fatal("late duplicate modified node storage")
	}
}

func TestSubscriptionSharedRelayRoutes(t *testing.T) {
	links := routeLinkA + "\n" + routeLinkB + "\n" + routeLinkA + "-duplicate"
	yaml := `proxies:
  - {name: route-a, type: vless, server: relay.example, port: 443, uuid: 11111111-2222-3333-4444-555555555555, tls: true, servername: route-a.example, client-fingerprint: safari, network: ws, ws-opts: {path: /, headers: {Host: route-a.example}}}
  - {name: route-b, type: vless, server: relay.example, port: 443, uuid: 11111111-2222-3333-4444-555555555555, tls: true, servername: route-b.example, client-fingerprint: safari, network: ws, ws-opts: {path: /, headers: {Host: route-b.example}}}
  - {name: duplicate, type: vless, server: relay.example, port: 443, uuid: 11111111-2222-3333-4444-555555555555, tls: true, servername: route-a.example, client-fingerprint: safari, network: ws, ws-opts: {path: /, headers: {Host: route-a.example}}}
`
	for name, body := range map[string]string{"links": links, "base64": base64.StdEncoding.EncodeToString([]byte(links)), "yaml": yaml} {
		t.Run(name, func(t *testing.T) {
			parsed, err := subscribe.Parse([]byte(body))
			if err != nil {
				t.Fatal(err)
			}
			if len(parsed.Nodes) != 2 || parsed.Sketch.Duplicated != 1 {
				t.Fatalf("distinct routes were lost: usable=%d duplicates=%d", len(parsed.Nodes), parsed.Sketch.Duplicated)
			}
			cfg := config.Default()
			st := mergeSubNodes(cfg, "sub", parsed.Nodes)
			if st.Added != 2 || st.Updated != 0 {
				t.Fatalf("distinct routes were collapsed during merge: %+v", st)
			}
			cfg.Nodes[0].ListenPort, cfg.Nodes[0].Remark = 26001, "local-a"
			cfg.Nodes[1].ListenPort, cfg.Nodes[1].Remark = 26002, "local-b"
			before := append([]config.Node(nil), cfg.Nodes...)
			st = mergeSubNodes(cfg, "sub", []config.Node{parsed.Nodes[1], parsed.Nodes[0]})
			if st.Added != 0 || st.Updated != 2 || st.Missing != 0 || len(cfg.Nodes) != 2 {
				t.Fatalf("reordered refresh changed route identity: %+v", st)
			}
			for i, n := range cfg.Nodes {
				if n.ID != before[i].ID || n.Remark != before[i].Remark || n.ListenPort != before[i].ListenPort || n.TLS.ServerName != before[i].TLS.ServerName {
					t.Fatal("refresh crossed route-local state")
				}
			}
			manual := parsed.Nodes[0]
			manual.ID = "manual"
			cfg = config.Default()
			cfg.Nodes = []config.Node{manual}
			st = mergeSubNodes(cfg, "sub", parsed.Nodes)
			if st.Conflicts != 1 || st.Added != 1 || len(cfg.Nodes) != 2 || cfg.Nodes[1].TLS.ServerName != "route-b.example" {
				t.Fatalf("a manual route blocked a different subscription route: %+v", st)
			}
		})
	}
}

func TestMergeSubNodesSharedAccountExpansionAndAmbiguity(t *testing.T) {
	a, err := share.Decode(routeLinkA)
	if err != nil {
		t.Fatal(err)
	}
	b, err := share.Decode(routeLinkB)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	mergeSubNodes(cfg, "sub", []config.Node{a})
	cfg.Nodes[0].Remark = "keep-a"
	originalID := cfg.Nodes[0].ID
	st := mergeSubNodes(cfg, "sub", []config.Node{b, a})
	if st.Added != 1 || st.Updated != 1 || st.Missing != 0 || len(cfg.Nodes) != 2 || cfg.Nodes[0].ID != originalID || cfg.Nodes[0].TLS.ServerName != "route-a.example" {
		t.Fatalf("new route consumed the existing route: %+v", st)
	}
	c := b
	c.TLS.ServerName, c.Transport.Host = "route-c.example", "route-c.example"
	st = mergeSubNodes(cfg, "sub", []config.Node{c})
	if st.Added != 1 || st.Updated != 0 || st.Missing != 2 || len(cfg.Nodes) != 3 || cfg.Nodes[0].Remark != "keep-a" {
		t.Fatalf("ambiguous account fallback reassigned local state: %+v", st)
	}
}
