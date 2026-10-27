package ports

import (
	"math/rand"
	"net"
	"strconv"
	"testing"
)

// ---------------------------------------------------------------------------
// 测试用的"端口块"获取
//
// 【为什么不能把端口写死、也不能用"从固定起点顺序扫描"这种确定性起点】
// 需要真实占住端口的用例，花的是一种**所有进程共享**的资源。go test ./... 会并行
// 跑各个包（-p = CPU 数），本机还可能同时在跑别的测试进程或别的程序，测试自身
// 也在被反复重跑。原来的做法从 BaselineFloor+100（10900）起顺序扫描，选中哪一段
// 完全由扫描顺序决定 —— 每一台机器、每一次运行都会落到**同一段** 10900 起的端口，
// 等价于把端口写死：从扫描结束到用例真正 bind 之间，只要并发占用者抓到段内任意
// 一个端口，用例就在"占住那一步"红成
//
//	占住 10971 失败：listen tcp 127.0.0.1:10971: bind: Only one usage of each
//	socket address (protocol/network address/port) is normally permitted.
//
// 而这与产品代码毫无关系。（本次修复时用一个辅助进程复现过：等用例进入自己的
// bind 循环后让它抢走 10971，原用例立刻报出上面这一模一样的话。）
//
// 【做法】在高位范围里随机取起点，把需要的 N 个端口**一次性全部 bind 成功**才算
// 拿到，并且**从拿到那一刻起一直持有到用例结束** —— 于是"探测"和"断言"之间不再
// 有任何窗口，并发进程连一个端口都插不进来。任何一个 bind 失败就整段放弃、
// 换一个随机起点重试（有界，见 testBlockTries）。
//
// 【为什么原来的 10900 段特别容易被抢】本机实测（netsh int ipv4 show dynamicport tcp）
// TCP 动态端口段是 1024-15000（Windows 默认才是 49152-65535），也就是说系统自己
// 发临时端口时**就从这一段里挑** —— 任何进程建立一条出站连接，都可能拿到
// 10900-11411 里的一个端口并一直占着。这正好解释了那个占用者为什么"事后查不到"：
// 它是系统按需分配的临时端口，来去都很快，但足以让"探测时全空、绑定时被占"发生。
//
// 选 40000-49000 这一段的理由：
//   - 它在**本机**动态端口段（1024-15000）和 Windows 默认动态端口段（49152-65535）
//     之外，系统自己发的临时端口不会落在这里 —— 连 net.Listen("tcp", "127.0.0.1:0")
//     拿到的端口都不会撞上本用例持有的端口；
//   - 仓库里其它需要真实端口的用例落在 12000-24000（internal/app 的 freeBase 起点）
//     与 65530+（本文件那条逼近 65535 边界的子用例），40000-49000 这一段没有人用；
//   - 本机登记在案的排除段只有 5357（netsh int ipv4 show excludedportrange
//     protocol=tcp）。就算某些机器上这一段被 Hyper-V/WSL 保留，也只会让用例
//     换个随机起点重试、实在不行 Skip，而不会变红。
//
// 【为什么环境占不到端口块就 Skip，而不是放宽断言】
// 这些用例断言的是"扫描预算被用尽时必须返回 NoPort"。占不到端口块意味着扫描
// 压根没被烧光 —— 前置条件不成立，此时任何"通过"都说明不了问题；而放宽断言
// （比如允许它返回那个本该被扫出来的空闲端口）等于把这条回归锁拆掉：它锁住的
// 正是"把没验证过的端口当成结果写进节点配置"这个线上缺陷。
// 所以占不到就 Skip，并把"环境占不到端口块"写进跳过原因里，让它在输出里可见，
// 而不是静默变成绿灯。
// ---------------------------------------------------------------------------
const (
	// testBlockLo/testBlockHi 是随机取端口块的闭区间范围。
	testBlockLo = 40000
	testBlockHi = 49000
	// testBlockTries 是"换一个随机起点重来"的次数上限。
	testBlockTries = 20
)

// listenLoopback 在 127.0.0.1 上占住一个端口。
func listenLoopback(port int) (net.Listener, error) {
	return net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

// closeListeners 关闭一批监听；忽略"已经关过"之类的错误。
func closeListeners(lns []net.Listener) {
	for _, ln := range lns {
		if ln != nil {
			_ = ln.Close()
		}
	}
}

// tryAcquireBlock 随机取一个起点，尝试把 n 个连续端口全部占住。
//
// 成功时返回的监听**全部处于监听状态**，由调用方负责关闭；失败时把已经占到的
// 端口全部还回去，返回 ok=false，让调用方自己决定是重试还是 Skip。
// 这里不直接 t.Skip：freePortBlock 需要在多次尝试之间自己循环。
func tryAcquireBlock(n int) (base int, lns []net.Listener, ok bool) {
	span := testBlockHi - testBlockLo - n + 1
	base = testBlockLo + rand.Intn(span)
	lns = make([]net.Listener, 0, n)
	for i := 0; i < n; i++ {
		ln, err := listenLoopback(base + i)
		if err != nil {
			closeListeners(lns)
			return 0, nil, false
		}
		lns = append(lns, ln)
	}
	return base, lns, true
}

// checkBlockSize 挡住"要的端口比可用范围还多"这种写错了的调用。
func checkBlockSize(t *testing.T, n int) {
	t.Helper()
	if n <= 0 || n > testBlockHi-testBlockLo {
		t.Fatalf("端口块大小 %d 超出测试可用范围 %d-%d", n, testBlockLo, testBlockHi)
	}
}

// acquirePortBlock 拿到一段"本用例独占"的连续端口；拿不到就 Skip。
func acquirePortBlock(t *testing.T, n int) (int, []net.Listener) {
	t.Helper()
	checkBlockSize(t, n)
	for try := 0; try < testBlockTries; try++ {
		if base, lns, ok := tryAcquireBlock(n); ok {
			return base, lns
		}
	}
	t.Skipf("环境占不到端口块：在 %d-%d 里换了 %d 个随机起点都拿不到连续 %d 个端口"+
		"（这一段被别的程序长期占着，或落在系统保留/排除区间里）。"+
		"这里跳过而不是放宽断言 —— 扫描预算没被烧光时那条断言没有意义",
		testBlockLo, testBlockHi, testBlockTries, n)
	return 0, nil
}

// holdPortBlock 占住一段连续端口，并在用例结束时统一释放（t.Cleanup）。
func holdPortBlock(t *testing.T, n int) (base int, lns []net.Listener) {
	t.Helper()
	base, lns = acquirePortBlock(t, n)
	t.Cleanup(func() { closeListeners(lns) })
	return base, lns
}

// freePortBlock 取一段"确认空闲"的连续端口交给调用方使用。
//
// 【为什么不逐个 bind+close 去找空闲端口】那样"探测完"和"真正使用"之间有一段
// 谁都能插进来的窗口，原用例就是这么红的。这里先原子地整段占住（于是这一段
// 只可能被本用例选中过），再立刻释放；叠加随机起点，撞车概率低到可以忽略。
func freePortBlock(t *testing.T, n int) int {
	t.Helper()
	checkBlockSize(t, n)
	for try := 0; try < testBlockTries; try++ {
		base, lns, ok := tryAcquireBlock(n)
		if !ok {
			continue
		}
		closeListeners(lns)
		return base
	}
	t.Skipf("环境占不到端口块：在 %d-%d 里换了 %d 个随机起点都拿不到连续 %d 个端口"+
		"（这一段被别的程序长期占着，或落在系统保留/排除区间里）",
		testBlockLo, testBlockHi, testBlockTries, n)
	return 0
}

// TestNextFollowsMaxPlusOne 锁死"默认端口 = 本项目内所有 10800+ 端口最大值 + 1"。
func TestNextFollowsMaxPlusOne(t *testing.T) {
	// 这一段端口由本用例独占过、现在空闲；起点是随机取的，不是固定号段。
	base := freePortBlock(t, 2)

	a := New()
	a.Host = "127.0.0.1"
	a.Start = base

	// 没有端口时从起始值开始
	if got := a.Next(); got != base {
		t.Fatalf("空占用表时应返回起始值 %d，实际 %d", base, got)
	}

	a.MarkProject(base, "n1")
	if got := a.Next(); got != base+1 {
		t.Fatalf("最大值 %d => 应返回 %d，实际 %d", base, base+1, got)
	}

	// 低于 10800 的端口不参与取最大值，否则一个 8080 会把结果拉低
	a.MarkProject(8080, "low")
	if got := a.Next(); got != base+1 {
		t.Fatalf("8080 不应参与取最大值，应仍返回 %d，实际 %d", base+1, got)
	}

	// 只有低端口时，回到起始值
	b := New()
	b.Host = "127.0.0.1"
	b.Start = base
	b.MarkProject(8080, "low")
	if got := b.Next(); got != base {
		t.Fatalf("只有低端口时应返回 %d，实际 %d", base, got)
	}
}

// TestNextSkipsBusyPort 顺延跳过真正被占用的端口。
func TestNextSkipsBusyPort(t *testing.T) {
	// 整段独占 base..base+3，只留下 base+1 这一个真实占用，其余立刻释放 ——
	// 这三个端口从被本用例独占起就没落到别人手里，所以 Check 到 base+2 时它一定
	// 还是空闲的。（原来的写法是"先探测、再释放、随后才真正占用 base+1"，
	// 中间那段窗口里 base+2 可能被并发进程抢走，就是在那里偶发变红的。）
	//
	// 释放顺序有讲究：base+2 正是 Next() 要顺延选中的那一个，放到最后放手，
	// "刚释放就被并发进程抢走"的窗口只剩一次系统调用那么宽。
	base, lns := holdPortBlock(t, 4)
	for _, i := range []int{0, 3, 2} {
		_ = lns[i].Close()
	}

	a := New()
	a.Host = "127.0.0.1"
	a.Start = base
	a.MarkProject(base, "n1")

	// max = base → 顺延候选 base+1（被占）→ 应当继续顺延到 base+2
	if got := a.Next(); got != base+2 {
		t.Fatalf("应跳过被占用的 %d 返回 %d，实际 %d", base+1, base+2, got)
	}
}

// TestNextNeverReturnsUnverifiedPort 锁死"扫不到空闲端口就返回 NoPort"。
//
// 【审查 #21 的回归锁】老实现有两条错误出口，都会把一个**没有验证过**的端口
// 交给调用方，最终被原样写进节点配置，用户看到的是"节点启动失败：端口绑定失败"：
//   - 候选顺延越过 65535（占用表里已经有 65535 时，cand = max+1 = 65536）：
//     循环条件 `cand <= 65535` 一次都不成立，函数把 65536 原样返回；
//   - 连扫 MaxScanAhead 次都还占着：循环结束时返回的是最后一个候选，
//     而它的 Check 结果恰恰是"不空闲"。
//
// 【为什么允许返回 0】Next() 只返回 int，没有 error 出口；0 不是合法端口
// （Check 直接判非法），任何写入路径都能一眼判出来并明确报错。
// 返回"猜一个"的端口比返回 0 更危险：它会让一个必然起不来的端口静默进配置。
func TestNextNeverReturnsUnverifiedPort(t *testing.T) {
	t.Run("候选越过 65535 时返回 NoPort", func(t *testing.T) {
		a := New()
		a.Host = "127.0.0.1"
		a.Start = 65535
		// 占用表里已经有 65535 → cand = 65536，一个必然 bind 失败的端口
		a.MarkProject(65535, "占满")

		if got := a.Next(); got != NoPort {
			t.Fatalf("候选 %d 已越过 65535，应当返回 NoPort(%d)，实际 %d",
				65536, NoPort, got)
		}
	})

	t.Run("扫到端口区间末尾仍占着时返回 NoPort", func(t *testing.T) {
		// 这一段的端口号是**故意写死**的：断言的就是"候选一路顺延到 65535 这条
		// 硬边界"的行为，边界本身没法随机挪（所以这里不能像别的用例那样随机取块）。
		// 占不到就 Skip：65530+ 可能落在系统保留/排除区间里，或被别的程序占着 ——
		// 用弱断言换绿灯是不允许的，跳过原因必须写明"环境占不到端口块"。
		const n = 6
		base := 65536 - n
		lns := make([]net.Listener, 0, n)
		for p := base; p <= 65535; p++ {
			ln, err := listenLoopback(p)
			if err != nil {
				closeListeners(lns)
				t.Skipf("环境占不到端口块：本机 %d 已被占用或被系统排除：%v", p, err)
			}
			lns = append(lns, ln)
		}
		t.Cleanup(func() { closeListeners(lns) })

		a := New()
		a.Host = "127.0.0.1"
		a.Start = base

		if got := a.Next(); got != NoPort {
			t.Fatalf("%d-%d 全部被占用，应当返回 NoPort(%d)，实际 %d",
				base, 65535, NoPort, got)
		}
	})

	t.Run("扫描预算用尽时返回 NoPort", func(t *testing.T) {
		// 真实占住连续的 MaxScanAhead 个端口：占用表标记做不到这件事 ——
		// 候选起点就是"占用表里最大端口 + 1"，标记出来的端口永远落在候选之前。
		//
		// 这里必须动态取一整块并在用例期间**一直持有**（见文件顶部说明）：
		// 端口块是随机起点 + 全部 bind 成功才算拿到，占不到就 Skip ——
		// 宁可 Skip 也不能放宽下面这条断言。
		base, _ := holdPortBlock(t, MaxScanAhead)

		a := New()
		a.Host = "127.0.0.1"
		a.Start = base

		// base+MaxScanAhead 其实空闲，但它已经超出扫描预算、从未被验证 ——
		// 老实现就是把这个"没验证过"的端口当结果返回的。
		if got := a.Next(); got != NoPort {
			t.Fatalf("连续 %d 个端口都占着，应当返回 NoPort(%d)，实际 %d（%d 从未被验证）",
				MaxScanAhead, NoPort, got, base+MaxScanAhead)
		}
	})
}

// TestAllocateForDoesNotRegisterNoPort 锁死"没分到端口就不许登记"。
//
// 登记 0 会让 ProjectPorts/UsedPorts 里多出一个"0 号端口"的幽灵节点，
// 界面上显示成本项目占用了端口 0。
func TestAllocateForDoesNotRegisterNoPort(t *testing.T) {
	a := New()
	a.Host = "127.0.0.1"
	a.Start = 65535
	a.MarkProject(65535, "占满")

	if got := a.AllocateFor("新节点"); got != NoPort {
		t.Fatalf("没有可用端口时应当返回 NoPort(%d)，实际 %d", NoPort, got)
	}
	got := a.ProjectPorts()
	if len(got) != 1 || got[0] != 65535 {
		t.Fatalf("失败时不应登记任何端口，实际登记了 %v", got)
	}
}

// TestCheckDetectsProjectAndSystem 覆盖占用检测的三条路径。
func TestCheckDetectsProjectAndSystem(t *testing.T) {
	a := New()
	a.Host = "127.0.0.1"
	a.MarkProject(10810, "已有节点")

	if st := a.Check(10810); st.Free || !st.InProject {
		t.Errorf("项目内端口应被识别为占用：%+v", st)
	}
	if st := a.Check(10810); st.Message == "" {
		t.Error("占用时应当给出提示文案")
	}

	// 系统占用
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port
	if st := a.Check(busy); st.Free || !st.Busy {
		t.Errorf("系统占用的端口应被识别：%+v", st)
	}

	// 非法端口
	if st := a.Check(0); st.Valid || st.Free {
		t.Errorf("端口 0 应当非法：%+v", st)
	}
	if st := a.Check(70000); st.Valid || st.Free {
		t.Errorf("端口 70000 应当非法：%+v", st)
	}
	if st := a.Check(80); st.Free {
		t.Errorf("系统保留端口 80 不应当被认作可用：%+v", st)
	}
}

// TestRandomFreeInRange 确认随机端口落在合法范围且确实空闲。
func TestRandomFreeInRange(t *testing.T) {
	a := New()
	a.Host = "127.0.0.1"

	seen := map[int]bool{}
	for i := 0; i < 30; i++ {
		p, err := a.RandomFree()
		if err != nil {
			t.Fatalf("第 %d 次随机失败：%v", i, err)
		}
		if p <= 10000 {
			t.Fatalf("随机端口必须大于 10000，实际 %d", p)
		}
		if p > RandomMax {
			t.Fatalf("随机端口不应超过 %d，实际 %d", RandomMax, p)
		}
		if !a.Check(p).Free {
			t.Fatalf("随机出来的端口 %d 竟然不空闲", p)
		}
		seen[p] = true
	}
	if len(seen) < 5 {
		t.Errorf("30 次随机只出现 %d 个不同端口，随机性可疑", len(seen))
	}
}

// TestRandomFreeGivesUpAfterRetries 锁死"多次随机仍未随机到空闲端口"。
//
// 手法：把随机范围压到只剩几个端口，并把它们全部标记为占用，
// 于是每次随机都失败，必须在 MaxRandomRetries 次之后返回错误。
func TestRandomFreeGivesUpAfterRetries(t *testing.T) {
	a := New()
	a.Host = "127.0.0.1"
	a.RandMin, a.RandMax = 20000, 20002
	for p := 20000; p <= 20002; p++ {
		a.MarkProject(p, "占满")
	}

	_, err := a.RandomFree()
	if err == nil {
		t.Fatal("端口全部被占用时应当返回错误")
	}
	if err != ErrNoFreePort {
		t.Fatalf("应当返回 ErrNoFreePort，实际 %v", err)
	}
	if err.Error() != "多次随机仍未随机到空闲端口" {
		t.Fatalf("错误文案应当是界面上要显示的那句话，实际 %q", err.Error())
	}
}

// TestRandomRetryCountIsFive 确认重试上限就是 5 次。
func TestRandomRetryCountIsFive(t *testing.T) {
	if MaxRandomRetries != 5 {
		t.Fatalf("产品要求重试上限为 5 次，实际 %d", MaxRandomRetries)
	}
	a := New()
	if a.MaxRetries != 5 {
		t.Fatalf("New() 的默认重试上限应为 5，实际 %d", a.MaxRetries)
	}
}

// TestAllocateForRegisters 确认自动分配后端口被登记，下一次不会重复。
func TestAllocateForRegisters(t *testing.T) {
	// 同上：预留一段独占端口再释放，起点随机，不依赖固定号段。
	base := freePortBlock(t, 2)

	a := New()
	a.Host = "127.0.0.1"
	a.Start = base

	p1 := a.AllocateFor("n1")
	p2 := a.AllocateFor("n2")
	if p1 == p2 {
		t.Fatalf("两次分配不应相同：%d / %d", p1, p2)
	}
	if p1 != base {
		t.Fatalf("第一次应分配起始值 %d，实际 %d", base, p1)
	}
	if p2 != p1+1 {
		t.Fatalf("第二次应分配 %d，实际 %d", p1+1, p2)
	}
	got := a.ProjectPorts()
	if len(got) != 2 || got[0] != p1 || got[1] != p2 {
		t.Fatalf("ProjectPorts 结果不对：%v", got)
	}
}

// TestHostPortFormat 只是一个防止 strconv 用法写错的哨兵测试。
func TestHostPortFormat(t *testing.T) {
	got := net.JoinHostPort("127.0.0.1", strconv.Itoa(10810))
	if got != "127.0.0.1:10810" {
		t.Fatalf("地址拼接错误：%s", got)
	}
}
