package tester

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 本文件钉死"测速/真连接失败的原因要能区分，且每一类都能被用户读懂"。
//
// 缺陷原貌（使用者报告）：同一个节点，另一家客户端报的是"TLS/SSL 连接失败"
// （错误码 net_http_ssl_connection_fail），我们界面上只有"失败"两个字。
// 而实测取证发现两类完全不同的故障都被我们归成了"连接失败"：
//
//	(a) TLS 握手建到一半被断/被重置 —— 这个地址的 HTTPS 建不起来，明文 HTTP 可能正常；
//	(b) 连接已经建立、数据也传了一部分，随后被对端/中间设备掐断（EOF）。
//
// 这两类的处置动作与 (a)(b) 之外的"超时 / 连不上 / DNS"都不同，所以分类的判据
// 必须走类型（net.Error / *net.DNSError / *tls.RecordHeaderError / syscall.Errno），
// 而不是去匹配错误字符串 —— 文案会随 Go 版本与系统语言变。

// TestNetFailReasonTLSHandshake 钉死"TLS 握手失败"是一类独立原因。
//
// 【构造说明】Go 把握手中途的对端告警包进了**未导出**的 *tls.permanentError
// （实测：`remote error: tls: protocol version not supported`），errors.As 取不到
// tls.AlertError。真正可判定的形态是"第一个字节不像 TLS 记录头"，
// 也就是下面这条：一个只说明文 HTTP 的服务端被当成 HTTPS 端点访问。
func TestNetFailReasonTLSHandshake(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 4096)
				_, _ = c.Read(buf) // 读掉 TLS ClientHello
				// 回一段明文 HTML —— 客户端的 TLS 记录头解析随即失败。
				_, _ = c.Write([]byte("<html>not tls at all</html>"))
			}(c)
		}
	}()

	_, _, err = Speed(context.Background(), nil, "https://"+ln.Addr().String()+"/100mb.test", 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("非 TLS 响应必须被当成 TLS 握手失败")
	}
	msg := err.Error()
	if !strings.Contains(msg, "TLS 握手失败") {
		t.Errorf("错误信息应当说明是 TLS 握手失败，实际 %q", msg)
	}
	if !strings.Contains(msg, "这个地址不是 HTTPS 端点") {
		t.Errorf("对端回的若不是 TLS，应当点明「这个地址不是 HTTPS 端点」，实际 %q", msg)
	}
	// 【必须保留原始错误】分类是给用户看的，原文是给出问题时核对的。
	if !strings.Contains(msg, "first record does not look like a TLS handshake") {
		t.Errorf("分类之后仍要带上原始错误文本（否则无法核对），实际 %q", msg)
	}
	if IsClientStatusError(err) {
		t.Errorf("TLS 失败不是 4xx，不该触发「换测速地址重试」：%v", err)
	}
}

// TestSpeedHTTPSClientAgainstPlainHTTPServer 钉死"这个地址只说明文 HTTP"也要说清楚。
//
// 形态：服务端回了一个合法的明文 HTTP 响应（不是垃圾数据）。它比"记录头非法"
// 更明确 —— 对端确实是一个 HTTP 服务，只是不吃 TLS。
func TestSpeedHTTPSClientAgainstPlainHTTPServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 4096)
				_, _ = c.Read(buf)
				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\nabc"))
			}(c)
		}
	}()

	_, _, err = Speed(context.Background(), nil, "https://"+ln.Addr().String()+"/100mb.test", 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("明文 HTTP 响应不能当成 HTTPS 成功")
	}
	if !strings.Contains(err.Error(), "TLS 握手失败") {
		t.Errorf("「服务端只说明文 HTTP」应当被说明成 TLS 握手失败，实际 %q", err.Error())
	}
}

