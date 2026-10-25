package tester

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 本文件锁死测速的**两道闸门**：字节上限（省流量）与采样窗口（省时间）。
//
// 【为什么两道都要有专门的用例】它们各自都能单独"看起来正常"：
//
//	只有时间闸门时，快链路上每个节点要跑掉"窗口 × 带宽"的流量 —— 按流量计费的
//	  订阅上，测几十个节点就是好几 GB（使用者实报的问题）；
//	只有字节闸门时，连得通但拉不动的节点会一直挂着，一次测速没有尽头。
//
// 而两道闸门"同时存在"最容易写错的地方是**分母**：字节闸门先到时窗口还剩好几秒，
// 分母若还是窗口长度，速度会被凭空除以一个大几倍的数字。所以第三个用例专门把
// "按实际用时算"这件事钉住 —— 它也是审查 #20 那条纪律在闸门下的延续。

// rangeAwareServer 起一个"老实实现 Range"的假测速服务器：客户端要多少字节就发
// 多少字节，并记录每一次请求的 Range 头。
//
// 【为什么要它会 Range，而不只是一个无限吐数据的 handler】真实 CDN 的
// `accept-ranges: bytes` 正是我们能靠 Range 省流量的前提。用它来断言两件事：
// 请求头确实带了 Range；服务端**只发了上限那么多**（这才是省流量，而不是
// "发完了我们自己丢掉"）。
func rangeAwareServer(t *testing.T, fileBytes int64) (*httptest.Server, *[]string, *int64) {
	t.Helper()
	var mu sync.Mutex
	ranges := make([]string, 0, 4)
	var served int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()

		w.Header().Set("Accept-Ranges", "bytes")
		from, to := int64(0), fileBytes-1
		if h := r.Header.Get("Range"); strings.HasPrefix(h, "bytes=0-") {
			if v, err := strconv.ParseInt(strings.TrimPrefix(h, "bytes=0-"), 10, 64); err == nil && v < to {
				to = v
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, fileBytes))
			w.Header().Set("Content-Length", strconv.FormatInt(to-from+1, 10))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.FormatInt(fileBytes, 10))
			w.WriteHeader(http.StatusOK)
		}

		chunk := make([]byte, 32*1024)
		for written := from; written <= to; {
			n := len(chunk)
			if rest := to - written + 1; rest < int64(n) {
				n = int(rest)
			}
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			atomic.AddInt64(&served, int64(n))
			written += int64(n)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &ranges, &served
}

// TestSpeedByteGateStopsAtLimitAndUsesRealElapsed 是字节闸门的核心用例：
// 服务端有一份远大于上限的文件（不老实遵守 Range，也就是最坏情况 —— 它无视
// Range 把整份都推过来），客户端必须只收上限那么多就停，并且**用实际用时**算速度。
//
// 【为什么故意让服务端无视 Range】这正是"Range 只是请求"的那一面：中间设备、
// 老源站都可能不认它。此时闸门退化成"读够就停"——省不下已经发出来的流量，
// 但绝不能把整份 100 MiB 都读进来。两种服务端行为都要能用，才算闸门可靠。
func TestSpeedByteGateStopsAtLimitAndUsesRealElapsed(t *testing.T) {
	const (
		limitMiB   = 2
		limitBytes = int64(limitMiB) * 1024 * 1024
		chunkPause = 50 * time.Millisecond
		chunkSize  = 256 * 1024
		// 服务端每块之间睡一下：这样"读完上限"要花好几块的时间，
		// 速度才有可算的分母，也才能和"窗口长度"拉开量级差。
		chunks = 40 // 40 × 256 KiB = 10 MiB，远大于 2 MiB 的上限
	)

	var served int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 无视 Range：永远回 200 + 整份大小（最坏情况）。
		w.Header().Set("Content-Length", strconv.Itoa(chunks*chunkSize))
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		buf := make([]byte, chunkSize)
		for i := 0; i < chunks; i++ {
			if _, err := w.Write(buf); err != nil {
				return // 客户端读够就断了连接，这里必然报错退出
			}
			atomic.AddInt64(&served, int64(chunkSize))
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(chunkPause)
		}
	}))
	defer srv.Close()

	// 窗口给得很大（30 秒），确保**是字节闸门先到**，不是时间闸门。
	start := time.Now()
	got, total, err := Speed(context.Background(), nil, srv.URL, 30, limitBytes, 10*time.Second)
	if err != nil {
		t.Fatalf("Speed: %v", err)
	}
	elapsed := time.Since(start)

	if total != limitBytes {
		t.Fatalf("下载字节数 = %d, want %d：字节上限没有生效", total, limitBytes)
	}
	if elapsed > 20*time.Second {
		t.Fatalf("用了 %v：这不可能只读了 2 MiB，八成是窗口/超时在起作用", elapsed)
	}

	// 分母必须是实际用时：2 MiB / (约 8 块 × 50ms ≈ 400ms) ≈ 5 MB/s 量级。
	// 若分母错用了窗口长度 30 秒，读数会是 0.07 MB/s 量级 —— 差两个数量级。
	wantApprox := float64(limitBytes) / (1024 * 1024) / (8 * chunkPause.Seconds())
	ratio := got / wantApprox
	if ratio < 0.2 || ratio > 5 {
		t.Fatalf("速度 %.3f MB/s，按实际用时的量级应在 %.3f MB/s 附近（比值 %.2f）："+
			"分母用错成窗口长度了（%d 秒）", got, wantApprox, ratio, 30)
	}
}

