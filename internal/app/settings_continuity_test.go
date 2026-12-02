package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

func continuityListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func TestNonNetworkChangesKeepOpenProxyStreams(t *testing.T) {
	echo := continuityListener(t)
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	outbound, _, _ := fakeSocks5Forwarder(t)
	host, portText, _ := net.SplitHostPort(outbound)
	port, _ := strconv.Atoi(portText)
	var local [4]int
	var reservations [4]net.Listener
	for i := range reservations {
		reservations[i] = continuityListener(t)
		local[i] = reservations[i].Addr().(*net.TCPAddr).Port
	}
	a := newTestApp(t, []config.Node{
		{ID: "primary", Name: "Direct", Protocol: config.ProtocolSOCKS5, ListenPort: local[0], Server: host, Port: port},
		{ID: "via", Name: "Via global front", Protocol: config.ProtocolSOCKS5, ListenPort: local[1], Server: host, Port: port, Front: config.FrontGlobal},
		{ID: "unused", Name: "Unused", Protocol: config.ProtocolSOCKS5, Server: host, Port: port},
		{ID: "sub-node", Name: "Unused subscription node", Protocol: config.ProtocolSOCKS5, Server: host, Port: port, SubID: "sub"},
	}, config.Front{Type: config.FrontTypeDirect})
	a.mu.Lock()
	a.cfg.Subscriptions = []config.Subscription{{ID: "sub", Name: "Unused subscription"}}
	a.mu.Unlock()
	for _, ln := range reservations {
		_ = ln.Close()
	}
	if err := a.Activate([]string{"primary", "via"}); err != nil {
		t.Fatal(err)
	}
	s := a.Settings()
	s.GlobalNodeID, s.GlobalNodePort = "primary", local[2]
	s.RulePort, s.RuleDefaultActionRaw, s.RulePortLocalOnly = local[3], "primary", true
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileGlobalNodePort()
	a.reconcileRulesPort()
	openStream := func(port int) net.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		conn, err := proxy.DialSOCKS5(ctx, net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), echo.Addr().String(), 3*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	streams := []net.Conn{openStream(local[0]), openStream(local[2]), openStream(local[3])}
	echoOn := func(c net.Conn, message string) {
		t.Helper()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := io.WriteString(c, message); err != nil {
			t.Fatalf("%s (%s): %v", message, c.RemoteAddr(), err)
		}
		buf := make([]byte, len(message))
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != message {
			t.Fatalf("%s (%s): echo %q, %v", message, c.RemoteAddr(), buf, err)
		}
	}
	settingsBeforeTabs := a.Settings()
	direct, via := a.serverOf("primary"), a.serverOf("via")
	for _, step := range []struct {
		name string
		do   func() error
	}{
		{"before", func() error { return nil }},
		{"rename active node", func() error {
			n := editForTest(t, a, "primary")
			n.Name = "Renamed direct"
			_, err := a.UpdateNodeForEdit(n)
			return err
		}},
		{"remark active node", func() error {
			n := editForTest(t, a, "primary")
			n.Remark = "cosmetic only"
			_, err := a.UpdateNodeForEdit(n)
			return err
		}},
		{"save identical node", func() error {
			_, err := a.UpdateNodeForEdit(editForTest(t, a, "primary"))
			return err
		}},
		{"switch tab", func() error { return a.SaveBottomPanelPrefs("connections", 260, true) }},
		{"finish resize", func() error { return a.SaveBottomPanelPrefs("connections", 315, true) }},
		{"collapse", func() error { return a.SaveBottomPanelPrefs("connections", 315, false) }},
		{"save appearance", func() error {
			settingsBeforeTabs.Theme = "dark"
			return a.SetSettings(settingsBeforeTabs)
		}},
		{"save identical front", func() error { return a.SetFront(a.Front()) }},
		{"refresh views", func() error { _ = a.Nodes(); _ = a.Subscriptions(); return nil }},
		{"delete unused node", func() error { return a.DeleteNodes([]string{"unused"}) }},
		{"delete unused subscription", func() error { return a.DeleteSubscription("sub", true) }},
	} {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		// Drain asynchronous reconciliation before proving connection continuity.
		a.reconcileGlobalNodePort()
		a.reconcileRulesPort()
		for _, c := range streams {
			echoOn(c, step.name)
		}
		if a.serverOf("primary") != direct || a.serverOf("via") != via {
			t.Fatalf("%s unexpectedly restarted an active node", step.name)
		}
	}
	if err := a.SetFront(config.Front{Type: config.FrontTypeDirect, Host: "unused.invalid", TimeoutMs: 12000}); err != nil {
		t.Fatal(err)
	}
	if newVia := a.serverOf("via"); a.serverOf("primary") != direct || newVia == nil || newVia == via || !newVia.Running() {
		t.Fatal("a real change of the global front must only restart direct users of that front")
	}
	a.reconcileGlobalNodePort()
	a.reconcileRulesPort()
	for _, c := range streams {
		echoOn(c, "changed an unrelated global front")
	}

	saved, err := config.Load(a.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	s = saved.Settings
	if s.BottomPanelView != "connections" || s.BottomPanelOpen || s.BottomPanelHeight != 315 || s.Theme != "dark" {
		t.Fatal("panel layout and appearance settings should be persisted independently")
	}
	s.IdleTimeoutSec += 30
	if err := a.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	a.reconcileGlobalNodePort()
	a.reconcileRulesPort()
	if replacement := a.serverOf("primary"); replacement == nil || replacement == direct || !replacement.Running() {
		t.Fatal("an actual listener setting change must take effect")
	}
	for i, old := range streams {
		_ = old.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := old.Read(make([]byte, 1)); err == nil || isTimeout(err) {
			t.Errorf("listener %s should have closed the old stream: %v", old.RemoteAddr(), err)
		}
		p := []int{local[0], local[2], local[3]}[i]
		echoOn(openStream(p), fmt.Sprintf("after effective listener change on %d", p))
	}
}

func isTimeout(err error) bool {
	netErr, ok := err.(net.Error)
	return ok && netErr.Timeout()
}
