package app

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// ------------------------------------------------------------------
// 日志文件的按大小轮转
// ------------------------------------------------------------------
//
// 【为什么按大小，而不是像同类项目那样按天分文件】日志量由**连接条数**驱动：
// 某个程序疯狂重连、或者界面不停地产生流水，都能在几分钟里写出几十 MB；反过来，
// 挂机一整天可能只写十几行。按天分文件只保证"单个文件别太大"，挡不住总量 ——
// 用户真正在意的是 data\ 别把磁盘吃掉。所以这里按大小轮转，再用配置里的
// LogMaxMiB 兜住总量。
//
// 【为什么是"改名"而不是"截断当前文件"】截断会**丢掉**刚刚那一段日志 ——
// 出问题时恰恰最需要它。改名（picohop.log → picohop-<时间戳>.log）把旧内容
// 完整保留成另一个文件，再新建一个空的 picohop.log 继续写，一行都不丢。
//
// 【Windows 上的坑】改名要求"没有别的句柄开着这个文件"。我们自己那个写句柄
// 必须先关掉再挪走、挪成功后重新打开 —— 这就是 rotateLocked 里那个
// "先 Close 再挪走再 OpenFile" 顺序的来由。任何一步失败都不 panic、不返回
// 错误给调用方：日志是**旁路设施**，它坏掉绝不能影响代理转发
// （所以下面的错误只写 stderr 一条，见 logSink.warn）。

const (
	// logRotateMiB 是"1 MiB"的字节数，参与 logRotateBytes 的换算。
	logRotateMiB = 1024 * 1024

	// logRotateBytesMiB 是**规则上**单个轮转文件占多少 MiB。
	//
	// 【为什么与 logRotateBytes 分开写】logRotateBytes 是"实现用的字节阈值"，
	// 单测会把它临时改小；而"保留几个轮转文件"这个**规则**说的是
	// "总量上限 ÷ 单文件上限"，除数必须是 4 这个业务常量，不能是测试里的临时值 ——
	// 否则上限改成 256 字节时会算出"保留 81920 份"，规则就永远测不出来了。
	// 生产默认下 4 * logRotateMiB 与它一致，见 TestLogRotateByteDefaults。
	logRotateBytesMiB = 4

	// logFileName 是"当前正在写"的日志文件名。
	logFileName = "picohop.log"
	// logRotatedPrefix / logRotatedSuffix 圈定轮转文件的名字，例如
	// picohop-20261025-120814.log。
	//
	// 【名字里为什么带时间戳、且用这个格式】时间戳是给用户看的（"这条日志大概是
	// 什么时候的"）；格式选 "20060102-150405" 是为了让字典序 == 时间序 ——
	// 在资源管理器里按名字排序就是按时间排序，清理逻辑也能直接按名字排。
	logRotatedPrefix = "picohop-"
	logRotatedSuffix = ".log"

	// logNameTimeLayout 是轮转文件里的时间戳格式（本地时间）。
	//
	// 【为什么带纳秒】只到秒的话，"同一秒内轮转两次"会把两份日志压成同一个名字，
	// 而改名（或任何"挪过去"的动作）在撞名时是**覆盖**语义 —— 那等于把刚攒下的
	// 日志删了。加纳秒既能保证名字唯一，又仍然满足"字典序 == 时间序"。
	//   例：picohop-20261025-120814.123456789.log
	logNameTimeLayout = "20060102-150405.000000000"

	// logRotateNameRetries 是撞名时最多试几个带序号的后缀。
	// 【什么时候会撞名】时钟粒度不够细（Windows 上 time.Now() 的实际粒度约 0.5ms，
	// 同一毫秒内连续轮转就会拿到同一个时间戳）、时钟被回拨、
	// 或上一次轮转留下了同名文件。见 moveToRotatedLocked。
	logRotateNameRetries = 100

	// logStartupMaxAge 是启动清理只删"比这还旧"的轮转文件。
	//
	// 【为什么是 7 天】轮转文件是出问题之后回头查用的，回头查一般就在最近几天；
	// 7 天足够覆盖"上周某天开始不对劲"这种最常见的排查窗口，又不会让磁盘里攒下
	// 一堆早已没人看的旧日志。它与 LogMaxMiB 是**两道独立的闸**：大小上限防
	// "一天写爆"，时间上限防"长期慢慢攒满"。
	logStartupMaxAge = 7 * 24 * time.Hour
)