// TestSpeedTLSHandshakeTimeoutStaysTimeout 钉死"握手阶段卡住"仍然报超时。
//
// 【为什么顺序不能反】如果"失败在 TLS 握手阶段"这条判据排在超时之前，
// 一个握手卡死的节点就会被报成"TLS 握手失败" —— 而用户该做的是加大超时或换节点，
// 与"这个地址的 HTTPS 建不起来"完全是两回事。
func TestSpeedTLSHandshakeTimeoutStaysTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			// 收下连接、永不回应，让客户端在握手阶段等到超时。
			go func(c net.Conn) { <-make(chan struct{}); _ = c }(c)
		}
	}()

	_, _, err = Speed(context.Background(), nil, "https://"+ln.Addr().String()+"/100mb.test", 1, 0, 500*time.Millisecond)
	if err == nil {
		t.Fatal("握手卡死必须超时失败")
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Errorf("握手阶段卡死应当报超时，实际 %q", err.Error())
	}
	if strings.Contains(err.Error(), "TLS 握手失败") {
		t.Errorf("超时不能被说成 TLS 握手失败（两者处置不同）：%q", err.Error())
	}
}

// TestSpeedPlainHTTPNoTLSLabel 钉死"明文 HTTP 的连接被中断"不会被贴上 TLS 标签。
//
// 判据必须绑定"这次连接真的走过 TLS 握手"：明文 HTTP 请求根本没走，
// 它的 EOF 就是"连接被中断"。
func TestSpeedPlainHTTPNoTLSLabel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				buf := make([]byte, 4096)
				_, _ = c.Read(buf)
				_ = c.Close() // 读完请求就关掉，一个字节都不回
			}(c)
		}
	}()

	_, _, err = Speed(context.Background(), nil, "http://"+ln.Addr().String()+"/100mb.test", 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("服务端一个字节都不回必须失败")
	}
	if !strings.Contains(err.Error(), "连接被中断") {
		t.Errorf("明文 HTTP 被掐断应当报「连接被中断」，实际 %q", err.Error())
	}
	if strings.Contains(err.Error(), "TLS") {
		t.Errorf("明文连接不该被贴上 TLS 标签：%q", err.Error())
	}
}

// TestNetFailReasonSelfSignedCertIsCertClass 钉死"自签证书"归到证书类而不是握手类。
//
// 两者对用户的含义不同：证书类说明"链路是通的，是证书不被信任"；握手类说明
// "TLS 根本建不起来"。混在一起会让用户以为节点不通，实际它只是证书没配好。
func TestNetFailReasonSelfSignedCertIsCertClass(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	_, _, err := Speed(context.Background(), nil, srv.URL, 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("自签证书必须失败（默认客户端会校验）")
	}
	if !strings.Contains(err.Error(), "TLS 证书校验失败") {
		t.Errorf("自签证书应当被说明成「TLS 证书校验失败」，实际 %q", err.Error())
	}
	if strings.Contains(err.Error(), "HTTPS 建不起来") {
		t.Errorf("证书问题不等于「HTTPS 建不起来」，不该这么说：%q", err.Error())
	}
}

// TestNetFailReasonTLSFromHandwrittenTypes 逐类钉死 TLS 侧的合成错误。
//
// 上面那条覆盖"真实路径"，这条覆盖"Go 内部包出来的各种形态"：
// 上游在把错误交给界面之前可能已经包过好几层，判据必须是 errors.As 而不是
// 直接类型断言。
func TestNetFailReasonTLSFromHandwrittenTypes(t *testing.T) {
	recordErr := tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}
	// 上游常见的包装形态：url.Error{Op,URL,Err}。
	wrapped := &url.Error{Op: "Get", URL: "https://x.invalid/100mb.test", Err: recordErr}

	cases := []struct {
		name string
		err  error
		want string
	}{
		{"记录头非法（裸）", recordErr, "TLS 握手失败（这个地址不是 HTTPS 端点）"},
		{"记录头非法（被 url.Error 包过）", wrapped, "TLS 握手失败（这个地址不是 HTTPS 端点）"},
		{"证书不被信任", x509.UnknownAuthorityError{}, "TLS 证书校验失败"},
		{"证书域名不匹配", x509.HostnameError{Host: "a.example"}, "TLS 证书校验失败"},
		{"证书已失效/非法", x509.CertificateInvalidError{}, "TLS 证书校验失败"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := netFailReason(c.err); got != c.want {
				t.Errorf("netFailReason = %q, want %q", got, c.want)
			}
		})
	}
}

