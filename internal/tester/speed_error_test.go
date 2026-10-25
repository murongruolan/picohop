package tester

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 本文件锁死"测速失败的原因必须**可区分**"这件事。
//
// 缺陷原貌（用户报告）：对一个真连接测试通过的节点点「测速」，很快报失败，
// 速度列显示"失败"，日志里只有一行 `速度测试失败：HTTP 403`。
// 403 意味着**服务器收到了请求但拒绝服务** —— 链路明明是通的，可用户看到的是
// "失败"，第一反应是节点坏了。所以错误信息必须带状态码；而超时 / 连不上 /
// DNS 解析不了这三类要与 4xx 区分开：它们要求的动作完全不同。
//
// 另一半（哪类失败值得换地址重试）落在 internal/app/test.go 的
// shouldFallbackSpeedTest 上，那里靠的就是这里的 *StatusError 类型判据。

// TestSpeedClientErrorIsTypedAndCarriesStatus 钉死"4xx 是一个可判定的类型"。
//
// 【为什么不能只在错误字符串里找 "403"】app 层要据此决定"要不要换地址重试"，
// 字符串匹配会被文案改动、被代理自己塞进来的数字误伤；类型 + 状态码才是判据。
func TestSpeedClientErrorIsTypedAndCarriesStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	_, _, err := Speed(context.Background(), nil, srv.URL+"/100mb.test", 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("403 必须报错，不能当成 0 字节的正常结果")
	}

	var se *StatusError
	if !errors.As(err, &se) {
		t.Fatalf("4xx 应当返回 *StatusError（app 层要按类型决定是否兜底），实际 %T：%v", err, err)
	}
	if se.Code != http.StatusForbidden {
		t.Errorf("状态码 = %d, want 403", se.Code)
	}
	if se.URL == "" {
		t.Error("StatusError 应当带上出问题的地址，否则用户不知道是哪条地址被拒了")
	}
	if !IsClientStatusError(err) {
		t.Error("403 属于 4xx，必须被判定为 ClientError")
	}
	// 人看的那句话里必须带状态码 —— 日志里只有这一行。
	if msg := err.Error(); !strings.Contains(msg, "403") || !strings.Contains(msg, se.URL) {
		t.Errorf("错误信息应当同时带上状态码与地址，实际 %q", msg)
	}
}

// TestSpeed5xxIsNotClientError 钉死"5xx 不触发换地址重试"。
//
// 5xx 是**对端自己出错**，说明请求到达了对端、网络是通的，地址本身没问题；
// 换一个地址只是碰运气，却要多花一整个采样窗口（见 app 层的兜底规则）。
func TestSpeed5xxIsNotClientError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	_, _, err := Speed(context.Background(), nil, srv.URL, 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("502 必须报错")
	}
	if IsClientStatusError(err) {
		t.Fatalf("5xx 不是 4xx，不该被判定为客户端错误：%v", err)
	}
	if !strings.Contains(err.Error(), "502") {
		t.Errorf("错误信息应当带状态码，实际 %q", err.Error())
	}
}

// TestSpeedTimeoutIsReportedAsTimeout 钉死"超时"要说得出是超时。
//
// 服务端收下连接却一直不回响应头，客户端只能等超时。用户要看到的是"超时"，
// 而不是一句无从下手的原始错误串 —— 超时的处置（换节点/加大超时）与
// 403（换测速地址）完全不同。
func TestSpeedTimeoutIsReportedAsTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 收下连接但永不回响应头，直到客户端自己放弃（ctx 取消）。
		// 【为什么等 ctx 而不是 sleep】 httptest.Server.Close() 会等所有在跑的
		// 请求结束；用一个睡死的 handler 会让 Close 与取消互等、测试挂住。
		<-r.Context().Done()
		_ = w
	}))
	defer srv.Close()

	start := time.Now()
	_, _, err := Speed(context.Background(), nil, srv.URL, 1, 0, 400*time.Millisecond)
	if err == nil {
		t.Fatal("一直不回响应头必须报超时")
	}
	if !strings.Contains(err.Error(), "超时") {
		t.Errorf("超时要说清楚是超时，实际 %q", err.Error())
	}
	if IsClientStatusError(err) {
		t.Errorf("超时不是 4xx，不该触发换地址重试：%v", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("超时没有生效（等了 %v）", d)
	}
}