// TestSpeedByteGateUsesRangeHeader 钉死"字节上限是靠 Range 请求头实现的"。
//
// 【为什么必须是 Range，而不是"读够就断"】读够就断省的只是我们自己的内存与时间：
// 对端已经把那几十 MiB 推进了网络，流量照算。Range 是唯一能让**对端少发**的手段，
// 而"省流量"正是这道改动存在的理由。所以这里断言请求头逐字节正确。
//
// 顺带钉死边界写法：上限 N 字节对应 `bytes=0-<N-1>`（Range 是闭区间，写成 N
// 就会多要一个字节）。
func TestSpeedByteGateUsesRangeHeader(t *testing.T) {
	const fileBytes = 50 << 20
	srv, ranges, _ := rangeAwareServer(t, fileBytes)

	cases := []struct {
		name    string
		maxByte int64
		want    string
	}{
		{"1 MiB 上限", 1 << 20, "bytes=0-1048575"},
		{"20 MiB 上限（默认值）", 20 << 20, "bytes=0-20971519"},
		{"上限不是整数 MiB：末尾那个字节要算准", 3*1024*1024 + 1, "bytes=0-3145728"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := len(*ranges)
			if _, _, err := Speed(context.Background(), nil, srv.URL, 5, c.maxByte, 5*time.Second); err != nil {
				t.Fatalf("Speed: %v", err)
			}
			got := (*ranges)[before:]
			if len(got) != 1 {
				t.Fatalf("请求次数 = %d, want 1", len(got))
			}
			if got[0] != c.want {
				t.Errorf("Range = %q, want %q", got[0], c.want)
			}
		})
	}
}

// TestSpeedByteGateActuallySavesTraffic 断言"省流量"这件事真的发生在**服务端**：
// 上限 1 MiB 时服务端只发出 1 MiB，而不是把整份 50 MiB 推完、由我们丢掉。
func TestSpeedByteGateActuallySavesTraffic(t *testing.T) {
	const fileBytes = 50 << 20
	srv, _, served := rangeAwareServer(t, fileBytes)

	total, err := func() (int64, error) {
		_, t, e := Speed(context.Background(), nil, srv.URL, 5, 1<<20, 5*time.Second)
		return t, e
	}()
	if err != nil {
		t.Fatalf("Speed: %v", err)
	}
	if total != 1<<20 {
		t.Errorf("客户端收到 %d 字节, want %d", total, 1<<20)
	}
	if got := atomic.LoadInt64(served); got != 1<<20 {
		t.Errorf("服务端一共发出 %d 字节，want %d：Range 没生效，流量并没有省下来", got, 1<<20)
	}
}

