// Package tester 提供节点的三种测试能力（对齐主流客户端的语义）：
//
//	TCPPing  —— "测试 TCP 延迟"：只对服务器地址做一次 TCP 连接，最快、最粗
//	RealPing —— "测试真连接延迟"：走完整代理链路做一次 HTTP 请求，最准
//	Speed    —— "测试速度"：走完整代理链路下载一段数据，算 MB/s
//
// 另外保留 FetchIP：链式代理这个场景里"出口 IP 到底是谁"是最有价值的诊断。
package tester

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// DialFunc 是测试需要的最小拨号能力（与 proxy.Front / proxy.Upstream 兼容）。
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// ------------------------------------------------------------------
// 失败原因的"可区分"
// ------------------------------------------------------------------

// StatusError 表示"测试地址用 HTTP 状态码拒绝了这次请求"。
//
// 【为什么要一个专门的类型，而不是 fmt.Errorf("HTTP %d")】调用方必须能分辨
// 这两种完全不同的失败：
//
//	4xx —— 请求**已经到达对端**、对端明确拒绝了它。网络是通的，问题出在
//	        "这个地址本身"，所以换一个地址重试是有意义的；
//	其它 —— 超时 / 连不上 / DNS / 5xx：可能是节点、可能是网络、也可能是对端，
//	        换地址只是碰运气。
//
// 判据写进类型（而不是在错误字符串里找 "403"），调用方用 errors.As 取，
// 既可靠又不怕文案改动。见 internal/app/test.go 的测速兜底。
type StatusError struct {
	Code   int    // HTTP 状态码
	Status string // 完整状态行，例如 "403 Forbidden"
	URL    string // 出问题的测试地址
}

func (e *StatusError) Error() string {
	status := strings.TrimSpace(e.Status)
	if status == "" {
		status = strconv.Itoa(e.Code)
	}
	if e.URL != "" {
		return fmt.Sprintf("测试地址 %s 返回 HTTP %s", e.URL, status)
	}
	return fmt.Sprintf("测试地址返回 HTTP %s", status)
}

// ClientError 为真表示 4xx：请求到达了对端并被它拒绝 —— "这个地址不可用"。
func (e *StatusError) ClientError() bool { return e.Code >= 400 && e.Code < 500 }

// IsClientStatusError 判断错误是不是"测试地址用 4xx 明确拒绝了这次请求"。
func IsClientStatusError(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.ClientError()
}

// statusErrorOf 在状态码 >= 400 时返回 StatusError（判据与改动前一致），
// 否则返回 nil 表示这次响应可以用。
func statusErrorOf(resp *http.Response, rawURL string) error {
	if resp.StatusCode < 400 {
		return nil
	}
	return &StatusError{Code: resp.StatusCode, Status: resp.Status, URL: rawURL}
}

// netFailReason 把网络层失败翻译成一句能区分的短说明。
//
// 【为什么非分不可】界面上这一格只有一个悬停提示。直接摊 Go 的原始错误串
// （`Get "https://…": dial tcp: lookup x: no such host`）用户得自己从里面找重点，
// 而这三类的处置动作完全不同：超时 → 换节点或加大超时；域名解析失败 → 查 DNS；
// 连接被拒绝 → 目标端口/地址写错了。分开之后一眼就能判断该改什么。
//
// 判据全部走类型/接口（net.Error、*net.DNSError、syscall.Errno），不去匹配
// 错误字符串 —— 文案会随 Go 版本与系统语言变，字符串匹配迟早失效。
func netFailReason(err error) string {
	if err == nil {
		return "未知原因"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "超时"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "超时"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return "域名解析失败"
		}
		return "DNS 查询失败"
	}
	if isConnRefused(err) {
		return "连接被拒绝"
	}
	return "连接失败"
}

// wsaConnRefused 是 Winsock 的 WSAECONNREFUSED（"目标计算机积极拒绝"）。
//
// 【为什么非要硬编码这个数字】Windows 上 Go 的 syscall.ECONNREFUSED 是 Go 自己
// "发明"的值（APPLICATION_ERROR+n，本机实测为 536870934），而 Winsock 真正返回的是
// 10061 —— 于是 errors.Is(err, syscall.ECONNREFUSED) 在 Windows 上恒为 false。
// 本机实测（本项目 Windows 环境）：
//
//	err  = dial tcp 127.0.0.1:8423: connectex: No connection could be made …
//	errors.Is(err, syscall.ECONNREFUSED) = false
//	syscall.Errno(err)                   = 10061
//
// 两边都认，才能在 Windows 与 Unix 上都把"连接被拒绝"和"其它连接失败"分开。
const wsaConnRefused = 10061

// isConnRefused 判断错误是不是"对端把连接明确拒掉了"（端口没在监听）。
func isConnRefused(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var errno syscall.Errno
	return errors.As(err, &errno) && uintptr(errno) == wsaConnRefused
}

// ------------------------------------------------------------------
// TCP 延迟
// ------------------------------------------------------------------

// TCPPing 对 host:port 建立一次 TCP 连接并返回耗时。
//
// 注意这是**不经代理**的直连测量：它回答的是"这台服务器在我这里
// TCP 握手要多久"，用来快速筛掉完全不可达的节点。
// 这正是主流客户端「测试 TCP 延迟」的行为。
func TCPPing(ctx context.Context, host string, port int, timeout time.Duration) (time.Duration, error) {
	if strings.TrimSpace(host) == "" {
		return 0, fmt.Errorf("服务器地址为空")
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	d := &net.Dialer{Timeout: timeout}
	start := time.Now()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	elapsed := time.Since(start)
	_ = conn.Close()
	return elapsed, nil
}

// ------------------------------------------------------------------
// 真连接延迟
// ------------------------------------------------------------------

// RealPingSample 是一次取样的明细。
//
// 【为什么要有它】使用者拿另一家客户端实测同一批节点：那边 480/195/470/181，
// 我们 371/398/382/400 —— 我们的数字"太平"，像是被某个固定开销主导。
// 只看总耗时没法区分两种截然不同的原因：
//   - 链路本身慢（网关远、测试地址远）→ 每份样本都慢，Dials 与 DialMs 不占大头；
//   - 每次取样都在重新建链（连接没复用）→ 后几份样本的 Dials=1，DialMs 很大，
//     于是"取最小值"根本没取到热连接，数字被建链拉平。
//
// DialMs 就是用来把这两种情况分开的。
type RealPingSample struct {
	// Elapsed 是请求发出到收到响应头的耗时（与 RealPing 的口径一致）。
	Elapsed time.Duration
	// Dials 是这次取样期间新建隧道的次数：0 = 复用了上一次的连接，1 = 又建了一条。
	Dials int
	// DialMs 是其中花在新建隧道上的时间（含前置与节点协议握手）。
	DialMs time.Duration
}

// DialSummary 把每次取样的建链情况压成一行，日志里一眼能看出"是不是每次都在建链"。
func DialSummary(samples []RealPingSample) string {
	parts := make([]string, 0, len(samples))
	for i, s := range samples {
		parts = append(parts, fmt.Sprintf("#%d 建链 %d 次/%d ms", i+1, s.Dials, s.DialMs.Milliseconds()))
	}
	return strings.Join(parts, "，")
}

// RealPing 经 dial 走完整链路请求 rawURL，返回 (最优样本耗时, 全部样本, 错误)。
//
// 【计时区间】起点在 client.Do 之前，终点在 client.Do 返回时 —— 即"请求发出到
// 收到响应头"。响应体在计时之外读掉。这一点比主流客户端更严：它的计时含响应体，
// 对 204 空响应的默认地址没有差别，但地址指向大响应时它的数字会包含下载时间。
//
// 【为什么要取样多次并取最小值】这是与主流客户端对齐的关键。它建一个 HTTP 客户端、
// 循环两次、取成功值里的最小者；因为**客户端只建一次、连接会复用**，第 2 次是在
// 已经建好的隧道里跑一个 HTTP 往返，所以它的"最小值"天生比单次冷连接小几倍。
// 只测一次的我们和它不是一个口径：同一个节点我们 1000ms、它 200ms，看着像我们慢。
//
// 【samples[0] 是冷连接】含建链（前置 + 节点协议握手）与 TLS，是"第一次点开网页"
// 的真实代价；取样次数为 1 时就只有它。调用方应当把它单独记进日志，别丢。
//
// attempts < 1 时按 1 次处理。全部样本都失败才返回错误；部分成功则用成功的那些。
func RealPingDetail(ctx context.Context, dial DialFunc, rawURL string, attempts int, timeout time.Duration) (time.Duration, []RealPingSample, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if attempts < 1 {
		attempts = 1
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	bound, err := targetDial(dial, rawURL)
	if err != nil {
		return 0, nil, err
	}
	// 建链计数：包在 targetDial 的产物外面。
	//
	// 【为什么不包在原始 dial 外面】targetDial 允许 dial 为 nil（表示直连），
	// 它内部才补一个默认拨号器；在外面直接调用 dial，nil 时会空指针崩溃
	// （单元测试就是这么传的，实测踩到）。包在 bound 外面同样能数到"每次新建
	// 隧道"，而且不改动任何原有语义。
	var dialCount, dialNanos atomic.Int64
	counted := func(ctx context.Context, network, addr string) (net.Conn, error) {
		start := time.Now()
		conn, err := bound(ctx, network, addr)
		dialNanos.Add(time.Since(start).Nanoseconds())
		dialCount.Add(1)
		return conn, err
	}
	client := newHTTPClient(counted, timeout)
	defer client.CloseIdleConnections()

	samples := make([]RealPingSample, 0, attempts)
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			// 样本之间的间隔不计时（主流客户端也是 100ms，同样在计时区间之外）。
			select {
			case <-ctx.Done():
				lastErr = ctx.Err()
			case <-time.After(sampleGap):
			}
			// 【break 必须写在 select 外面】写在 select 里只会跳出那个 select，
			// for 会继续跑完剩下的取样 —— 同一个坑本项目踩过（见 internal/app/test.go
			// 里那段 dispatch 注释），这里不重犯。
			if ctx.Err() != nil {
				break
			}
		}
		beforeCount, beforeNanos := dialCount.Load(), dialNanos.Load()
		d, err := realPingOnce(ctx, client, rawURL)
		if err != nil {
			lastErr = err
			continue
		}
		samples = append(samples, RealPingSample{
			Elapsed: d,
			Dials:   int(dialCount.Load() - beforeCount),
			DialMs:  time.Duration(dialNanos.Load() - beforeNanos),
		})
	}
	if len(samples) == 0 {
		if lastErr == nil {
			lastErr = fmt.Errorf("没有取到任何样本")
		}
		return 0, nil, lastErr
	}
	best := samples[0].Elapsed
	for _, s := range samples[1:] {
		if s.Elapsed < best {
			best = s.Elapsed
		}
	}
	return best, samples, nil
}

// RealPing 与 RealPingDetail 同口径，只返回耗时（给不需要建链明细的调用方用）。
func RealPing(ctx context.Context, dial DialFunc, rawURL string, attempts int, timeout time.Duration) (time.Duration, []time.Duration, error) {
	best, samples, err := RealPingDetail(ctx, dial, rawURL, attempts, timeout)
	if err != nil {
		return 0, nil, err
	}
	out := make([]time.Duration, 0, len(samples))
	for _, s := range samples {
		out = append(out, s.Elapsed)
	}
	return best, out, nil
}

// sampleGap 是两个取样之间的间隔（不计入耗时），与主流客户端的 100ms 间隔对齐。
const sampleGap = 100 * time.Millisecond

// realPingOnce 发一次请求，返回"到收到响应头"的耗时。
func realPingOnce(ctx context.Context, client *http.Client, rawURL string) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, fmt.Errorf("测试地址非法: %w", err)
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	elapsed := time.Since(start)
	// 读掉响应体是**为了连接能被复用**：Go 的 Transport 要求 body 读完并关闭才把
	// 连接放回池子，否则每次取样都新建连接，"取最小值"就退化成"取冷连接"，白改。
	// 上限 64 KiB 是防呆：地址被填成大文件时不能白白下载；超限的连接不会被复用
	// （后续样本退化成冷连接），但已经测出来的延迟不受影响。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if err := statusErrorOf(resp, rawURL); err != nil {
		return 0, err
	}
	return elapsed, nil
}

// ------------------------------------------------------------------
// 测速
// ------------------------------------------------------------------

// Speed 经 dial 下载 rawURL，最多采样 maxSeconds 秒、最多读 maxBytes 字节，
// 返回 (MB/s, 下载字节数)。
//
// 单位说明：1 MB = 1024*1024 字节。之所以不用 10^6，是为了和
// 这类工具界面上"MB/s"的口径一致。
//
// timeout 是**采样窗口开始之前**允许花掉的时间（建链、前置与节点协议握手、
// TLS、等响应头/首字节），不含采样窗口本身 —— 总预算是二者的和。
//
// 【为什么是两道闸门，而不是只要一道】它们兜住的是截然相反的两类节点：
//
//	时间闸门（maxSeconds）：兜"慢链路"。链路连得通但拉不动时，没有它就会一直
//	  等下去，一次测速变成无期限的连接占用。
//	字节闸门（maxBytes）：兜"快链路"。没有它，窗口内能拉多少拉多少 —— 窗口
//	  10 秒、链路 30 MB/s，一个节点就是 300 MB，按流量计费的订阅上测几十个
//	  节点等于白跑好几 GB（使用者实报）。
//
// 两道闸门同时存在，谁先到谁先停。maxBytes <= 0 表示不限字节（只有时间闸门）。
func Speed(ctx context.Context, dial DialFunc, rawURL string, maxSeconds int, maxBytes int64, timeout time.Duration) (float64, int64, error) {
	if maxSeconds <= 0 {
		maxSeconds = 8
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	window := time.Duration(maxSeconds) * time.Second
	ctx, cancel := context.WithTimeout(ctx, window+timeout)
	defer cancel()

	bound, err := targetDial(dial, rawURL)
	if err != nil {
		return 0, 0, err
	}
	// 【为什么客户端的整体超时是"窗口 + 建链预算"，而不是只给建链预算】
	// http.Client.Timeout 覆盖的是**整个请求**（含读 body），而测速的采样窗口
	// 只有在拿到第一个字节之后才开始。若把客户端超时设成建链预算（例如 15s），
	// 那么"建链花了 12 秒"的节点就只剩 3 秒采样窗口：分子不足、分母也小，
	// 速度被系统性低估，甚至直接误报超时 —— 而这恰恰是跨境慢链路的常态。
	// 总预算统一交给 ctx（同样是 窗口+预算），客户端这一层不再另设更小的上限。
	client := newHTTPClient(bound, window+timeout)
	defer client.CloseIdleConnections()

	// 字节闸门靠 Range 请求实现：先只申请需要的那么多字节。
	//
	// 【为什么不靠"读够了就断开"】那样对端已经把这几十 MiB 推进了网络，流量
	// 照算不误，而我们要省的正是流量。Range 让对端**只发**上限那么多。
	req, err := newSpeedRequest(ctx, rawURL, maxBytes)
	if err != nil {
		return 0, 0, err
	}

	resp, err := client.Do(req)
	if err != nil {
		// 带上可区分的原因（超时 / 域名解析失败 / 连接被拒绝 / 连接失败）：
		// 界面上只有一个悬停提示，用户得从中看出该改地址、查 DNS 还是换节点。
		return 0, 0, fmt.Errorf("请求测速地址失败（%s）：%w", netFailReason(err), err)
	}
	// 【416 要重来一次】Range 超出文件长度时对端用 416 明确拒绝。这不代表地址
	// 坏了，只代表"这个文件比上限还小"（例如上限调成了 50 MiB，而用户把地址改成
	// 一条 1 MiB 的测试文件）。此时去掉 Range 重新请求：文件本来就比上限小，
	// 整份下完也不会越过闸门。只重试一次，且只在带过 Range 时才可能发生。
	//
	// 【为什么不担心"这次把整份下完"】416 的前提就是 Content-Range 里报的文件
	// 总长小于上限，所以整份读完也仍然在上限之内 —— 这条路径不会多花流量。
	// 若中途失败（例如 Range 被中间设备剥掉、又碰上一次 416）就如实报错，
	// 由 app 层用默认地址兜底一次，这里不反复重试。
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && maxBytes > 0 {
		// 先把这条响应收干净（连接才能复用），再重新申请。
		drainAndClose(resp)
		retryReq, rerr := newSpeedRequest(ctx, rawURL, 0)
		if rerr != nil {
			return 0, 0, rerr
		}
		resp, err = client.Do(retryReq)
		if err != nil {
			return 0, 0, fmt.Errorf("请求测速地址失败（%s）：%w", netFailReason(err), err)
		}
	}
	defer resp.Body.Close()
	if err := statusErrorOf(resp, rawURL); err != nil {
		return 0, 0, err
	}

	// 【字节闸门可能被对端无视】Range 只是"请求"，200 就说明对端给了整份文件
	// （不认 Range、或中间设备把它剥掉了）。这时只能自己读够就停 —— 虽然省不
	// 下已发出来的流量，但至少不会把 100 MiB 全拖进内存/带宽，闸门仍然成立。
	// 注意 200 时绝不能按"文件只有 maxBytes 大"来自我安慰：真实文件长度未知。
	body := io.Reader(resp.Body)
	if maxBytes > 0 {
		body = io.LimitReader(resp.Body, maxBytes)
	}

	// 只采样 maxSeconds 秒，时间到就主动断开 —— 测速地址通常是 100MB 的大文件，
	// 不掐断会把用户的流量白跑掉。
	//
	// 【为什么计时起点放在这里，而不是 client.Do 之前】分子（total）只是下面这个
	// 窗口里读到的字节：建链、TLS 握手、等响应头这些时间里**一个字节都不计入**。
	// 如果分母从 client.Do 之前起算，就等于把这些"零字节的时间"也摊进了速度里，
	// 节点被系统性低估 —— 建链/首字节越慢（跨洲节点、TLS 握手慢）低估越狠，
	// 几倍的差距都出现过。所以计时起点和采样窗口必须共用同一个 now，
	// 让分子分母都只覆盖真正的传输窗口（审查 #20）。
	// 别再把它挪回 client.Do 之前 —— 而且字节闸门先到时更要靠它：
	// 那时窗口还剩好几秒，分母若用窗口长度（maxSeconds），速度会被凭空除以
	// 一个比实际传输时间大几倍的数字（10 秒的窗口里只传了 1 秒 → 读数只有
	// 真值的十分之一）。
	windowStart := time.Now()
	deadline := windowStart.Add(window)
	buf := make([]byte, 64*1024)
	var total int64
	// loopStart 与 windowStart 的区别就是"首字节之前的等待"：windowStart 到
	// loopStart 之间可能已经过了一段（对端把 body 一次性写完、等我们开始读），
	// 那段不该进分母。两者在慢链路上几乎同时，只在"极小文件 + 极快链路"上分得开。
	loopStart := windowStart
	for {
		if time.Now().After(deadline) {
			break
		}
		if total == 0 {
			// 第一次读到数据之后就把计时起点钉死在"真正的传输开始"。
			// 放在读之前取：这样第一块的网络耗时也算得进去。
			loopStart = time.Now()
		}
		n, rerr := body.Read(buf)
		if n > 0 {
			total += int64(n)
		}
		if rerr != nil {
			// LimitReader 读满上限后返回 EOF：这就是"字节闸门先到"，
			// 与"文件自然读完"走同一个出口（两者都该正常算出速度）。
			if rerr == io.EOF {
				break
			}
			if total == 0 {
				return 0, 0, fmt.Errorf("读取测速响应失败（%s）：%w", netFailReason(rerr), rerr)
			}
			break
		}
	}
	// 分母是**实际用时**，不是窗口长度：
	//   - 窗口先到（慢链路）→ 约等于 maxSeconds；
	//   - 字节先到（快链路）→ 只有"读完上限字节"的那一小段时间，通常远小于窗口；
	//   - 文件读完        → 全文下载耗时。
	// 三种情形下"字节数 ÷ 这个时间"都是同一件事：真正的传输速率。
	elapsed := time.Since(loopStart).Seconds()
	// 【为什么要有这个下限】Windows 上系统计时器的粒度是 15.6ms（本机实测：
	// 一次 64 KiB 的回环下载读完后 time.Since 正好是 0），于是"字节数 ÷ 0"
	// 这类退化会直接落到下面那个 elapsed <= 0 的分支，把一次成功的下载报成
	// "没有返回任何数据" —— 本机回归用例正是这么红了第一次。
	//
	// 下限只会**低估**速度（时间只能往大取），不会凭空抬高，选择上是保守的。
	// 它只在"不到 1 毫秒就读完"时才生效：那种情况下真实速率至少是"总字节 ÷
	// 1ms"，报出来的数依然成立，只是不再假装自己量到了微秒级的传输时间。
	const minElapsed = float64(time.Millisecond) / float64(time.Second)
	if elapsed < minElapsed {
		elapsed = minElapsed
	}
	if elapsed <= 0 || total == 0 {
		// 服务器接受了请求却一个字节都没发（或窗口小到量不出）。这不是网络层
		// 错误，但同样要能区分出来 —— 它指向"换一个测速地址"，而不是"节点不通"。
		return 0, 0, fmt.Errorf("测试地址 %s 在 %d 秒的采样窗口内没有返回任何数据", rawURL, maxSeconds)
	}
	mbps := float64(total) / (1024 * 1024) / elapsed
	return mbps, total, nil
}

// newSpeedRequest 造一次测速请求：maxBytes > 0 时用 Range 只申请这么多字节。
//
// 【为什么是 Range 而不是普通的 GET + 计数】Range 是唯一能**让对端少发**的手段。
// 自己读够就断，省下的只是我们的内存与时间，对端的字节已经上路、流量已经计了。
func newSpeedRequest(ctx context.Context, rawURL string, maxBytes int64) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("测速地址非法: %w", err)
	}
	if maxBytes > 0 {
		// Range 是闭区间：bytes=0-<N-1> 正好是 N 个字节。
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", maxBytes-1))
	}
	return req, nil
}