// logRotateBytes 是单个日志文件的大小上限（4 MiB）。
//
// 【为什么是这个数】它要足够大，让"一天几百行"这种正常使用几乎不会轮转
// （每轮转一次，用户就要多到一个文件里去找上下文）；又要足够小，让总量上限
// 20 MiB 能真的兜住磁盘占用。4 MiB 配上默认的 LogMaxMiB=20，正好是
// "1 个当前文件 + 4 个轮转文件"（见 config.DefaultLogMaxMiB）。
//
// 它是**变量**而不是常量，是为了让单测能临时改小（例如 200 字节）来触发轮转，
// 不必真往磁盘写 4 MiB。生产默认值就是 4 MiB（见 TestLogRotateByteDefaults）。
var logRotateBytes int64 = logRotateBytesMiB * logRotateMiB

// logSink 负责把日志写进 picohop.log，并在必要时轮转、清理。
//
// 【为什么把"写文件"从 App 里抽出来】App.Logf 那条路径要同时做三件事：写文件、
// 判断该不该轮转、按上限删旧文件。三件事都要碰同一个文件句柄，给它们一个共同的锁
// （本结构体的 mu）比在 App 上再加一把锁更清楚，也避免"App 的锁"与"文件句柄"
// 互相牵制（App.Logf 有可能在持有 App.mu 的路径上被调用）。
type logSink struct {
	mu   sync.Mutex
	path string // 当前文件路径（空 = 打不开文件，退化到 stderr）
	file *os.File
	size int64        // 当前文件已写字节数（只在 mu 内读写）
	keep func() int   // 返回"轮转文件最多留几个"（现取配置，便于设置改完立刻生效）
	warn func(string) // 出问题时记一条（默认 stderr）
}

// newLogSink 打开日志文件；失败时返回一个只写 stderr 的退化 sink。
//
// 【失败为什么不报错、只退化】data\ 可能被指到没有权限或只读的位置，而日志不是
// 应用的必需品：代理该转发还是要转发。把句柄置空、往 stderr 写一条，
// 比让整个程序起不来、或者让每一次写日志都去试探一遍文件系统要好。
func newLogSink(path string, keep func() int) *logSink {
	s := &logSink{
		path: path,
		keep: keep,
		warn: func(msg string) { _, _ = fmt.Fprintln(os.Stderr, "picohop 日志：", msg) },
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		s.path = ""
		s.warn(fmt.Sprintf("打不开日志文件 %s（%v）：本次运行只写控制台", path, err))
		return s
	}
	s.file = f
	if st, err := f.Stat(); err == nil {
		s.size = st.Size()
	}
	return s
}

// Write 实现 io.Writer，供 log.Logger 使用。
//
// 【为什么要包一层 Writer，而不是换掉 log.Logger】log.Logger 一旦建立就攥着
// 那个 io.Writer 不放；轮转时我们要换的是**文件句柄**（同一个 Writer 里的字段），
// 而不是换 logger。包一层就能做到"logger 不动、句柄换掉"，App 那边也就只需要
// 持有 log.Logger 一个字段。
func (s *logSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// 超上限就轮转。判断放在**写之前**：这样每个文件最终都不会远超上限
	// （最多超出一行的长度），也不会出现"先写出一个巨大的单文件再补救"。
	//
	// 【LogMaxMiB == 0 时完全不轮转】配置把 0 定义为"不清理日志"，而轮转本身
	// 也算一种清理（它决定了旧日志被切成几份、被谁管）。用户要的是"全留着"，
	// 那就一个文件一直追加下去 —— 也免得出现"轮转了几十份、却因为不清理而全部
	// 堆在 data\ 里"，那比不轮转更糟。
	if s.rotateAllowed() && s.size+int64(len(p)) > logRotateBytes {
		s.rotateLocked()
	}

	if s.file == nil {
		// 退化路径：文件打不开时不吞日志，写到 stderr。
		// 这里不返回 error：返回了 log.Logger 也只是在内部记一笔，反而更隐蔽。
		_, _ = os.Stderr.Write(p)
		return len(p), nil
	}
	n, err := s.file.Write(p)
	s.size += int64(n)
	if err != nil {
		// 磁盘满、句柄失效等：关掉句柄改走 stderr，免得每一行都去撞一次同一个错误。
		s.warn(fmt.Sprintf("写日志文件失败（%v）：本次运行改为只写控制台", err))
		_ = s.file.Close()
		s.file = nil
		s.path = ""
	}
	// 永远报告"全写成功"：日志失败不该改变调用方的行为（log 包会把它当写失败处理）。
	return len(p), nil
}

// close 关闭当前文件句柄。App.Close 调它。
func (s *logSink) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
}

// rotateLocked 把当前文件改名为轮转文件，并重新打开一个新的空文件。
// 调用方必须持有 s.mu。
//
// 顺序是**关句柄 → 挪走 → 新建**，三步都是必须的：
//   - 先关句柄：Windows 上文件被自己占用着改名会直接失败（共享冲突）；
//   - 挪走在"新建"之前：先把旧内容移走，再新建同名文件，顺序反了会把刚新建的
//     空文件当成"旧日志"挪走；
//   - 最后重新打开：接下来的日志继续写进新的 picohop.log。
//
// 任何一步失败都**保持可用状态继续写**（宁可继续往旧文件里追加，也不能丢日志、
// 更不能让"写日志"变成会失败的操作）。
func (s *logSink) rotateLocked() {
	if s.file == nil {
		return
	}
	// 先关自己的句柄 —— Windows 下这是改名成功的前提。
	if err := s.file.Close(); err != nil {
		// 关不掉干脆别改名：保留句柄继续写，总比"改名失败、句柄还坏了"强。
		s.warn(fmt.Sprintf("轮转前关闭日志失败（%v）：继续追加当前文件", err))
		return
	}
	s.file = nil

	renamed := false
	if _, err := s.moveToRotatedLocked(); err != nil {
		s.warn(fmt.Sprintf("轮转日志失败（%s 改名出错：%v）：继续追加当前文件", filepath.Base(s.path), err))
	} else {
		renamed = true
	}

	// 无论改名成没成，都要把当前文件重新打开 —— 它是唯一的写入目标。
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		// 连文件都开不了：退回 stderr，应用照常跑。
		s.warn(fmt.Sprintf("轮转后重新打开日志失败（%v）：本次运行改为只写控制台", err))
		s.file = nil
		s.path = ""
		return
	}
	s.file = f

	if !renamed {
		// 改名没成功，旧内容还在这个文件里：把计数重新对齐到真实大小。
		// 【为什么必须对齐】不对齐的话 size 会一直大于上限，于是**每写一行都试
		// 一次轮转**（每次都失败、每次都记一条 stderr），日志目录不可写时会刷屏。
		if st, err := f.Stat(); err == nil {
			s.size = st.Size()
		}
		return
	}
	s.size = 0
	// 轮转成功后按上限清理旧文件。失败只记一条 stderr（见 cleanRotatedLocked）。
	s.cleanRotatedLocked()
}