// TestSpeedWindowGateStopsSlowLink 钉死"慢链路走时间闸门"：服务端限速、永远吐不完，
// 客户端必须在窗口到点时就停，并按**窗口长度**算速度。
//
// 它与上面那条构成一对：字节闸门管快链路、时间闸门管慢链路，两者都不能退化。
func TestSpeedWindowGateStopsSlowLink(t *testing.T) {
	const (
		chunkSize  = 64 * 1024
		chunkPause = 60 * time.Millisecond
	)

	var served int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 不写 Content-Length、不限量：这就是"永远吐不完"的测速大文件。
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		buf := make([]byte, chunkSize)
		for {
			if _, err := w.Write(buf); err != nil {
				return
			}
			atomic.AddInt64(&served, int64(chunkSize))
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(chunkPause)
		}
	}))
	defer srv.Close()

	const windowSecs = 2
	// 上限给 1 GiB（实际上到不了）：这条用例要验的是时间闸门。
	start := time.Now()
	got, total, err := Speed(context.Background(), nil, srv.URL, windowSecs, 1<<30, 5*time.Second)
	if err != nil {
		t.Fatalf("Speed: %v", err)
	}
	elapsed := time.Since(start)

	if total >= 1<<30 {
		t.Fatalf("下载了 %d 字节：字节上限没被当成 GiB 而是更小的单位？", total)
	}
	// 窗口 2 秒：总耗时应当在 2 秒出头（不能几秒都不停）。
	if elapsed > windowSecs*time.Second+2*time.Second {
		t.Fatalf("用了 %v，窗口 %d 秒没有生效", elapsed, windowSecs)
	}
	// 分母就是窗口长度：每 chunkPause 一块 chunkSize。
	wantApprox := float64(chunkSize*int64(windowSecs)*1000/int64(chunkPause/time.Millisecond)) / (1024 * 1024) / float64(windowSecs)
	ratio := got / wantApprox
	if ratio < 0.5 || ratio > 1.6 {
		t.Fatalf("速度 %.3f MB/s，按窗口内限速推算应在 %.3f MB/s 附近（比值 %.2f）",
			got, wantApprox, ratio)
	}
}

// TestSpeedNoGateFiresWhenFileIsSmall 钉死"两个上限都不触发"这条正常路径：
// 文件比上限小、也在窗口内读完 —— 走的是 EOF 出口，速度按"读完这份文件用了多久"算。
func TestSpeedNoGateFiresWhenFileIsSmall(t *testing.T) {
	const (
		fileBytes  = 3 << 20 // 3 MiB：比上限小
		chunkSize  = 256 << 10
		chunkPause = 50 * time.Millisecond
		chunks     = int(fileBytes / chunkSize) // 12 块
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(fileBytes))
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

	start := time.Now()
	// 上限 64 MiB（远大于文件）、窗口 30 秒（远大于下载时间）：两道闸门都不该触发。
	got, total, err := Speed(context.Background(), nil, srv.URL, 30, 64<<20, 10*time.Second)
	if err != nil {
		t.Fatalf("Speed: %v", err)
	}
	elapsed := time.Since(start)

	if total != fileBytes {
		t.Fatalf("下载字节数 = %d, want %d（文件自然读完，不该被任何闸门截断）", total, fileBytes)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("用了 %v：闸门在不该触发的时候触发了", elapsed)
	}
	// 分母是"读完这份文件"的实际耗时（约 (chunks-1) × chunkPause）。
	wantApprox := float64(fileBytes) / (1024 * 1024) / (float64(chunks-1) * chunkPause.Seconds())
	ratio := got / wantApprox
	if ratio < 0.4 || ratio > 2.5 {
		t.Fatalf("速度 %.3f MB/s，按实际传输推算应在 %.3f MB/s 附近（比值 %.2f）",
			got, wantApprox, ratio)
	}
}

