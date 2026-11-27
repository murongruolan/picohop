package proxy

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// ---------------------------------------------------------------------------
// T2.2：允许局域网免密（AllowLanAnonymous）与回环免密（ExemptLoopback）
//
// 【这一组用例守的是什么】
//   1. 默认仍然是 fail-closed：非回环 + 没配账密 → 拒绝构造（审查 #22 不动）；
//   2. 用户显式打开 AllowLanAnonymous 之后，同一种配置才允许构造；
//   3. 回环免密只对**来源是回环**的连接生效：SOCKS5 走 0x00 放行、
//      只发 0x02 的客户端仍按它自己选的账号密码校验、HTTP 不再回 407；
//   4. 关掉开关（默认）时，回环连接**照样**要账密 —— 既有语义一个字没改。
//
// 【为什么都是"构造 + 真回环 socket"，不碰 0.0.0.0】绑通配地址会弹 Windows
// 防火墙授权窗，而这几条要证的判据（拒绝/放行、来源判定）在构造层与连接层
// 就已经完全可证，不需要真的对局域网暴露。
// ---------------------------------------------------------------------------

func TestNewServerAllowLanAnonymous(t *testing.T) {
	stubMihomoFactory(t)

	node := config.Node{
		ID: "n1", Name: "n1", Protocol: config.ProtocolSOCKS5,
		ListenHost: "0.0.0.0", ListenPort: 1,
	}
	if _, err := NewServerWithOptions(node, config.Front{Type: config.FrontTypeDirect}, time.Minute, nil, Options{}); err == nil {
		t.Fatal("默认（AllowLanAnonymous=false）仍然必须拒绝非回环 + 无账密的节点")
	} else if !strings.Contains(err.Error(), "本地端口鉴权") {
		t.Fatalf("拒绝时仍要给出可操作提示，实际：%v", err)
	}

	s, err := NewServerWithOptions(node, config.Front{Type: config.FrontTypeDirect}, time.Minute, nil, Options{AllowLanAnonymous: true})
	if err != nil {
		t.Fatalf("显式打开允许匿名后应当放行：%v", err)
	}
	if s == nil {
		t.Fatal("放行时必须返回可用的 Server")
	}

	// 已配齐账密的节点：无论匿名开关如何，handler 上都必须挂着鉴权。
	node.ListenUsername, node.ListenPassword = "u", "p"
	s, err = NewServerWithOptions(node, config.Front{Type: config.FrontTypeDirect}, time.Minute, nil, Options{AllowLanAnonymous: true})
	if err != nil {
		t.Fatalf("有账密的节点在允许匿名下也必须能构造：%v", err)
	}
	if s.handler.Listen == nil {
		t.Fatal("配了账密的节点被匿名开关一并放空了 —— 匿名只该放开拦截，不该取消鉴权")
	}

	// 半套凭据 + 匿名关闭：仍然拒绝（既有语义）。
	node.ListenUsername, node.ListenPassword = "u", ""
	if _, err := NewServer(node, config.Front{Type: config.FrontTypeDirect}, time.Minute, nil); err == nil {
		t.Fatal("半套凭据在匿名关闭时必须继续拒绝")
	}
}

// TestIsLoopbackConn 把"来源判定"钉死在函数上：它错了，整套回环免密就是
// "整个局域网免密"（正好是最危险的错法）。
func TestIsLoopbackConn(t *testing.T) {
	cases := []struct {
		remote string
		want   bool
	}{
		{"127.0.0.1:12345", true},
		{"127.0.0.2:80", true},
		{"[::1]:443", true},
		{"192.168.1.20:5000", false},
		{"10.0.0.1:80", false},
		{"[fe80::1]:8080", false},
		{"pipe", false}, // net.Pipe：无法证明是回环 → fail-closed
		{"malformed", false},
	}
	for _, tc := range cases {
		if got := isLoopbackConn(&fakeAddrConn{remote: tc.remote}); got != tc.want {
			t.Errorf("isLoopbackConn(%q) = %v，应为 %v", tc.remote, got, tc.want)
		}
	}
	if isLoopbackConn(nil) {
		t.Error("nil 连接必须判为非回环")
	}
}

// fakeAddrConn 只实现 RemoteAddr，够 isLoopbackConn 用（它不读也不写）。
type fakeAddrConn struct{ remote string }

func (c *fakeAddrConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *fakeAddrConn) Write(p []byte) (int, error)      { return len(p), nil }
func (c *fakeAddrConn) Close() error                     { return nil }
func (c *fakeAddrConn) LocalAddr() net.Addr              { return &staticAddr{"127.0.0.1:1"} }
func (c *fakeAddrConn) RemoteAddr() net.Addr             { return &staticAddr{c.remote} }
func (c *fakeAddrConn) SetDeadline(time.Time) error      { return nil }
func (c *fakeAddrConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fakeAddrConn) SetWriteDeadline(time.Time) error { return nil }

type staticAddr struct{ s string }

func (a *staticAddr) Network() string { return "tcp" }
func (a *staticAddr) String() string  { return a.s }