// moveToRotatedLocked 把当前文件挪成一份轮转日志，返回落地后的路径。
// 调用方持有 s.mu，且**已经关掉写句柄**（Windows 上文件被自己占用着改不了名）。
//
// 【为什么是"直接试、撞了换下一个"而不是"先探测哪个名字空着"】
// 探测（os.Stat 判存在）与真正的挪动之间有时间窗，两个动作不是原子的；
// 更关键的是**时钟并不保证足够细**：这台机器上 time.Now() 的实际粒度约 0.5ms，
// 连续取两次常常拿到同一个纳秒值。于是"探测一次就挪"在密集轮转时必然撞名。
//
// 这里的做法是：选一个候选名字，用 moveNoReplace 去试；失败就分两种情况 ——
// "目标已存在"（撞名）换下一个候选重试，"文件系统不支持硬链接"才走
// moveFallbackHook 兜底。这样"撞名"永远不会变成覆盖，也就不可能丢日志。
func (s *logSink) moveToRotatedLocked() (string, error) {
	if s.path == "" {
		return "", errors.New("日志路径为空")
	}
	var lastErr error
	for i := 0; i < logRotateNameRetries; i++ {
		target := s.rotatedNameLocked(i)
		err := moveNoReplace(s.path, target)
		if err == nil {
			return target, nil
		}
		lastErr = err
		// 目标已存在 = 名字撞了：换下一个候选。
		if _, statErr := os.Stat(target); statErr == nil {
			continue
		}
		// 目标并不存在、链接却失败：这才可能是"文件系统不支持硬链接"
		// （FAT/exFAT、某些网络盘、部分沙箱）。这时退到 Rename 兜底，
		// 代价是失去了"目标存在就失败"的保护 —— 但至少日志还在往前走。
		if err := moveFallbackHook(s.path, target); err != nil {
			lastErr = err
			continue
		}
		return target, nil
	}
	if lastErr == nil {
		lastErr = errors.New("找不到可用的轮转文件名")
	}
	return "", lastErr
}

// rotatedNameLocked 造第 n 个候选轮转文件名（n == 0 就是"不带序号"的那个）。
//
// 【时间戳为什么带纳秒】只精确到秒的话，"同一秒内轮转两次"是常态，而改名撞名
// 是覆盖语义 —— 那等于把以前那份日志删了，正好违反"轮转是为了不丢日志"这个前提。
// 带上纳秒后，实际撞名只可能发生在"时钟粒度不够细"（见 moveToRotatedLocked）
// 或"上一次改名失败留下了同名文件"时，那些情况由序号兜住。
// 【为什么仍然要序号】名字里带纳秒**不等于**唯一：Windows 上 time.Now() 的
// 实际粒度约 0.5ms，同一毫秒内连续轮转就会拿到同一个值。序号是真正的兜底。
func (s *logSink) rotatedNameLocked(n int) string {
	base := logRotatedPrefix + time.Now().Format(logNameTimeLayout)
	if n > 0 {
		base += fmt.Sprintf("-%d", n)
	}
	return filepath.Join(filepath.Dir(s.path), base+logRotatedSuffix)
}

// rotateAllowed 返回"现在允许轮转吗"。
//
// 唯一的判据是配置：LogMaxMiB <= 0（0 是合法取值 = 不清理）时完全不轮转，
// 见 Write 里的注释。
func (s *logSink) rotateAllowed() bool {
	if s.file == nil {
		return false
	}
	if s.keep == nil {
		return true
	}
	return s.keep() > 0
}

// moveNoReplace 把 src 挪到 dst，**绝不覆盖已存在的 dst**。
//
// 【为什么不用 os.Rename】它不带"目标已存在就失败"的选项：Windows 上 MoveFile
// 会直接把目标文件**替换掉**。万一文件名撞了（时钟粒度的坑、或时钟被回拨），
// 覆盖就意味着那份旧日志永远没了 —— 而轮转的全部意义就是"不丢日志"。
//
// 所以这里用 os.Link + os.Remove 自己实现这个语义：链接在目标已存在时会失败，
// 于是"撞名"变成一次可重试的错误，而不是一次静默的数据丢失。
//
// 【为什么不退回 Rename】正常路径下 Link 在同目录内一定可用（NTFS/APFS/ext4
// 都支持）；它失败基本就意味着**目标已经存在**，而这时退回 Rename 正是会覆盖的
// 那条路。宁可这次轮转不做（继续往当前文件追加，一行不丢），也不冒删掉旧日志的
// 风险。真正的兜底是"文件系统压根不支持硬链接"——那由调用方通过
// moveNoReplaceHook / moveFallbackHook 处理（见 moveToRotatedLocked）。
//
// 做成变量是为了让单测能注入"不支持硬链接"与"移动一律失败"两种实现，
// 去覆盖降级路径（生产默认就是下面这个实现）。
var moveNoReplaceHook = func(src, dst string) error {
	if err := os.Link(src, dst); err != nil {
		return err
	}
	// 链接已经建立（dst 有了同一份内容），这时删 src 是安全的：
	// 即使这里失败，也只是多一个同名硬链接，日志内容仍在。
	return os.Remove(src)
}