// TestNetFailReasonConnDropped 钉死"连接被中断"是一类独立原因。
//
// 【为什么要专门一个】实测取证里最常见的形态是：TCP 连得上、TLS 也"看起来"
// 成功了，然后在对端返回响应头之前拿到 EOF。它既不是"连接被拒绝"，也不是
// "超时" —— 说成"连接失败"用户完全不知道发生了什么。
func TestNetFailReasonConnDropped(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"TLS 建链时干净关闭", io.EOF, "连接被中断"},
		{"读到一半没了", io.ErrUnexpectedEOF, "连接被中断"},
		{"连接被重置（Unix 常量）", &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, "连接被中断"},
		{"连接被重置（Windows 的 10054）", &net.OpError{Op: "read", Net: "tcp", Err: syscall.Errno(wsaConnReset)}, "连接被中断"},
		{"连接被中止（Windows 的 10053）", &net.OpError{Op: "read", Net: "tcp", Err: syscall.Errno(wsaConnAborted)}, "连接被中断"},
		{"被本机关闭", net.ErrClosed, "连接被中断"},
		// 【这一条是真实文案】本机实测的 Windows 报错原文就是这个（系统本地化），
		// 它只是普通 errno 之外的一层文本兜底：上游若把 errno 信息吞掉、只剩这句话，
		// 仍然要能认出"连接被中断"。
		{"Windows 本地化文案兜底", errors.New("read tcp: wsarecv: 远程主机强迫关闭了一个现有的连接。"), "连接被中断"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := netFailReason(c.err); got != c.want {
				t.Errorf("netFailReason = %q, want %q", got, c.want)
			}
		})
	}
}

// TestNetFailReasonCancelled 钉死"用户点了停止"不会被说成"超时"。
//
// 取消引发的错误常常同时满足 net.Error.Timeout()，所以判据顺序错了就会把
// "你自己点的停止"显示成"超时"，用户会去改超时设置（改什么都没用）。
func TestNetFailReasonCancelled(t *testing.T) {
	// 模拟"被取消引发的超时"：既 Is(context.Canceled) 又 Timeout() 为真。
	if got := netFailReason(cancelTimeoutErr{}); got != "测试已取消" {
		t.Errorf("取消必须优先于超时被识别，实际 %q", got)
	}
	if got := netFailReason(context.Canceled); got != "测试已取消" {
		t.Errorf("context.Canceled = %q, want 测试已取消", got)
	}
}

// cancelTimeoutErr 是"取消造成的超时"，两种属性同时为真。
type cancelTimeoutErr struct{}

func (cancelTimeoutErr) Error() string   { return "context canceled: i/o timeout" }
func (cancelTimeoutErr) Timeout() bool   { return true }
func (cancelTimeoutErr) Temporary() bool { return true }
func (cancelTimeoutErr) Unwrap() error   { return context.Canceled }

// TestFailReasonKeepsRawText 钉死 FailReason 同时给出"分类"与"原始文本"。
//
// 界面要分类（能行动），日志/悬停要原文（能核对）。只有分类就没法追；
// 只有原文用户不知道该怎么办。
func TestFailReasonKeepsRawText(t *testing.T) {
	err := fmt.Errorf("请求测速地址失败(%s)：%w", netFailReason(io.EOF), io.EOF)
	reason, raw := FailReason(err)
	if reason != "连接被中断" {
		t.Errorf("分类 = %q, want 连接被中断", reason)
	}
	if raw != err.Error() {
		t.Errorf("原文 = %q, want %q", raw, err.Error())
	}
	if r, s := FailReason(nil); r != "" || s != "" {
		t.Errorf("没有错误时应当两段都为空，实际 %q / %q", r, s)
	}
}

// TestSpeedTinyBodyIsNotASpeed 钉死"极小响应不算速度"。
//
// 【实测缺陷】默认测速地址在部分真实节点上返回 200 + 25 字节的自定义错误页
// （实测原文：`CFS 1124`），随后 EOF。旧代码把它当成功：采样窗口被"读完"截断成
// 几毫秒，再撞上下限 1ms，于是算出"25 字节 ÷ 1ms"那个荒唐的大速度 ——
// 用户看到的是一个飞快但完全假的节点。它必须被明确报成"地址没给测速数据"。
func TestSpeedTinyBodyIsNotASpeed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		stub := []byte("CFS 1124 not a big file\n")
		w.Header().Set("Content-Length", strconv.Itoa(len(stub)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(stub)
	}))
	defer srv.Close()

	mbps, total, err := Speed(context.Background(), nil, srv.URL+"/100mb.test", 1, 1<<20, 3*time.Second)
	if err == nil {
		t.Fatalf("25 字节的错误页不能算成 %d 字节的一次成功测速（%.2f MB/s）", total, mbps)
	}
	if mbps != 0 || total != 0 {
		t.Errorf("失败时不该给出速度/字节数，实际 %.2f MB/s / %d 字节", mbps, total)
	}
	for _, want := range []string{"只返回了", "字节", "错误页", "换"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("这句话要能让用户明白「换地址」，应当包含 %q，实际 %q", want, err.Error())
		}
	}
	if IsClientStatusError(err) {
		t.Errorf("这不是 4xx，不该触发「换默认地址重试」：%v", err)
	}
}