// socksHandler 造一个"配了账密 + 指定回环策略"的 handler，挂在真回环 socket 上。
func socksHandler(exempt bool) *Handler {
	return &Handler{
		Name:           "loopback-test",
		Upstream:       &stubUpstream{conn: nil},
		Listen:         &Auth{Username: "u", Password: "p"},
		Stats:          &Stats{},
		Idle:           time.Minute,
		AllowUDP:       true,
		ExemptLoopback: exempt,
		Logf:           func(string, ...any) {},
	}
}

// serveOnLoopback 把 handler 挂到 127.0.0.1 的临时端口上，返回客户端连接。
func serveOnLoopback(t *testing.T, h *Handler) net.Conn {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		h.ServeClient(conn)
	}()

	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("连本地监听失败：%v", err)
	}
	t.Cleanup(func() {
		_ = client.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Log("ServeClient 未在 3 秒内退出（用例清理继续）")
		}
	})
	return client
}

func TestSocksLoopbackExempt(t *testing.T) {
	t.Run("回环+免密开启：发 0x00 与 0x02 → 选 0x00 免密", func(t *testing.T) {
		client := serveOnLoopback(t, socksHandler(true))
		if _, err := client.Write([]byte{socks5Version, 0x02, authNone, authUserPass}); err != nil {
			t.Fatalf("发问候失败：%v", err)
		}
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil {
			t.Fatalf("读方法协商结果失败：%v", err)
		}
		if reply[1] != authNone {
			t.Fatalf("回环免密下应当协商成 0x00，实际 0x%02x", reply[1])
		}
	})

	t.Run("回环+免密开启：只发 0x02 → 仍按账密校验（不误伤老客户端）", func(t *testing.T) {
		client := serveOnLoopback(t, socksHandler(true))
		if _, err := client.Write([]byte{socks5Version, 0x01, authUserPass}); err != nil {
			t.Fatalf("发问候失败：%v", err)
		}
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil {
			t.Fatalf("读方法协商结果失败：%v", err)
		}
		if reply[1] != authUserPass {
			t.Fatalf("只发 0x02 的客户端应当得到 0x02，实际 0x%02x", reply[1])
		}

		// 正确账密 → 01 00
		msg := []byte{0x01, 0x01, 'u', 0x01, 'p'}
		if _, err := client.Write(msg); err != nil {
			t.Fatalf("发账密失败：%v", err)
		}
		authReply := make([]byte, 2)
		if _, err := io.ReadFull(client, authReply); err != nil {
			t.Fatalf("读认证结果失败：%v", err)
		}
		if authReply[1] != 0x00 {
			t.Fatalf("正确账密应当通过，实际 0x%02x", authReply[1])
		}
	})

	t.Run("回环+免密关闭：发 0x00 → 拒绝（既有语义不变）", func(t *testing.T) {
		client := serveOnLoopback(t, socksHandler(false))
		if _, err := client.Write([]byte{socks5Version, 0x02, authNone, authUserPass}); err != nil {
			t.Fatalf("发问候失败：%v", err)
		}
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil {
			t.Fatalf("读方法协商结果失败：%v", err)
		}
		if reply[1] != authUserPass {
			t.Fatalf("开关关闭时必须只接受 0x02，实际 0x%02x", reply[1])
		}
	})

	t.Run("回环+免密关闭：只发 0x00 → 回 0xFF", func(t *testing.T) {
		client := serveOnLoopback(t, socksHandler(false))
		if _, err := client.Write([]byte{socks5Version, 0x01, authNone}); err != nil {
			t.Fatalf("发问候失败：%v", err)
		}
		reply := make([]byte, 2)
		if _, err := io.ReadFull(client, reply); err != nil {
			t.Fatalf("读方法协商结果失败：%v", err)
		}
		if reply[1] != authNoAcceptable {
			t.Fatalf("只发 0x00 且要求鉴权时必须回 0xFF，实际 0x%02x", reply[1])
		}
	})
}

func TestHTTPLoopbackExempt(t *testing.T) {
	// 目标端口 1 一定连不上：这条用例只关心"有没有被 407 挡在门外"，
	// 502 反而证明请求已经过了鉴权、走到了拨号阶段。
	request := "GET http://127.0.0.1:1/ HTTP/1.1\r\nHost: 127.0.0.1:1\r\nProxy-Authorization: Basic Zm9vOmJhcg==\r\n\r\n"

	run := func(exempt bool) string {
		h := &Handler{
			Name:           "http-loopback",
			Upstream:       newDirectUpstream(),
			Listen:         &Auth{Username: "u", Password: "p"},
			Stats:          &Stats{},
			Idle:           time.Minute,
			AllowUDP:       true,
			ExemptLoopback: exempt,
			Logf:           func(string, ...any) {},
		}
		client := serveOnLoopback(t, h)
		if _, err := io.WriteString(client, request); err != nil {
			t.Fatalf("发请求失败：%v", err)
		}
		line, err := bufio.NewReader(client).ReadString('\n')
		if err != nil {
			t.Fatalf("读应答状态行失败：%v", err)
		}
		return line
	}

	if line := run(true); strings.Contains(line, "407") {
		t.Fatalf("回环免密开启后仍回了 407：%q", line)
	}
	if line := run(false); !strings.Contains(line, "407") {
		t.Fatalf("回环免密关闭时必须回 407，实际：%q", line)
	}
}