// TestSpeedTinyLimitStillProducesSpeed 钉死"上限小到不整齐时也不会算出 0/负数"。
//
// 【为什么专门挑这个边界】上限换算成字节之后是任意正整数（例如 64 KiB），而分母是
// 实测的浮点秒数 —— 一旦写成整数秒或"窗口长度减用时"，很容易出现 elapsed <= 0
// 或把 total 整除成 0。这里把上限压到 64 KiB（读缓冲一整块都装不满，最早的那个
// 出口）确认它仍然给出一个正的、量级合理的结果。
func TestSpeedTinyLimitStillProducesSpeed(t *testing.T) {
	const limit = 64 << 10 // 64 KiB
	srv, _, _ := rangeAwareServer(t, 100<<20)

	got, total, err := Speed(context.Background(), nil, srv.URL, 5, limit, 5*time.Second)
	if err != nil {
		t.Fatalf("Speed: %v（上限 %d 字节）", err, limit)
	}
	if total != limit {
		t.Errorf("下载字节数 = %d, want %d", total, limit)
	}
	if got <= 0 {
		t.Errorf("速度 = %v，必须是一个正数（分母不能是 0 或负数）", got)
	}
	// 本地回环 64 KiB 是毫秒级的事：真值远大于 1 MB/s。
	// 若分母退化成了窗口长度 5 秒，读数只有 0.01 MB/s 量级。
	if got < 1 {
		t.Errorf("速度 %.4f MB/s 偏低得不合理：分母八成退化成了窗口长度", got)
	}
}

// TestSpeed416OnSmallFileRetriesWithoutRange 钉死"文件比上限还小时的回退"。
//
// 场景：用户把上限调到 50 MiB，测速地址指向一份 1 MiB 的测试文件 —— 服务端
// 按 RFC 回 416（Range Not Satisfiable）。这不是地址坏了，只是"文件本来就比
// 上限小"，此时应当去掉 Range 重新请求、把整份文件读完并算出速度。
//
// 【为什么这条不能少】少了它，上面那种配置就会变成"测速一律失败"，而失败的
// 错因（416）会被用户读成"节点坏了" —— 与之前那个 403 缺陷是同一类误读。
func TestSpeed416OnSmallFileRetriesWithoutRange(t *testing.T) {
	const fileBytes = 1 << 20
	var mu sync.Mutex
	var ranges []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Range")
		mu.Lock()
		ranges = append(ranges, h)
		mu.Unlock()

		w.Header().Set("Accept-Ranges", "bytes")
		if h != "" {
			// 上限超出文件长度：按规范拒绝。
			w.Header().Set("Content-Range", "bytes */"+strconv.Itoa(fileBytes))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(fileBytes))
		w.WriteHeader(http.StatusOK)
		buf := make([]byte, 64<<10)
		for written := 0; written < fileBytes; written += len(buf) {
			if _, err := w.Write(buf); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	got, total, err := Speed(context.Background(), nil, srv.URL, 5, 50<<20, 5*time.Second)
	if err != nil {
		t.Fatalf("文件比上限小时应当去掉 Range 重试，而不是报错：%v", err)
	}
	if total != fileBytes {
		t.Errorf("下载字节数 = %d, want %d", total, fileBytes)
	}
	if got <= 0 {
		t.Errorf("速度 = %v，必须为正", got)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{"bytes=0-52428799", ""}
	if len(ranges) != len(want) {
		t.Fatalf("请求次数 = %d（%q），want %d：应当先带 Range 被 416、再不带 Range 重试",
			len(ranges), ranges, len(want))
	}
	for i := range want {
		if ranges[i] != want[i] {
			t.Errorf("第 %d 次请求的 Range = %q, want %q", i+1, ranges[i], want[i])
		}
	}
}

// TestSpeedNoRangeHeaderWhenUnlimited 钉死"没有字节上限时绝不发 Range"。
//
// 【为什么这条也要有】有些老源站/中间设备见到 Range 就改行为（回 206、甚至拒绝）。
// 用户把上限关掉（maxBytes <= 0）时，请求必须与改动之前**逐字节一致** —— 否则
// 就是"改一个设置顺手把另一条路弄坏了"。
func TestSpeedNoRangeHeaderWhenUnlimited(t *testing.T) {
	const fileBytes = 1 << 20
	srv, ranges, _ := rangeAwareServer(t, fileBytes)

	if _, total, err := Speed(context.Background(), nil, srv.URL, 5, 0, 5*time.Second); err != nil {
		t.Fatalf("Speed: %v", err)
	} else if total != fileBytes {
		t.Errorf("下载字节数 = %d, want %d", total, fileBytes)
	}

	got := *ranges
	if len(got) != 1 {
		t.Fatalf("请求次数 = %d, want 1", len(got))
	}
	if got[0] != "" {
		t.Errorf("上限为 0（不限量）时不该带 Range，实际 %q", got[0])
	}
}
