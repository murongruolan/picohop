package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

func batchTestNode(id, protocol string, port int) config.Node {
	return config.Node{
		ID: id, Name: "Node " + id, Protocol: protocol,
		Server: "127.0.0.1", Port: port,
		Password: "test-secret-" + id, UUID: "11111111-2222-3333-4444-555555555555",
		ListenHost: "127.0.0.1", TLS: config.TLSOptions{Enabled: true},
		CreatedAt: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC),
	}
}

func batchTestFields(t *testing.T, a *App, ids ...string) map[string]BatchNodeField {
	t.Helper()
	view, err := a.GetBatchNodeEdit(ids)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]BatchNodeField, len(view.Fields))
	for _, field := range view.Fields {
		out[field.Key] = field
	}
	return out
}

func assertBatchFields(t *testing.T, fields map[string]BatchNodeField, present, absent []string) {
	t.Helper()
	for _, key := range present {
		if _, ok := fields[key]; !ok {
			t.Errorf("missing common field %q", key)
		}
	}
	for _, key := range absent {
		if _, ok := fields[key]; ok {
			t.Errorf("unexpected field %q", key)
		}
	}
}

func readBatchConfig(t *testing.T, filename string) []byte {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBatchNodeEditProtocolIntersection(t *testing.T) {
	h1 := batchTestNode("h1", config.ProtocolHysteria2, 10001)
	h1.Ports, h1.HopInterval, h1.ObfsPassword = "10001-10003", "20", "test-obfs-one"
	h2 := batchTestNode("h2", config.ProtocolHysteria2, 10002)
	h2.Ports, h2.HopInterval, h2.ObfsPassword = "10001-10003", "30", "test-obfs-two"
	h3 := batchTestNode("h3", config.ProtocolHysteria2, 10003)
	v := batchTestNode("v", config.ProtocolVLESS, 10004)
	m := batchTestNode("m", config.ProtocolVMess, 10005)
	r := batchTestNode("r", config.ProtocolVLESS, 10006)
	r.TLS.RealityPublicKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	r.TLS.Fingerprint = "chrome"
	tr := batchTestNode("t", config.ProtocolTrojan, 10007)
	a := newTestApp(t, []config.Node{h1, h2, h3, v, m, r, tr}, config.Front{Type: config.FrontTypeDirect})

	hopping := batchTestFields(t, a, "h1", "h2")
	assertBatchFields(t, hopping,
		[]string{"ports", "hopInterval", "upMbps", "downMbps", "obfs", "pinSHA256", "tls.allowInsecure"},
		[]string{"name", "server", "port", "password", "listenPort", "obfsPassword", "tls.alpn", "tls.fingerprint", "tls.enabled"})
	if f := hopping["ports"]; f.Mixed || f.Value != "10001-10003" {
		t.Fatalf("common port range not initialized: %+v", f)
	}
	if f := hopping["hopInterval"]; !f.Mixed || f.Value != nil {
		t.Fatalf("mixed interval must not suggest either node's value: %+v", f)
	}
	if got := hopping["obfs"].Options; !slices.Equal(got, []BatchNodeOption{{"", "不使用混淆"}, {"salamander", "salamander"}, {"gecko", "gecko"}}) {
		t.Fatalf("expected the entire safe obfuscation option set: %+v", got)
	}
	assertBatchFields(t, batchTestFields(t, a, "h1", "h3"), nil, []string{"obfs"})
	assertBatchFields(t, batchTestFields(t, a, "h1", "v"),
		[]string{"remark", "tls.serverName", "tls.allowInsecure"},
		[]string{"ports", "hopInterval", "obfs", "pinSHA256", "flow", "tls.alpn", "tls.fingerprint"})
	// A common subset of choices is not enough, and equal ALPN choices do not
	// make the V2Ray and Trojan empty-value defaults equivalent.
	assertBatchFields(t, batchTestFields(t, a, "m", "v"),
		[]string{"tls.enabled", "tls.fingerprint", "tls.alpn"}, []string{"transport.network", "security", "flow"})
	assertBatchFields(t, batchTestFields(t, a, "v", "t"),
		[]string{"tls.serverName", "tls.allowInsecure"}, []string{"transport.network", "tls.alpn"})
	assertBatchFields(t, batchTestFields(t, a, "v", "r"),
		[]string{"remark"}, []string{"tls.serverName", "tls.fingerprint", "tls.allowInsecure", "tls.realityPublicKey"})
}

func TestBatchNodeEditAllProtocolPairs(t *testing.T) {
	all := config.Protocols()
	lookup := map[string][]string{
		config.ProtocolSOCKS5:      {},
		config.ProtocolTsubasa:     {},
		config.ProtocolHTTP:        {},
		config.ProtocolShadowsocks: {},
		config.ProtocolWireGuard:   {"wireguard.allowedIPs", "wireguard.persistentKeepalive", "wireguard.mtu"},
		config.ProtocolVMess:       {"transport.network", "tls.enabled", "tls.fingerprint", "tls.alpn", "alterId", "security"},
		config.ProtocolVLESS:       {"transport.network", "tls.enabled", "tls.fingerprint", "tls.alpn", "flow"},
		config.ProtocolTrojan:      {"transport.network", "tls.fingerprint", "tls.alpn"},
		config.ProtocolHysteria2:   {"upMbps", "downMbps", "obfs", "pinSHA256", "ports", "hopInterval"},
	}
	var nodes []config.Node
	for i, p := range all {
		if _, known := lookup[p.Value]; !known {
			t.Fatalf("audit fields for new protocol %q", p.Value)
		}
		for j := range 2 {
			n := batchTestNode(fmt.Sprintf("%s-%d", p.Value, j), p.Value, 12000+i*2+j)
			n.TLS.Enabled = p.TLSDefault
			switch n.Protocol {
			case config.ProtocolHysteria2:
				n.Ports, n.ObfsPassword = "12000-12010", "test-obfs-secret"
			case config.ProtocolShadowsocks:
				n.Method = "aes-128-gcm"
			case config.ProtocolWireGuard:
				n.WireGuard = &config.WireGuardConfig{PrivateKey: "test-wg-secret", AllowedIPs: "0.0.0.0/0"}
			}
			n.ListenUsername, n.ListenPassword = "test-listen-user", "test-listen-secret"
			nodes = append(nodes, n)
		}
	}
	a := newTestApp(t, nodes, config.Front{Type: config.FrontTypeDirect})
	for i, left := range all {
		for _, right := range all[i:] {
			t.Run(left.Value+"/"+right.Value, func(t *testing.T) {
				ids := []string{left.Value + "-0", right.Value + "-1"}
				want := []string{"remark"}
				if left.TLSDefault && right.TLSDefault {
					want = append(want, "tls.serverName", "tls.allowInsecure")
				}
				if left.Value == right.Value {
					if left.Value != config.ProtocolTsubasa {
						want = append(want, "front")
					}
					want = append(want, lookup[left.Value]...)
				} else if (left.Value == config.ProtocolVMess && right.Value == config.ProtocolVLESS) ||
					(left.Value == config.ProtocolVLESS && right.Value == config.ProtocolVMess) {
					want = append(want, "tls.enabled", "tls.fingerprint", "tls.alpn")
				}
				view, err := a.GetBatchNodeEdit(ids)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, field := range view.Fields {
					got = append(got, field.Key)
				}
				slices.Sort(want)
				slices.Sort(got)
				if !slices.Equal(got, want) {
					t.Fatalf("common fields = %v; want %v", got, want)
				}
				data, err := json.Marshal(view)
				if err != nil || bytes.Contains(data, []byte("secret")) || bytes.Contains(data, []byte("11111111-2222")) {
					t.Fatal("batch view serializes excluded credentials")
				}
			})
		}
	}
}

func TestBatchNodeEditProtocolVariants(t *testing.T) {
	v := batchTestNode("", config.ProtocolVLESS, 12000)
	vws, vplain, vhost, vgrpc, vhttp := v, v, v, v, v
	vws.Transport.Network, vplain.Transport.Network, vhost.Transport.Network = "ws", "ws", "ws"
	vplain.TLS.Enabled, vhost.Transport.Host = false, "ws.invalid"
	vgrpc.Transport.Network, vhttp.Transport.Network = "grpc", "http"
	vision, reality := v, v
	vision.Flow = "xtls-rprx-vision"
	reality.TLS.RealityPublicKey = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	reality.TLS.Fingerprint = "chrome"
	realityWS, withUTLS := reality, v
	realityWS.Transport.Network, withUTLS.TLS.Fingerprint = "ws", "chrome"
	xhttp1, xhttp2, xhttp3 := v, v, v
	xhttp1.Transport.Network, xhttp2.Transport.Network, xhttp3.Transport.Network = "xhttp", "xhttp", "xhttp"
	xhttp1.TLS.ALPN, xhttp3.TLS.ALPN = []string{"http/1.1"}, []string{" h3 "}
	xhttp2.TLS.ALPN = []string{"h3", "h2"}
	legacyHTTP := v
	legacyHTTP.Transport.Network = "h2"
	m := batchTestNode("", config.ProtocolVMess, 12000)
	mplain, mhttp := m, m
	mplain.TLS.Enabled, mplain.Transport.Network = false, "ws"
	mhttp.Transport.Network = "http"
	tr := batchTestNode("", config.ProtocolTrojan, 12000)
	tr.Transport.Network = "grpc"
	h := batchTestNode("", config.ProtocolHysteria2, 12000)
	hop, pin := h, h
	hop.Ports = "12000-12010"
	pin.PinSHA256 = strings.Repeat("ab", 32)
	for _, c := range []struct {
		name            string
		a, b            config.Node
		present, absent []string
	}{
		{"tcp/vision", v, vision, []string{"flow", "remark"}, []string{"transport.network", "tls.enabled", "tls.fingerprint", "tls.alpn", "tls.serverName"}},
		{"tcp/reality", v, reality, []string{"remark"}, []string{"flow", "tls.fingerprint", "tls.serverName", "tls.realityPublicKey"}},
		{"same reality", reality, reality, []string{"flow", "tls.fingerprint", "tls.realityPublicKey", "tls.realitySupportMlkem768"}, []string{"tls.allowInsecure", "tls.alpn", "tls.enabled"}},
		{"reality websockets", realityWS, realityWS, []string{"remark"}, []string{"transport.network", "transport.host", "tls.realityPublicKey", "tls.fingerprint"}},
		{"go tls/utls", v, withUTLS, []string{"tls.fingerprint"}, []string{"tls.alpn"}},
		{"websocket/plain", vws, vplain, []string{"tls.enabled"}, []string{"transport.network", "transport.path", "transport.host", "tls.serverName"}},
		{"websocket/host fallback", vws, vhost, []string{"transport.path", "transport.host"}, []string{"tls.serverName"}},
		{"grpc/ws", vgrpc, vws, []string{"transport.network"}, []string{"transport.serviceName", "transport.path", "transport.host", "tls.serverName"}},
		{"grpc adapters", vgrpc, tr, []string{"remark"}, []string{"transport.serviceName", "transport.network", "tls.serverName"}},
		{"mixed plain ws", vplain, mplain, []string{"transport.path"}, []string{"transport.host", "tls.enabled", "transport.network"}},
		{"mixed http path defaults", vhttp, mhttp, []string{"transport.host"}, []string{"transport.path", "transport.network"}},
		{"xhttp h1 h2", xhttp1, xhttp2, []string{"tls.enabled"}, []string{"transport.network", "transport.path", "tls.alpn", "tls.allowInsecure"}},
		{"xhttp h2 h3", xhttp2, xhttp3, []string{"remark"}, []string{"front", "transport.network", "transport.path", "tls.alpn", "tls.fingerprint", "tls.enabled"}},
		{"same xhttp h3", xhttp3, xhttp3, []string{"front", "transport.path", "tls.serverName", "tls.allowInsecure"}, []string{"tls.enabled", "tls.alpn", "tls.fingerprint"}},
		{"legacy h2", legacyHTTP, vhttp, []string{"remark"}, []string{"transport.network", "transport.path", "tls.serverName"}},
		{"hy2 hopping/single", hop, h, []string{"ports", "upMbps"}, []string{"hopInterval"}},
		{"hy2 pinned/unpinned", pin, h, []string{"pinSHA256"}, []string{"tls.allowInsecure", "tls.serverName"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.a.ID, c.a.Name, c.a.Port = "a", "A", 12900
			c.b.ID, c.b.Name, c.b.Port = "b", "B", 12901
			a := newTestApp(t, []config.Node{c.a, c.b}, config.Front{Type: config.FrontTypeDirect})
			fields := batchTestFields(t, a, "a", "b")
			assertBatchFields(t, fields, c.present, c.absent)
			if c.name == "same reality" {
				want := batchOptions("tcp", "grpc", "http", "xhttp")
				if !slices.Equal(fields["transport.network"].Options, want) {
					t.Errorf("Reality offered incompatible networks: %+v", fields["transport.network"].Options)
				}
			}
		})
	}
}

func TestUpdateNodesBatchPersistsOnlyCheckedFields(t *testing.T) {
	h1 := batchTestNode("h1", config.ProtocolHysteria2, 10001)
	h2 := batchTestNode("h2", config.ProtocolHysteria2, 10002)
	other := batchTestNode("other", config.ProtocolHysteria2, 10003)
	h1.Ports, h1.HopInterval, h1.UpMbps = "10001-10003", "15", 20
	h2.Ports, h2.HopInterval, h2.UpMbps = "10004-10006", "20", 30
	h1.Remark, h2.Remark = "keep one", "keep two"
	h1.TLS.ServerName, h2.TLS.ServerName = "one.invalid", "two.invalid"
	h1.TLS.AllowInsecure, h2.TLS.AllowInsecure = true, true
	h1.ListenPort, h2.ListenPort = 19101, 19102
	a := newTestApp(t, []config.Node{h1, h2, other}, config.Front{Type: config.FrontTypeDirect})
	ids := []string{"h1", "h2"}
	batchTestFields(t, a, ids...)

	// Simulate a test result and statistic arriving after the dialog was opened.
	a.mu.Lock()
	a.cfg.Nodes[0].LatencyKind, a.cfg.Nodes[0].LatencyMs, a.cfg.Nodes[0].RealMs = "real", 200, 396
	a.cfg.Nodes[0].SpeedMBps = 3.78
	a.cfg.Nodes[0].TestedAt = time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	a.cfg.Nodes[0].TestedAddr = "127.0.0.1:10001"
	a.cfg.Nodes[0].DownBytes = 8192
	a.cfg.Nodes[1].SpeedFailed = true
	want := slices.Clone(a.cfg.Nodes)
	a.mu.Unlock()
	for i := range 2 {
		want[i].HopInterval = ""
		want[i].UpMbps = 0
		want[i].TLS.AllowInsecure = false
	}
	changes := map[string]json.RawMessage{
		"hopInterval":       json.RawMessage(`""`),
		"upMbps":            json.RawMessage(`0`),
		"tls.allowInsecure": json.RawMessage(`false`),
	}
	if count, err := a.UpdateNodesBatch(ids, changes); err != nil || count != 2 {
		t.Fatalf("save = %d, %v; want 2 updates", count, err)
	}
	for _, n := range want {
		if got, _ := a.GetNode(n.ID); !reflect.DeepEqual(got, n) {
			t.Errorf("node %s changed outside the checked keys", n.ID)
		}
	}
	var saved struct{ Nodes json.RawMessage }
	if err := json.Unmarshal(readBatchConfig(t, a.ConfigPath()), &saved); err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	var savedJSON bytes.Buffer
	if err != nil || json.Compact(&savedJSON, saved.Nodes) != nil || !bytes.Equal(savedJSON.Bytes(), wantJSON) {
		t.Fatal("saved nodes differ from the expected patch")
	}
	if count, err := a.UpdateNodesBatch(ids, changes); err != nil || count != 0 {
		t.Fatalf("identical patch = %d, %v; want 0 updates", count, err)
	}
}

func TestUpdateNodesBatchRejectsInvalidPatchWithoutWriting(t *testing.T) {
	h1 := batchTestNode("h1", config.ProtocolHysteria2, 10001)
	h2 := batchTestNode("h2", config.ProtocolHysteria2, 10002)
	h1.ObfsPassword, h2.ObfsPassword = "test-obfs-one", "test-obfs-two"
	h1.Ports, h2.Ports = "10001-10004", "10001-10004"
	v1 := batchTestNode("v1", config.ProtocolVLESS, 10003)
	v2 := batchTestNode("v2", config.ProtocolVLESS, 10004)
	w1 := batchTestNode("w1", config.ProtocolWireGuard, 10005)
	w2 := batchTestNode("w2", config.ProtocolWireGuard, 10006)
	w1.WireGuard = &config.WireGuardConfig{AllowedIPs: "10.0.0.0/24"}
	w2.WireGuard = &config.WireGuardConfig{AllowedIPs: "10.0.1.0/24"}
	a := newTestApp(t, []config.Node{h1, h2, v1, v2, w1, w2}, config.Front{Type: config.FrontTypeDirect})
	diskBefore := readBatchConfig(t, a.ConfigPath())
	memory := func() []byte {
		a.mu.RLock()
		defer a.mu.RUnlock()
		data, err := json.Marshal(a.cfg.Nodes)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	memoryBefore := memory()
	for _, tc := range []struct {
		name  string
		ids   []string
		patch string
		want  string
	}{
		{"range", []string{"h1", "h2"}, `{"ports":"65536", "remark":"do not save"}`, "端口跳跃"},
		{"interval", []string{"h1", "h2"}, `{"hopInterval":"8,10", "remark":"do not save"}`, "跳跃间隔"},
		{"option", []string{"h1", "h2"}, `{"obfs":"something-else", "remark":"do not save"}`, "混淆"},
		{"null", []string{"h1", "h2"}, `{"hopInterval":null}`, "有效值"},
		{"unknown", []string{"h1", "h2"}, `{"remark":"do not save", "latencyMs":777}`, "不再支持"},
		{"mixed", []string{"h1", "v1"}, `{"hopInterval":"30"}`, "不再支持"},
		{"stale selection", []string{"h1", "deleted"}, `{"remark":"do not save"}`, "不存在"},
		{"duplicate selection", []string{"h1", "h1"}, `{"remark":"do not save"}`, "至少选择两个"},
		{"incompatible together", []string{"v1", "v2"}, `{"tls.enabled":false,"tls.allowInsecure":true}`, "不兼容"},
		{"disable hopping and set interval", []string{"h1", "h2"}, `{"ports":"","hopInterval":"9"}`, "不兼容"},
		{"malformed network enum", []string{"v1", "v2"}, `{"transport.network":" WS "}`, "传输网络"},
		{"failed nested patch", []string{"w1", "w2"}, `{"wireguard.allowedIPs":"10.50.0.0/24","wireguard.mtu":-1}`, "MTU"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var patch map[string]json.RawMessage
			if err := json.Unmarshal([]byte(tc.patch), &patch); err != nil {
				t.Fatal(err)
			}
			if count, err := a.UpdateNodesBatch(tc.ids, patch); count != 0 || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("save = %d, %v; want rollback with %q", count, err, tc.want)
			}
			if !bytes.Equal(memory(), memoryBefore) {
				t.Error("failed patch changed the in-memory nodes")
			}
			if !bytes.Equal(readBatchConfig(t, a.ConfigPath()), diskBefore) {
				t.Fatal("failed patch wrote to disk")
			}
		})
	}
}

