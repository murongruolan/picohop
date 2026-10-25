package proxy

import (
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Stats 是单条链路 / 单个上游的流量统计。
type Stats struct {
	Up        atomic.Int64 // 客户端 -> 目标（上传）
	Down      atomic.Int64 // 目标 -> 客户端（下载）
	Conns     atomic.Int64 // 当前活动连接数
	TotalConn atomic.Int64 // 累计连接数
	Errors    atomic.Int64 // 累计失败次数
}

// Add 把另一个统计累加进来。
func (s *Stats) Add(o *Stats) {
	s.Up.Add(o.Up.Load())
	s.Down.Add(o.Down.Load())
	s.TotalConn.Add(o.TotalConn.Load())
	s.Errors.Add(o.Errors.Load())
}

func (s *Stats) Reset() {
	s.Up.Store(0)
	s.Down.Store(0)
	s.TotalConn.Store(0)
	s.Errors.Store(0)
}

// SetReadDeadlineIfPossible 给实现了接口的连接设置读超时。
func setReadDeadline(c net.Conn, t time.Time) {
	if t.IsZero() {
		_ = c.SetReadDeadline(time.Time{})
		return
	}
	_ = c.SetReadDeadline(t)
}

// relayBuffers 双向中继使用的缓冲区大小。
const relayBuffers = 32 * 1024

// Relay 在 client 与 remote 之间做双向搬运。
//
// 关键细节：
//   - 每一方向独立 goroutine，任意一方向 EOF 时只对另一方向 CloseWrite()（半关闭），
//     这样"客户端发完了但还想继续收"（典型：HTTP 请求结束、响应还在来）不会被误杀；
//   - 两侧都结束后才真正关闭连接；
//   - idle > 0 时对读操作加空闲超时，避免死连接长期占用。
//
// Relay 双向中继，直到任一侧结束；返回 (上行字节, 下行字节)。
//
// 把字节数**返回**出去而不是另外包一层计数连接：这里的拷贝本来就是手动循环，
// 计数点已经有了（stats.Up/Down），顺手带回即可 —— 包一层反而会丢掉
// 底层的读写优化，还要多一次接口转换。
//
// 【计数必须边传边记，不能等连接结束再结算】
// 每个循环都是 `读一块 -> 立刻累加 -> 才去写`。理由有两层：
//
//  1. **可见性**：SSE / chunked / WebSocket 这类长连接可以持续几十分钟不关闭，
//     而"今日流量"与速率曲线是 statsLoop **每秒取一次增量**算出来的
//     （见 internal/app/stats.go 的 tickStats）。如果字节只在连接结束时才落账，
//     整条长连接在断开前对统计完全不可见 —— 用户看到的就是"用着挺快、数字不动"，
//     等到断开那一刻再一次性冒出一个尖峰。
//  2. **失败路径**：连接被取消、被写超时打断、客户端中途消失时，已经读出来
//     并交给对端的字节同样是真实传输量，必须计入。所以累加点在**读之后**、
//     写之前，而不是写在成功之后 —— 见下面两处调用顺序的注释。
//
// 【为什么不按字节加锁】累加单位是"一次 Read 返回的字节数"（relayBuffers = 32KiB
// 一块，实际多为 4KiB~32KiB），并且只走 atomic 加法。于是每秒的原子操作次数是
// 块数（几十到几万）而不是字节数，与原来完全一致；这里没有任何 mutex，
// 上行/下行两个 goroutine 也各写自己的计数器，不存在竞争。
func Relay(client, remote net.Conn, stats *Stats, idle time.Duration, live *ConnCounter) (up, down int64) {
	if stats != nil {
		stats.Conns.Add(1)
		stats.TotalConn.Add(1)
		defer stats.Conns.Add(-1)
	}

	if live == nil {
		live = &ConnCounter{}
	}

	var wg sync.WaitGroup
	wg.Add(2)

	// 上行：客户端 -> 目标
	go func() {
		defer wg.Done()
		buf := make([]byte, relayBuffers)
		for {
			setReadDeadline(client, idleDeadline(idle))
			n, err := client.Read(buf)
			if n > 0 {
				// 【累加必须在写之前】顺序是"读出来就算数"，理由见 Relay 顶部的
				// 第 2 条：写失败（写超时 / 连接被关 / 客户端中途消失）时已经读出的
				// 字节同样是真实传输量。写在成功之后会让这些字节全部消失 ——
				// 而那恰好就是"长连接被取消时统计没动"的成因之一。
				live.AddUp(int64(n))
				if stats != nil {
					stats.Up.Add(int64(n))
				}
				_ = remote.SetWriteDeadline(time.Now().Add(writeTimeout))
				if _, werr := remote.Write(buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		halfClose(remote)
	}()

	// 下行：目标 -> 客户端
	go func() {
		defer wg.Done()
		buf := make([]byte, relayBuffers)
		for {
			setReadDeadline(remote, idleDeadline(idle))
			n, err := remote.Read(buf)
			if n > 0 {
				// 与上行对称：读出来就记（见上）。把累加放在 client.Write 之后，
				// 就意味着"客户端一断开，这一整条下载的字节数全丢" ——
				// 大文件下到一半取消、SSE 断开重连都属于这一类。
				live.AddDown(int64(n))
				if stats != nil {
					stats.Down.Add(int64(n))
				}
				_ = client.SetWriteDeadline(time.Now().Add(writeTimeout))
				if _, werr := client.Write(buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		halfClose(client)
	}()

	wg.Wait()
	_ = client.Close()
	_ = remote.Close()
	return live.Up(), live.Down()
}

// writeTimeout 是单次写操作的兜底超时（正常情况下写不会阻塞）。
const writeTimeout = 60 * time.Second

func idleDeadline(idle time.Duration) time.Time {
	if idle <= 0 {
		return time.Time{}
	}
	return time.Now().Add(idle)
}

// halfClose 对 TCP 连接做半关闭；若不是 TCPConn 则忽略。
func halfClose(c net.Conn) {
	type closeWriter interface{ CloseWrite() error }
	if cw, ok := c.(closeWriter); ok {
		_ = cw.CloseWrite()
		return
	}
	// UDP 通道等非 TCP 实现无法半关闭，直接忽略（它们的生命周期由外层管理）。
}

// isClosedErr 判断错误是否只是"通道被正常关闭"。
func isClosedErr(err error) bool {
	if err == nil {
		return true
	}
	if err == io.EOF {
		return true
	}
	s := err.Error()
	return strings.Contains(s, "closed") || strings.Contains(s, "EOF") || strings.Contains(s, "reset")
}