// TestSpeedRealConnDropIsReportedAsInterrupted 是端到端的一条：
// 服务器收下请求、给出响应头之后立刻掐断连接，用户应当看到"连接被中断"
// 而不是泛泛的"连接失败"。
func TestSpeedRealConnDropIsReportedAsInterrupted(t *testing.T) {
	// 【为什么要劫持连接】只在 handler 里改状态码造不出"中途掐断"。
	// Hijack 之后自己写一个长度撒谎的响应头再把连接关掉，客户端就会在
	// 读 body 时拿到 io.ErrUnexpectedEOF —— 与真实节点上观察到的一模一样。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("测试服务器不支持 Hijack，本用例无法构造中途掐断")
			return
		}
		conn, brw, err := hj.Hijack()
		if err != nil {
			t.Errorf("Hijack: %v", err)
			return
		}
		defer conn.Close()
		// Content-Length 声明 100 字节，实际一个字节都不发就关掉。
		_, _ = brw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n")
		_ = brw.Flush()
	}))
	defer srv.Close()

	_, _, err := Speed(context.Background(), nil, srv.URL, 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("声明了长度却不发数据必须失败")
	}
	if !strings.Contains(err.Error(), "连接被中断") {
		t.Errorf("中途掐断应当被说明成「连接被中断」，实际 %q", err.Error())
	}
}

// TestSpeedHTTP4xxReason 钉死 4xx 那一句仍然带状态码与地址（回归）。
//
// 这是使用者最早遇到的那一类（HTTP 403）：请求**到达了对端**，是对端拒绝，
// 换地址重试有意义。分类改动不能把这句话弄丢。
func TestSpeedHTTP4xxReason(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	_, _, err := Speed(context.Background(), nil, srv.URL+"/100mb.test", 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("403 必须报错")
	}
	msg := err.Error()
	for _, want := range []string{"403", "Forbidden", srv.URL + "/100mb.test"} {
		if !strings.Contains(msg, want) {
			t.Errorf("4xx 的错误信息应当包含 %q，实际 %q", want, msg)
		}
	}
	if !IsClientStatusError(err) {
		t.Error("403 属于 4xx，必须能触发「换测速地址重试」")
	}
}

// TestNetFailReasonDNSAndTimeoutStillDistinct 是既有分类的回归。
//
// 新增 TLS / 连接中断两类时最容易犯的错是判据顺序被改动 —— 例如把
// "连接被中断"（认 io.EOF）排到超时前面，超时就再也报不出来了。
func TestNetFailReasonDNSAndTimeoutStillDistinct(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"上下文超时", context.DeadlineExceeded, "超时"},
		{"文件期限超时", os.ErrDeadlineExceeded, "超时"},
		{"net.Error 超时", timeoutErr{}, "超时"},
		{"域名不存在", &net.DNSError{Err: "no such host", Name: "nope.invalid", IsNotFound: true}, "域名解析失败"},
		{"DNS 其它错误", &net.DNSError{Err: "server misbehaving", Name: "x.invalid"}, "DNS 查询失败"},
		{"连接被拒绝（Unix 常量）", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}, "连接被拒绝"},
		{"连接被拒绝（Windows 的 10061）", &net.OpError{Op: "dial", Net: "tcp", Err: syscall.Errno(wsaConnRefused)}, "连接被拒绝"},
		{"其它连接失败", &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrInvalid}, "连接失败"},
		{"没有错误", nil, "未知原因"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := netFailReason(c.err); got != c.want {
				t.Errorf("netFailReason = %q, want %q", got, c.want)
			}
		})
	}
}