// moveNoReplace 是 moveNoReplaceHook 的调用入口（单测里换掉的是那个变量）。
func moveNoReplace(src, dst string) error { return moveNoReplaceHook(src, dst) }

// moveFallbackHook 只在**硬链接不可用**时被调用，用来完成这次轮转。
//
// 默认实现是 os.Rename —— 它是内核级的移动，代价最小；缺点是不检查目标是否
// 已存在（会覆盖）。所以它只在 Link 明确报"不支持"时走，而不是在 Link 报
// "目标已存在"时走，后者由 moveToRotatedLocked 换名字重试。
//
// 做成变量是为了让单测能注入一个"总是失败"的实现，去覆盖降级路径。
var moveFallbackHook = os.Rename

// cleanRotatedLocked 按 LogMaxMiB 的总量上限删除最旧的轮转文件。
//
// 规则：keep = max(1, LogMaxMiB / 4)，也就是"总量上限 ÷ 单文件上限"——
// 4 就是 logRotateBytesMiB（单个轮转文件最多占几 MiB）。默认 20 / 4 = 保留 5 个。
// **至少留 1 个**是为了保证"最旧的几份日志"总还留在一个文件里；
// 文件数多于 keep 时从最旧的开始删。
//
// 【为什么除的是"常量 4"而不是 logRotateBytes】后者是单测会临时改小的变量：
// 一旦用它做除数，把上限改成 256 字节就会得出"保留 81920 份"这种荒谬的结论，
// 于是"只留 keep 份"这条行为永远测不出来。这里除的是**规则本身**
// （单文件上限 4 MiB），与实现用的字节阈值解耦。
//
// 【永不删当前文件】这里只遍历轮转日志（isRotatedLogName 判定），
// picohop.log 连匹配都匹配不上，所以"正在写的那份"不可能被误删。
//
// 【为什么失败只记一条】删除失败在 Windows 上很常见（文件正被别人打开着看），
// 这不是错误状态、只是"这次没删成"，下次轮转还会再试。升级成返回错误，
// 会让调用方（App.Logf 那条路径）被迫处理一个与"能否记日志"无关的失败。
func (s *logSink) cleanRotatedLocked() {
	maxMiB := 0
	if s.keep != nil {
		maxMiB = s.keep()
	}
	if maxMiB <= 0 || s.path == "" {
		return // 0 = 用户要求不清理
	}
	keep := maxMiB / logRotateBytesMiB
	if keep < 1 {
		keep = 1 // 至少留一份，见函数注释
	}
	rotated := listRotatedLogs(filepath.Dir(s.path))
	if len(rotated) <= keep {
		return
	}
	// listRotatedLogs 已按时间从新到旧排好，末尾就是要删的最旧那些。
	for _, f := range rotated[keep:] {
		if err := os.Remove(f.path); err != nil {
			s.warn(fmt.Sprintf("删除旧日志失败（%s）：%v", f.name, err))
		}
	}
}

// ------------------------------------------------------------------
// 旧日志清理（启动一次）
// ------------------------------------------------------------------

// logFileInfo 是清理时要用到的"路径 + 名字 + 修改时间"。
type logFileInfo struct {
	path string
	name string
	mod  time.Time
}

// reapOldRotated 删除 dir 下修改时间早于 maxAge 的轮转日志，返回删除条数。
//
// 【为什么按 mtime 而不是文件名里的时间戳】文件名是我们自己拼的，理论上可靠；
// 但 mtime 是文件系统记的，对"被复制/恢复过的 data 目录"同样成立，判据更硬。
//
// 【为什么启动时清一次就够】时间维度的清理不需要精确定时：跑得久的进程，
// 大小上限已经在兜底；真正会"慢慢攒满"的是长期不用的机器，那种情况下
// 下次启动清一次正合适。放在独立 goroutine 里跑，不拖慢启动。
//
// 绝不删除当前文件（它连名字都不匹配）。
func reapOldRotated(dir string, maxAge time.Duration) int {
	if strings.TrimSpace(dir) == "" || maxAge <= 0 {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	n := 0
	for _, f := range listRotatedLogs(dir) {
		if f.mod.After(cutoff) {
			continue
		}
		if err := os.Remove(f.path); err == nil {
			n++
		}
	}
	return n
}

// listRotatedLogs 列出目录下的轮转日志，按时间**从新到旧**排序。
//
// 【排序键为什么用 mtime】见 reapOldRotated；mtime 相同时按名字降序，
// 保证顺序稳定、可复现。目录读不出来时返回 nil —— 调用方按"没有旧文件"处理，
// 日志功能沉默降级。
func listRotatedLogs(dir string) []logFileInfo {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	out := make([]logFileInfo, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !isRotatedLogName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, logFileInfo{
			path: filepath.Join(dir, e.Name()),
			name: e.Name(),
			mod:  info.ModTime(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].mod.Equal(out[j].mod) {
			return out[i].name > out[j].name
		}
		return out[i].mod.After(out[j].mod)
	})
	return out
}

// isRotatedLogName 判断文件名是不是轮转日志
// （picohop-<日期>-<时间>.<纳秒>.log，例如 picohop-20261025-120814.123.log）。
//
// 【为什么严格到只认"时间戳那一段只含数字、连字符和点"】data\ 里放着用户的全部
// 凭据与配置，清理逻辑万一匹配宽了（例如只判前缀），就可能删掉用户自己的文件。
// 这里要求"前缀 + 纯数字/连字符/点 + .log"；当前文件 picohop.log 自然不在其中，
// 所以"永不删当前文件"是**靠判据保证**的，而不是靠调用方的顺序小心。
func isRotatedLogName(name string) bool {
	if !strings.HasPrefix(name, logRotatedPrefix) || !strings.HasSuffix(name, logRotatedSuffix) {
		return false
	}
	mid := name[len(logRotatedPrefix) : len(name)-len(logRotatedSuffix)]
	if mid == "" {
		return false
	}
	for _, r := range mid {
		if (r < '0' || r > '9') && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

// ------------------------------------------------------------------
// 接进 App
// ------------------------------------------------------------------

// newLogSinkFor 建立 App 的日志 sink 与 log.Logger。
//
// 返回的两个值都可能"退化"：文件打不开时 sink 只写 stderr，logger 也走 stderr。
// 调用方（App.New）不用关心，照常 a.logger.Println 即可。
func newLogSinkFor(keep func() int) (*logSink, *log.Logger) {
	sink := newLogSink(config.LogPath(), keep)
	if sink.file == nil {
		// 退化到 stderr 时**保留** log 包自带的时间戳，理由同 App.New 里那段注释：
		// 这条分支只发生在没有 data\ 可写的异常情况下，多一个完整日期比少一个有用；
		// 而且它永远不会进日志文件，不会与我们的行首时间叠在一起。
		return sink, log.New(os.Stderr, "", log.LstdFlags)
	}
	// flags=0、前缀为空：行首的时间由 App.Logf 自己拼（见那里的注释）。
	return sink, log.New(sink, "", 0)
}

// io.Writer 的编译期断言：log 包要求 logSink 能当 Writer 用。
var _ io.Writer = (*logSink)(nil)