func TestUpdateNodesBatchDiskFailureDoesNotPublish(t *testing.T) {
	h1 := batchTestNode("h1", config.ProtocolHysteria2, 10001)
	h2 := batchTestNode("h2", config.ProtocolHysteria2, 10002)
	a := newTestApp(t, []config.Node{h1, h2}, config.Front{Type: config.FrontTypeDirect})
	path := a.ConfigPath()
	diskBefore := readBatchConfig(t, path)
	blocked := filepath.Join(t.TempDir(), "directory-not-file")
	if err := os.Mkdir(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	a.cfgPath = blocked
	t.Cleanup(func() { a.cfgPath = path })
	if count, err := a.UpdateNodesBatch([]string{"h1", "h2"}, map[string]json.RawMessage{"remark": json.RawMessage(`"not saved"`)}); count != 0 || err == nil {
		t.Fatalf("unwritable config returned %d, %v", count, err)
	}
	if !bytes.Equal(readBatchConfig(t, path), diskBefore) {
		t.Fatal("the original file changed")
	}
	for _, id := range []string{"h1", "h2"} {
		if n, _ := a.GetNode(id); n.Remark != "" {
			t.Errorf("failed save published an edit to %s", id)
		}
	}
}

func TestBatchFrontChoicesExcludeCyclesAndIncompatibleRoutes(t *testing.T) {
	h1 := batchTestNode("h1", config.ProtocolHysteria2, 10001)
	h2 := batchTestNode("h2", config.ProtocolHysteria2, 10002)
	good := batchTestNode("good", config.ProtocolSOCKS5, 10003)
	child := batchTestNode("child", config.ProtocolSOCKS5, 10004)
	httpFront := batchTestNode("http", config.ProtocolHTTP, 10005)
	globalChild := batchTestNode("global-child", config.ProtocolSOCKS5, 10006)
	child.Front, globalChild.Front = h1.ID, config.FrontGlobal
	for i, node := range []*config.Node{&h1, &h2, &good, &child, &httpFront, &globalChild} {
		node.ListenPort = 19101 + i
	}
	a := newTestApp(t, []config.Node{h1, h2, good, child, httpFront, globalChild},
		config.Front{Type: config.FrontTypeHTTP, Host: "127.0.0.1", Port: 19201})
	ids := []string{"h1", "h2"}
	assertChoices := func() {
		t.Helper()
		f := batchTestFields(t, a, ids...)["front"]
		if got := f.Options; len(got) != 2 || got[0].Value != config.FrontDirect || got[1].Value != good.ID {
			t.Errorf("offered an unsafe front: %+v", got)
		}
	}
	assertChoices()
	a.mu.Lock()
	a.cfg.Front = config.Front{Type: config.FrontTypeSocks5, Host: "localhost", Port: h1.ListenPort}
	a.mu.Unlock()
	assertChoices()
	if _, err := a.UpdateNodesBatch(ids, map[string]json.RawMessage{"front": json.RawMessage(`"child"`)}); err == nil {
		t.Fatal("backend accepted a downstream node as a front")
	}
	if count, err := a.UpdateNodesBatch(ids, map[string]json.RawMessage{"front": json.RawMessage(`"good"`)}); count != 2 || err != nil {
		t.Fatalf("valid shared front was not saved: %d, %v", count, err)
	}
}

func TestUpdateNodesBatchPreservesSubscriptionAndRefreshesOnlyRemoteFields(t *testing.T) {
	h1 := batchTestNode("h1", config.ProtocolHysteria2, 10001)
	h2 := batchTestNode("h2", config.ProtocolHysteria2, 10002)
	h1.SubID, h2.SubID = "sub", "sub"
	h1.Ports, h2.Ports = "10001-10003", "10004-10006"
	a := newTestApp(t, []config.Node{h1, h2}, config.Front{Type: config.FrontTypeDirect})
	ids := []string{"h1", "h2"}
	view, err := a.GetBatchNodeEdit(ids)
	if err != nil || !view.HasSubscription {
		t.Fatalf("expected subscription warning, got %+v, %v", view, err)
	}
	assertBatchFields(t, batchTestFields(t, a, ids...),
		[]string{"hopInterval", "remark"}, []string{"ports", "tls.serverName", "upMbps"})
	if _, err := a.UpdateNodesBatch(ids, map[string]json.RawMessage{"ports": json.RawMessage(`"10005-10010"`)}); err == nil {
		t.Fatal("backend accepted a provider-owned field")
	}
	if count, err := a.UpdateNodesBatch(ids, map[string]json.RawMessage{"hopInterval": json.RawMessage(`"30-60"`)}); err != nil || count != 2 {
		t.Fatalf("save = %d, %v; want 2 updates", count, err)
	}
	h1.Ports, h2.Ports = "10011-10013", "10014-10016"
	a.mu.Lock()
	stats := mergeSubNodes(a.cfg, "sub", []config.Node{h1, h2})
	a.mu.Unlock()
	if stats.Updated != 2 || stats.Added != 0 {
		t.Fatalf("refresh should merge in place: %+v", stats)
	}
	for _, original := range []config.Node{h1, h2} {
		n, _ := a.GetNode(original.ID)
		if n.SubID != "sub" || n.HopInterval != "30-60" || n.Ports != original.Ports {
			t.Errorf("subscription refresh lost local overrides or ownership for %s", n.ID)
		}
	}
}