// drainAndClose 把一条不打算再读的响应收干净并关闭。
//
// 【为什么要收】Go 的 Transport 只有在 body 读完并关闭之后才会把连接放回池子；
// 直接 Close 会掐掉连接，紧随其后的重试就得重新建链（跨境节点上就是几百毫秒
// 到几秒）。这里给一个小上限：416 的 body 本来就该是空的。
func drainAndClose(resp *http.Response) {
	if resp == nil || resp.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4*1024))
	_ = resp.Body.Close()
}

// ------------------------------------------------------------------
// 出口 IP
// ------------------------------------------------------------------

// Result 是一次出口 IP 探测的结果。
type Result struct {
	OK        bool
	IP        string
	Latency   time.Duration
	Via       string
	Err       error
	Elapsed   time.Duration
	Timestamp time.Time
}

// String 返回一行可读结果。
func (r Result) String() string {
	if !r.OK {
		return fmt.Sprintf("失败：%v", r.Err)
	}
	return fmt.Sprintf("%s（%d ms）", r.IP, r.Latency.Milliseconds())
}

var ipRe = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)

// FetchIP 通过指定的拨号函数访问 rawURL 并解析出出口 IP。
func FetchIP(ctx context.Context, dial DialFunc, rawURL, via string) Result {
	res := Result{Via: via, Timestamp: time.Now()}
	if rawURL == "" {
		rawURL = "https://api.ipify.org?format=json"
	}
	bound, err := targetDial(dial, rawURL)
	if err != nil {
		res.Err = err
		return res
	}
	client := newHTTPClient(bound, 25*time.Second)
	defer client.CloseIdleConnections()

	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		res.Err = err
		return res
	}
	resp, err := client.Do(req)
	if err != nil {
		res.Elapsed = time.Since(start)
		res.Err = err
		return res
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	res.Elapsed = time.Since(start)
	if err != nil {
		res.Err = err
		return res
	}
	if resp.StatusCode != http.StatusOK {
		res.Err = fmt.Errorf("HTTP %d", resp.StatusCode)
		return res
	}
	res.IP = ExtractIP(string(body))
	if res.IP == "" {
		res.Err = fmt.Errorf("无法从响应中解析出出口 IP：%s", truncate(string(body), 120))
		return res
	}
	res.Latency = res.Elapsed
	res.OK = true
	return res
}