// TestSpeedNoBodyIsDistinguishable 钉死"服务器一个字节都不给"也是一种独立原因。
//
// 它与超时、403 都不同：请求成功、状态 200，但采样窗口里没数据。常见于测速地址
// 指向了一个空文件、或者中间有设备把 body 吃掉了。这句话要能指向"换测速地址"。
func TestSpeedNoBodyIsDistinguishable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	_, _, err := Speed(context.Background(), nil, srv.URL, 1, 0, 3*time.Second)
	if err == nil {
		t.Fatal("200 但没有任何 body，应当报错而不是算出 0 MB/s")
	}
	if !strings.Contains(err.Error(), "没有返回任何数据") {
		t.Errorf("错误信息应当说明是「没有数据」，实际 %q", err.Error())
	}
}

// TestSpeedSamplingWindowNotCutByClientTimeout 钉死"HTTP 客户端的整体超时不能
// 把采样窗口截断"。
//
// 【为什么值得一个用例】http.Client.Timeout 覆盖的是**整个请求**（含读 body），
// 而采样窗口只有在拿到第一个字节之后才开始。曾经客户端超时就取"建链预算"
// （例如 15s）：建链慢的节点只剩几秒窗口，分子分母一起缩水 —— 速度被系统性
// 低估，跨境慢链路尤其明显。
//
// 构造：响应头延迟 800ms 才出来，之后每 100ms 一块、共 10 块（≈900ms 传输）。
// 若客户端超时被设成 1s（而不是"窗口+预算"），读循环会在第 1 秒就断掉，
// 只收到 2 块左右 —— 下面的字节数断言随即变红。
func TestSpeedSamplingWindowNotCutByClientTimeout(t *testing.T) {
	const (
		headerDelay = 800 * time.Millisecond
		chunks      = 10
		chunkPause  = 100 * time.Millisecond
		chunkSize   = 64 * 1024
	)
	wantBytes := int64(chunks * chunkSize)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(headerDelay) // 这段是"零字节时间"，不进采样窗口
		w.Header().Set("Content-Length", strconv.Itoa(chunks*chunkSize))
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		buf := make([]byte, chunkSize)
		for i := 0; i < chunks; i++ {
			if _, err := w.Write(buf); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
			if i != chunks-1 {
				time.Sleep(chunkPause)
			}
		}
	}))
	defer srv.Close()

	// 采样窗口 3s 足够；建链预算只给 1s，且**小于**"首字节 + 传输"的总时长。
	// 字节上限给 0（不限量）：这条用例要量的是窗口有没有被客户端超时截断，
	// 加一个闸门只会让结论含糊。
	_, total, err := Speed(context.Background(), nil, srv.URL, 3, 0, 1*time.Second)
	if err != nil {
		t.Fatalf("Speed: %v", err)
	}
	if total != wantBytes {
		t.Fatalf("只收到 %d 字节，want %d：采样窗口被客户端整体超时截断了", total, wantBytes)
	}
}

// TestNetFailReasonDistinguishes 逐类钉死失败原因的归类。
//
// 【为什么要用合成错误而不是真去连】真去连只能造出"连接被拒绝"一种；
// 而 DNS / 超时在测试机上不可控。分类的判据全部走类型（net.Error、
// *net.DNSError、syscall.Errno），构造出来的错误与真实错误在类型上完全一致。
func TestNetFailReasonDistinguishes(t *testing.T) {
	refusedWin := &net.OpError{
		Op: "dial", Net: "tcp",
		Err: &os.SyscallError{Syscall: "connect", Err: syscall.Errno(wsaConnRefused)},
	}
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"上下文超时", context.DeadlineExceeded, "超时"},
		{"net.Error 超时", timeoutErr{}, "超时"},
		{"域名不存在", &net.DNSError{Err: "no such host", Name: "nope.invalid", IsNotFound: true}, "域名解析失败"},
		{"DNS 其它错误", &net.DNSError{Err: "server misbehaving", Name: "x.invalid"}, "DNS 查询失败"},
		{"连接被拒绝（Windows 的 10061）", refusedWin, "连接被拒绝"},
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

// timeoutErr 是一个只实现 net.Error 的超时错误（模拟 i/o timeout）。
type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }
