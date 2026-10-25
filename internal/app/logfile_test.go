package app

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/murongruolan/picohop/internal/config"
)

// ------------------------------------------------------------------
// 日志轮转的测试
//
// 【为什么不往真实的 4 MiB 上打】单文件上限是包级变量 logRotateBytes，
// 这里把它临时改小（几百字节），就能在一瞬间观察到完整的轮转与清理行为；
// 而"生产默认值必须还是 4 MiB"由 TestLogRotateByteDefaults 单独钉住 ——
// 否则"测试里改小了"和"实现里写小了"就分不出来。
//
// 所有测试都用 t.TempDir() 当数据目录（PICOHOP_DATA_DIR），
// 绝不碰项目真实的 data\（见 newTestApp）。
// ------------------------------------------------------------------

// setupLogTest 造一个 App，并把单文件上限临时改小。
//
// 返回 App 与"数据目录"（= picohop.log 所在目录）。
func setupLogTest(t *testing.T, rotateBytes int64, logMaxMiB int) (*App, string) {
	t.Helper()
	old := logRotateBytes
	logRotateBytes = rotateBytes
	t.Cleanup(func() { logRotateBytes = old })

	a := newTestApp(t, nil, config.Front{})
	s := a.Settings()
	s.LogMaxMiB = logMaxMiB
	if err := a.SetSettings(s); err != nil {
		t.Fatalf("设置日志上限失败：%v", err)
	}
	return a, config.DataDir()
}

// logLine 是一条**故意写得很长**的日志正文（约 90 字节）。
//
// 【为什么要够长】轮转是按字节数触发的，单测把上限设成 128/256 字节时，
// 一行越短，攒够一次轮转需要的行数就越多、测试越慢。这里一行 ≈ 90 字节，
// 于是"2~3 行一次轮转"，几十行就能造出十几次轮转。
func logLine(i int) string {
	return "测试日志第 " + itoa(i) + " 行：" + strings.Repeat("x", 64)
}

// itoa 只用于拼日志正文，避免为此引入 strconv（测试里读起来也更直观）。
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	return string(b[p:])
}

// writeLogLines 写 n 行日志。
//
// 【为什么按"行数"而不是"总字节数"来终止】轮转会**删掉**旧文件，于是
// "当前目录里的总字节数"可能长时间不增长（写多少、删多少），按它当循环条件
// 会写成死循环。行数是单调递增的，最可靠。
func writeLogLines(a *App, n int) {
	for i := 0; i < n; i++ {
		a.Logf("%s", logLine(i))
	}
}

// logFileNamesIn 返回目录下所有 picohop*.log 的文件名（含当前文件）。
func logFileNamesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读日志目录失败：%v", err)
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "picohop") && strings.HasSuffix(e.Name(), ".log") {
			out = append(out, e.Name())
		}
	}
	return out
}

func rotatedNamesIn(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, name := range logFileNamesIn(t, dir) {
		if isRotatedLogName(name) {
			out = append(out, name)
		}
	}
	return out
}

// TestLogRotateByteDefaults 锁死生产默认值：单文件 4 MiB。
//
// 【为什么单独一条】其它用例为了跑得快都会把它改小，于是"实现里被顺手改成
// 64 KiB"这种问题就被测试掩盖了 —— 这条用例专门盯住它。
func TestLogRotateByteDefaults(t *testing.T) {
	if logRotateBytes != 4*1024*1024 {
		t.Fatalf("单文件上限应为 4 MiB（%d 字节），实际 %d", 4*1024*1024, logRotateBytes)
	}
	if logStartupMaxAge != 7*24*time.Hour {
		t.Fatalf("启动清理的年龄阈值应为 7 天，实际 %v", logStartupMaxAge)
	}
}

// TestLogRotatesAndKeepsWriting 钉死"写超上限就轮转，且轮转后继续正常写"。
//
// 【这条用例真正防的是什么】轮转最容易出的错是"改名之后忘了重新打开句柄"：
// 那时日志会**静默地**不再落盘（或写进已经被改名的旧文件），界面上一切正常，
// 只有等用户去翻文件才发现少了半天。所以这里既查轮转文件出现，也查**新文件
// 里确实有后续的行**。
func TestLogRotatesAndKeepsWriting(t *testing.T) {
	a, dir := setupLogTest(t, 256, 20)
	writeLogLines(a, 12)

	rotated := rotatedNamesIn(t, dir)
	if len(rotated) == 0 {
		t.Fatalf("超过单文件上限后应当出现轮转文件，目录里只有：%v", logFileNamesIn(t, dir))
	}

	final := filepath.Join(dir, logFileName)
	raw, err := os.ReadFile(final)
	if err != nil {
		t.Fatalf("读当前日志文件失败：%v", err)
	}
	if len(raw) == 0 {
		t.Fatal("轮转并继续写之后，当前日志文件是空的：说明句柄没重新打开（日志静默丢失）")
	}

	st, err := os.Stat(final)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > logRotateBytes {
		t.Fatalf("当前日志文件 %d 字节，超过单文件上限 %d：说明判断放在了写之后",
			st.Size(), logRotateBytes)
	}
}

// TestLogKeepsConfiguredNumberOfRotatedFiles 钉死按上限保留的规则：
// keep = max(1, LogMaxMiB/4)（4 就是单文件 4 MiB），且**永不删当前文件**。
func TestLogKeepsConfiguredNumberOfRotatedFiles(t *testing.T) {
	a, dir := setupLogTest(t, 256, 20) // 20 MiB / 4 MiB = 保留 5 个
	writeLogLines(a, 60)               // 足够轮转十几次，必定超过 keep

	rotated := rotatedNamesIn(t, dir)
	if len(rotated) != 5 {
		t.Fatalf("LogMaxMiB=20 时应保留 5 个轮转文件，实际 %d 个：%v", len(rotated), rotated)
	}

	// 保留下来的必须是最新的 5 个：mtime 从新到旧排完，取前 5 个应当与目录内容一致。
	all := listRotatedLogs(dir)
	if len(all) != 5 {
		t.Fatalf("listRotatedLogs 与目录内容不一致：%d vs %d", len(all), len(rotated))
	}
	for i := 1; i < len(all); i++ {
		if all[i].mod.After(all[i-1].mod) {
			t.Fatalf("listRotatedLogs 没有按时间从新到旧排序：%v", all)
		}
	}
	// 当前文件永远都在，且绝不出现在"轮转文件"名单里。
	if _, err := os.Stat(filepath.Join(dir, logFileName)); err != nil {
		t.Fatalf("当前日志文件不见了：%v", err)
	}
	for _, name := range rotated {
		if name == logFileName {
			t.Fatal("清理逻辑把当前文件当成轮转文件了：它必须被排除")
		}
	}
}

// TestLogKeepsAtLeastOneRotatedFile 钉死"至少留一份"这个下限。
//
// 【为什么要有这条】LogMaxMiB=1 时 1/4 = 0，如果直接按 0 删，轮转刚产生的
// 文件会被立刻删掉，用户什么都查不到 —— 那轮转就白做了。
func TestLogKeepsAtLeastOneRotatedFile(t *testing.T) {
	a, dir := setupLogTest(t, 256, 1)
	writeLogLines(a, 60)

	if got := rotatedNamesIn(t, dir); len(got) != 1 {
		t.Fatalf("LogMaxMiB=1 时应当只保留 1 个轮转文件，实际 %d 个：%v", len(got), got)
	}
}

// TestLogMaxMiBZeroNeitherRotatesNorCleans 钉死"0 = 不清理"这个开关。
//
// 两件事都不能发生：文件不轮转、旧文件不被删。第二条尤其重要 ——
// 用户把它设成 0 的动机往往就是"上次那些日志我还想留着"。
func TestLogMaxMiBZeroNeitherRotatesNorCleans(t *testing.T) {
	a, dir := setupLogTest(t, 128, 0) // 0 = 怎么都别轮转、也别清理

	// 手工放两个"很旧"的文件：
	//   - 一个是合法命名的轮转文件，清理逻辑跑起来就会被删；
	//   - 一个是用户自己放的同前缀文件（名字里有字母），**永远不许删**。
	oldName := logRotatedPrefix + "20200101-000000" + logRotatedSuffix
	oldPath := filepath.Join(dir, oldName)
	if err := os.WriteFile(oldPath, []byte("很久以前的日志\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	userName := "picohop-我的笔记.log"
	userPath := filepath.Join(dir, userName)
	if err := os.WriteFile(userPath, []byte("用户自己放的文件\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-30 * 24 * time.Hour)
	for _, p := range []string{oldPath, userPath} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}

	writeLogLines(a, 50)

	if got := rotatedNamesIn(t, dir); len(got) != 1 || got[0] != oldName {
		t.Fatalf("LogMaxMiB=0 时不该产生新轮转文件，实际目录里是：%v", got)
	}
	if _, err := os.Stat(oldPath); err != nil {
		t.Fatalf("LogMaxMiB=0 时旧日志被删掉了：%v", err)
	}
	st, err := os.Stat(filepath.Join(dir, logFileName))
	if err != nil {
		t.Fatalf("当前日志文件不见了：%v", err)
	}
	if st.Size() <= logRotateBytes {
		t.Fatalf("没轮转时所有内容都该在当前文件里，实际只有 %d 字节（上限 %d）", st.Size(), logRotateBytes)
	}
}

// TestCleanNeverDeletesUserFiles 钉死"清理只认轮转日志的命名"。
//
// data\ 里放着用户的全部凭据与配置，清理逻辑是**唯一会主动删文件**的地方，
// 判据宽一点（比如只认前缀 picohop-）就可能把用户自己的东西删掉。
func TestCleanNeverDeletesUserFiles(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("内容"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// 名字里带字母/下划线/大写：都不是我们生成的形式，一律不许删。
	keep := []string{
		"picohop-我的笔记.log",
		"picohop-backup.log",
		"picohop-2026-01-01.log", // 连字符分隔的日期也不认
		"config.json",
		"picohop.log",
	}
	var paths []string
	for _, n := range keep {
		paths = append(paths, mustWrite(n))
	}
	// 只有一个真轮转文件，且比阈值旧。
	rotated := mustWrite(logRotatedPrefix + "20200101-000000" + logRotatedSuffix)
	past := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(rotated, past, past); err != nil {
		t.Fatal(err)
	}

	if n := reapOldRotated(dir, 7*24*time.Hour); n != 1 {
		t.Fatalf("只应删掉那 1 个真轮转文件，实际删了 %d 个", n)
	}
	if _, err := os.Stat(rotated); !os.IsNotExist(err) {
		t.Fatalf("过期轮转文件应当已被删除（err=%v）", err)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s 不该被删：%v", filepath.Base(p), err)
		}
	}
}

// TestReapOldRotatedLogs 钉死启动清理：只删"比阈值还旧"的轮转文件。
//
// 用 mtime 判定（不靠文件名里我们自己拼的时间戳），所以这里也按 mtime 造数据。
func TestReapOldRotatedLogs(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()

	mk := func(name string, age time.Duration, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		ts := now.Add(-age)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
		return p
	}

	oldest := mk(logRotatedPrefix+"20200101-000000"+logRotatedSuffix, 9*24*time.Hour, "9 天前\n")
	old := mk(logRotatedPrefix+"20200102-000000"+logRotatedSuffix, 8*24*time.Hour, "8 天前\n")
	edge := mk(logRotatedPrefix+"20200103-000000"+logRotatedSuffix, 7*24*time.Hour+time.Minute, "刚过 7 天\n")
	recent := mk(logRotatedPrefix+"20200104-000000"+logRotatedSuffix, 6*24*time.Hour, "6 天前\n")
	fresh := mk(logRotatedPrefix+"20200105-000000"+logRotatedSuffix, time.Minute, "1 分钟前\n")
	// 当前文件也在同一个目录里：它绝不能被清掉。
	current := mk(logFileName, 30*24*time.Hour, "当前文件，很旧也不许删\n")
	// 用户自己的文件（名字不匹配轮转格式）同样不许删。
	userFile := mk("config.json", 30*24*time.Hour, "{}\n")

	if n := reapOldRotated(dir, 7*24*time.Hour); n != 3 {
		t.Fatalf("应当删掉 3 个过期轮转文件，实际 %d 个", n)
	}
	for _, p := range []string{oldest, old, edge} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s 应当已被删除（err=%v）", filepath.Base(p), err)
		}
	}
	for _, p := range []string{recent, fresh, current, userFile} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s 不该被删：%v", filepath.Base(p), err)
		}
	}
}

// TestRotateKeepsEveryLine 钉死轮转的根本目的：**一行日志都不许丢**。
//
// 【这条用例的来历】最初的实现按"秒"给轮转文件命名，然后先探测哪个名字空着、
// 再改名。这台机器上 time.Now() 的实际粒度约 0.5ms，同一秒内连续轮转会拿到
// 同一个名字；而改名撞名是**覆盖**语义 —— 于是每轮转一次就把上一份日志覆盖掉，
// 最后目录里只剩 1 个文件。任何一份"轮转后内容还在"的断言都抓不出这个问题
// （当前文件当然有内容），只有把所有文件的内容加起来逐行核对才抓得住。
func TestRotateKeepsEveryLine(t *testing.T) {
	a, dir := setupLogTest(t, 256, 20)

	const n = 30
	var want []string
	for i := 0; i < n; i++ {
		line := "唯一标记-" + itoa(i)
		want = append(want, line)
		a.Logf("%s", line)
	}

	// 前提：确实发生了轮转（否则这条用例什么都没测到）。
	if len(rotatedNamesIn(t, dir)) == 0 {
		t.Fatal("没有产生轮转文件，这条用例就没测到轮转")
	}

	seen := map[string]int{}
	for _, name := range logFileNamesIn(t, dir) {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", name, err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if line == "" {
				continue
			}
			// 行首有时刻前缀，取标记部分的后半段。
			if i := strings.Index(line, "唯一标记-"); i >= 0 {
				seen[line[i:]]++
			}
		}
	}
	for _, w := range want {
		switch seen[w] {
		case 1:
		case 0:
			t.Fatalf("%q 在所有日志文件里都找不到：轮转把日志弄丢了（目录里：%v）",
				w, logFileNamesIn(t, dir))
		default:
			t.Fatalf("%q 出现了 %d 次：轮转把同一行写进了多个文件", w, seen[w])
		}
	}
}

// TestRotateFallsBackWhenHardLinksUnsupported 钉死降级路径：文件系统不支持硬链接
// （FAT/exFAT、部分网络盘与沙箱）时，轮转仍然要能完成、还**不能丢日志**。
//
// 【为什么这条要紧】没有这条兜底，Link 失败会让每一次轮转都失败：日志会一直
// 追加进同一个文件，单文件上限形同虚设（在一个"只增不减"就是原始缺陷的项目里，
// 这种静默失效正是不该出现的）。这里把两个"移动手段"都换成可控实现来钉住顺序。
func TestRotateFallsBackWhenHardLinksUnsupported(t *testing.T) {
	origMove := moveNoReplaceHook
	origFallback := moveFallbackHook
	t.Cleanup(func() {
		moveNoReplaceHook = origMove
		moveFallbackHook = origFallback
	})
	// 模拟"本机没有硬链接"：no-replace 那条路一律失败（且不会留下目标文件）。
	moveNoReplaceHook = func(src, dst string) error {
		return errors.New("测试：本文件系统不支持硬链接")
	}

	a, dir := setupLogTest(t, 256, 20)
	writeLogLines(a, 12)

	if got := rotatedNamesIn(t, dir); len(got) == 0 {
		t.Fatalf("硬链接不可用时也应当靠 Rename 兜底完成轮转，实际目录里：%v", logFileNamesIn(t, dir))
	}
	st, err := os.Stat(filepath.Join(dir, logFileName))
	if err != nil {
		t.Fatalf("当前日志文件不见了：%v", err)
	}
	if st.Size() == 0 {
		t.Fatal("兜底轮转之后当前文件是空的：句柄没重新打开")
	}
}

// TestRotateDegradesWhenNoMoveWorks 钉死最坏情况：连兜底都失败时，
// 不 panic、不返回错误，日志继续往当前文件里追加（一行都不丢）。
//
// 【为什么"继续追加"是对的】轮转失败的正确后果是"文件暂时超标"，
// 而不是"日志没了"或"程序出问题了"。
func TestRotateDegradesWhenNoMoveWorks(t *testing.T) {
	origMove := moveNoReplaceHook
	origFallback := moveFallbackHook
	t.Cleanup(func() {
		moveNoReplaceHook = origMove
		moveFallbackHook = origFallback
	})
	moveNoReplaceHook = func(src, dst string) error { return errors.New("拒绝") }
	moveFallbackHook = func(src, dst string) error { return errors.New("也拒绝") }

	a, dir := setupLogTest(t, 256, 20)
	writeLogLines(a, 8)

	if got := rotatedNamesIn(t, dir); len(got) != 0 {
		t.Fatalf("移动全失败时不该有轮转文件，实际：%v", got)
	}
	raw, err := os.ReadFile(filepath.Join(dir, logFileName))
	if err != nil {
		t.Fatalf("当前日志文件不该消失：%v", err)
	}
	if !strings.Contains(string(raw), "唯一标记") && len(raw) == 0 {
		t.Fatalf("轮转失败时也必须继续写当前文件，实际内容：%q", raw)
	}
	if n := len(bytes.Split(bytes.TrimRight(raw, "\n"), []byte("\n"))); n < 8 {
		t.Fatalf("应当 8 行都写进了当前文件，实际 %d 行", n)
	}
}

// TestMoveNoReplaceRefusesToOverwrite 钉死"绝不覆盖已存在的目标"。
//
// 【为什么这条最要紧】轮转是为了**保住**旧日志。Windows 的 MoveFile 在目标存在时
// 会直接把它覆盖掉（os.Rename 就是它），于是"名字撞了"就等于"旧日志没了" ——
// 一场静默的数据丢失，而且现场看起来一切正常（当前文件照写）。
// 这里用一个已经存在的目标文件钉住这个语义。
func TestMoveNoReplaceRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.log")
	dst := filepath.Join(dir, "dst.log")
	if err := os.WriteFile(src, []byte("新的内容"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("旧的内容，绝不能丢"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := moveNoReplace(src, dst); err == nil {
		t.Fatal("目标已存在时 moveNoReplace 应当失败（绝不能覆盖）")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "旧的内容，绝不能丢" {
		t.Fatalf("目标文件被覆盖了：%q", got)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("失败时源文件不该被删：%v", err)
	}

	// 目标不存在时，正常挪过去（内容一字不差，源文件消失）。
	free := filepath.Join(dir, "free.log")
	if err := moveNoReplace(src, free); err != nil {
		t.Fatalf("目标不存在时应当成功：%v", err)
	}
	if got, err := os.ReadFile(free); err != nil || string(got) != "新的内容" {
		t.Fatalf("挪过去的内容不对：%q err=%v", got, err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("挪成功后源文件应当不在（err=%v）", err)
	}
}

// TestClearLogsClearsMemoryOnly 钉死 ClearLogs 的两半：内存清空、文件不动。
func TestClearLogsClearsMemoryOnly(t *testing.T) {
	a, dir := setupLogTest(t, 1<<20, 20)
	for i := 0; i < 3; i++ {
		a.Logf("第 %d 行", i)
	}
	if len(a.Logs()) == 0 {
		t.Fatal("前置条件不成立：Logf 之后内存里应当有日志")
	}

	logPath := filepath.Join(dir, logFileName)
	before, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("读日志文件失败：%v", err)
	}

	a.ClearLogs()

	if got := a.Logs(); len(got) != 0 {
		t.Fatalf("ClearLogs 之后内存里还有 %d 行：%v", len(got), got)
	}
	after, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("ClearLogs 不该删除日志文件：%v", err)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("ClearLogs 不该改动日志文件：改前 %d 字节、改后 %d 字节", len(before), len(after))
	}

	// 清空之后还能继续记（缓冲不该被"清坏"）。
	a.Logf("清空之后的下一行")
	got := a.Logs()
	if len(got) != 1 || !strings.Contains(got[0], "清空之后的下一行") {
		t.Fatalf("清空后应能继续写日志，实际：%v", got)
	}
}

// TestRingBufferClearRestoresWrappedBuffer 单独钉环形缓冲的 clear：
// 绕圈（写满并回卷）之后清空，也要回到"干净的空"状态。
//
// 【为什么要管"绕圈之后"】不清 next/full 的话，清空后 snapshot 会从旧位置
// 开始读，读出上一次留下的内容 —— 表现为"点了清空，界面还剩几行"。
func TestRingBufferClearRestoresWrappedBuffer(t *testing.T) {
	r := newRingBuffer(4)
	for i := 0; i < 10; i++ {
		r.add("行")
	}
	if got := r.snapshot(); len(got) != 4 {
		t.Fatalf("绕圈后应返回 4 行，实际 %d 行", len(got))
	}

	r.clear()
	if got := r.snapshot(); len(got) != 0 {
		t.Fatalf("clear 之后应为空，实际 %d 行：%v", len(got), got)
	}

	r.add("新行")
	got := r.snapshot()
	if len(got) != 1 || got[0] != "新行" {
		t.Fatalf("clear 之后新写入的行应重新从第一格开始，实际：%v", got)
	}
}

// TestLogDegradesWhenLogFileUnopenable 钉死降级路径：日志文件打不开时
// 应用照常启动、照常写日志（走 stderr），**绝不 panic、绝不返回错误**。
//
// 【怎么造这个场景】在数据目录的位置放一个**普通文件**：这样后面的
// data\picohop.log 在打开时会得到"不是目录"的错误。这比"把目录设成只读"可靠 ——
// Windows 上目录的只读位不影响新建文件，那样的用例会静默地什么都没测到。
//
// 【这里为什么不用 newTestApp】它自己会 t.Setenv(PICOHOP_DATA_DIR, t.TempDir())
// 把数据目录换成一个**可写**的临时目录（那是它存在的意义：别碰真实 data\）。
// 本用例要的恰恰是"目录不可用"，所以直接 newAppAt 自己构造。
func TestLogDegradesWhenLogFileUnopenable(t *testing.T) {
	root := t.TempDir()
	notADir := filepath.Join(root, "blocked")
	if err := os.WriteFile(notADir, []byte("我是文件，不是目录"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PICOHOP_DATA_DIR", notADir)

	// 捕获 stderr：确认"文件打不开"这件事被留了一条痕（不是静默吞掉）。
	//
	// 【为什么用临时文件而不是 os.Pipe】管道要有人同时读，读端一旦先关掉，
	// 写端就会吃到 SIGPIPE/EPIPE；文件没有这个时序问题，读起来也简单。
	errcap := filepath.Join(root, "stderr.txt")
	f, err := os.Create(errcap)
	if err != nil {
		t.Fatal(err)
	}
	oldStderr := os.Stderr
	os.Stderr = f
	var restoreOnce sync.Once
	restore := func() {
		restoreOnce.Do(func() {
			os.Stderr = oldStderr
			_ = f.Close()
		})
	}
	// Fatalf 会立刻中止本 goroutine（defer 仍会跑），所以先挂好恢复。
	defer restore()

	// 配置路径落在同一个"不是目录"的路径下：Load 读不到就返回默认配置，
	// 于是 New 会一路走到"打开 data\picohop.log"那一步并失败。
	cfgPath := filepath.Join(notADir, "config.json")
	a, err := New(cfgPath)
	if err != nil {
		restore()
		t.Fatalf("数据目录不可用时 New 不该返回错误（日志失败必须降级而不是阻断启动）：%v", err)
	}
	t.Cleanup(a.Close)

	// 关键断言：文件开不了也不能 panic，而且日志照样有去处。
	func() {
		defer func() {
			if r := recover(); r != nil {
				restore()
				t.Fatalf("日志目录不可用时不该 panic，实际 panic：%v", r)
			}
		}()
		a.Logf("这行日志没有文件可写，应当安静地退到 stderr")
	}()

	// 再压几轮轮转路径：句柄为空时轮转必须是安全的空操作。
	writeLogLines(a, 20)

	restore()
	captured, err := os.ReadFile(errcap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(notADir, logFileName)); err == nil {
		t.Fatal("数据目录位置是文件，不该凭空出现日志文件")
	}
	if !strings.Contains(string(captured), "日志") {
		t.Fatalf("降级时应当在 stderr 留一条痕，实际 stderr：%q", captured)
	}
}