// ExtractIP 支持 api.ipify.org 的 JSON 形式与纯文本形式。
func ExtractIP(body string) string {
	trimmed := strings.TrimSpace(body)
	var payload struct {
		IP     string `json:"ip"`
		Origin string `json:"origin"`
		Query  string `json:"query"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
		for _, v := range []string{payload.IP, payload.Origin, payload.Query} {
			if ip := firstIP(v); ip != "" {
				return ip
			}
		}
	}
	return firstIP(trimmed)
}

func firstIP(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if net.ParseIP(s) != nil {
		return s
	}
	if m := ipRe.FindString(s); m != "" {
		return m
	}
	return ""
}

// Compare 判断链路出口与前置出口是否不同（即链式代理是否真的生效）。
func Compare(front, chain Result) string {
	if !front.OK || !chain.OK {
		return "无法比较：至少有一侧测试失败"
	}
	if front.IP == chain.IP {
		return fmt.Sprintf("⚠️ 链路出口 IP 与前置出口 IP 相同（%s），流量没有真正走后面的出口", chain.IP)
	}
	return fmt.Sprintf("✅ 链式代理生效：前置 %s → 出口 %s", front.IP, chain.IP)
}

// ------------------------------------------------------------------
// 内部工具
// ------------------------------------------------------------------

// newHTTPClient 造一个"所有连接都走 dial"的 HTTP 客户端。
//
// dial 必须是已经绑定好目标的函数（见 targetDial）。
func newHTTPClient(dial DialFunc, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			// 【为什么这里是 false】真连接延迟要**复用连接**取多次样本：第 1 次是冷连接
			// （建链 + 协议握手 + TLS），第 2 次起在同一个已经建好的隧道里跑，量到的是
			// "隧道建好之后一次 HTTP 往返"。主流客户端就是这么量的（建一个 HTTP 客户端、
			// 循环两次取最小值）。关掉复用会让同一个节点比它高出几倍，用户会以为是我们
			// 慢 —— 所以别把它改回 true。
			DisableKeepAlives: false,
			DialContext:       dial,
			TLSClientConfig:   &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
}

// targetDial 把一个"能连到任意地址"的拨号函数，绑定成"只连 rawURL 那个目标"的函数。
//
// 为什么必须绕这一下：http.Transport 交给 DialContext 的 addr 可能已经被
// 本地解析成 IP 了，而代理场景下我们要的是**把域名交给远端出口去解析**。
// 所以这里统一用 URL 里原始的 host:port，忽略 Transport 传来的地址。
func targetDial(dial DialFunc, rawURL string) (DialFunc, error) {
	hostPort, err := hostPortOf(rawURL)
	if err != nil {
		return nil, err
	}
	if dial == nil {
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			d := &net.Dialer{Timeout: 15 * time.Second}
			return d.DialContext(ctx, network, addr)
		}
	}
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return dial(ctx, network, hostPort)
	}, nil
}

// hostPortOf 从 URL 里取出 host:port，缺端口时按 scheme 补 443/80。
func hostPortOf(rawURL string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("测试地址非法: %w", err)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("测试地址缺少主机名: %q", rawURL)
	}
	port := 443
	if u.Scheme == "http" {
		port = 80
	}
	if ps := u.Port(); ps != "" {
		if v, perr := strconv.Atoi(ps); perr == nil {
			port = v
		}
	}
	return net.JoinHostPort(u.Hostname(), strconv.Itoa(port)), nil
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
