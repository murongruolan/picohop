package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/murongruolan/picohop/internal/config"
	"github.com/murongruolan/picohop/internal/proxy"
)

// ------------------------------------------------------------------
// 节点增删改查
// ------------------------------------------------------------------

// AddNode 新增一个节点。
//
// 端口为 0 时自动分配一个空闲端口（规则见 internal/ports）。
func (a *App) AddNode(n config.Node) (config.Node, error) {
	a.mu.Lock()
	// A create request may contain a stale edit form. Identity, ownership and
	// runtime state belong to this new record, never to the caller's source.
	n.ID = a.newNodeIDLocked()
	n.Active = false
	n.CreatedAt, n.LastUsed = time.Now(), time.Time{}
	n.SubID, n.SubOrder, n.SubMissing, n.NameFromSub = "", 0, false, ""
	n.StatsDay, n.UpBytes, n.DownBytes = config.Today(), 0, 0
	n.LatencyKind, n.LatencyMs, n.RealMs, n.SpeedMBps = "", 0, 0, 0
	n.LatencyAt, n.SpeedAt, n.TestedAt = time.Time{}, time.Time{}, time.Time{}
	n.LatencyFailed, n.SpeedFailed, n.TestFailed, n.TestedAddr = false, false, false, ""
	// 校验是只读路径；协议、监听地址等默认值由写入路径显式补齐。
	a.cfg.NormalizeNode(&n)
	// 分组归属也要在写入路径上校验并归一化（理由同上面那句：Validate 是只读的
	// 读路径，不会替我们把非法值挡在配置之外）。新增的节点必然是手动节点
	// （SubID 为空，订阅节点只由 mergeSubNodes 产生），所以这里一定能设。
	n.Group = a.normalizeGroupLocked(n)
	// 【审查 #28】名字必须在锁内定：uniqueNameLocked 要读整份节点表。
	// 而下面自动分配端口时**必须放锁**去探测，所以这里要先把"名字是不是
	// 自动生成的"记下来 —— 放锁期间别的节点可能抢走同一个默认名字，
	// 落盘时得在锁内重算一次。
	autoName := n.Name == ""
	if autoName {
		n.Name = a.suggestNameLocked(n.Protocol)
	}
	// 【审查 #29】导入查重。share.DecodeAny 把去重明确留给调用方
	// （见 internal/share/link.go 的 DecodeAny 注释），而两条导入路径 ——
	// 界面的 PortOnlyDialog 与 CLI 的 import —— 最终都调这个**唯一的写入口**，
	// 收在这里一处就够。不查的话，同一条链接导入两次（用户"以为没成功又点一次"）
	// 会静默留下两份 server/port/凭据完全相同的节点。
	//
	// 判据只看"远端入口"（见 config.Node.IdentityKey）：换别名/备注/本地端口
	// 都不算另一个节点 —— 那种需求要的是「克隆」，所以克隆路径
	// （CloneNode 直接 append）刻意不走这里。这是 fail-closed：宁可让用户
	// 看见"已存在相同节点"，也不要再往配置里塞一份重复数据。
	if dup, ok := a.findDuplicateLocked(n); ok {
		a.mu.Unlock()
		return config.Node{}, duplicateNodeError(dup)
	}
	needPort := n.ListenPort == 0
	if !needPort {
		// 【审查 #29】用户（或 CLI 的 -port）显式给了端口：老代码在这里直接 append，
		// 端口撞了谁都不管。CLI 批量导入更狠 —— 一批节点全拿到同一个端口，
		// 只有第一个能真的监听起来，其余的点启动才报"端口绑定失败"，
		// 而坏配置已经落盘。所以这里必须拦一次。
		//
		// 【为什么只查占用表、不在这里 bind 探测】占用表是纯内存查表；真的 bind
		// 一次是系统调用，持着全局写锁做它会冻住整个界面（审查 #28）。
		// "本机其它程序占着这个端口"那一半仍然由 startNode 的探测兜底 ——
		// 那里本来就是放锁之后才探测的，失败同样会明确报出来。
		if name, taken := a.allocatorLocked("").Project[n.ListenPort]; taken {
			a.mu.Unlock()
			if name == "" {
				name = "本项目其它节点"
			}
			return config.Node{}, fmt.Errorf("本地端口 %d 已被「%s」占用，请换一个端口", n.ListenPort, name)
		}
		a.cfg.Nodes = append(a.cfg.Nodes, n)
	}
	a.mu.Unlock()

	if needPort {
		var duplicateErr error
		// 【审查 #21】分配不到端口时必须在这里停住：allocator.Next() 耗尽时
		// 返回 ports.NoPort(0)，而 0 在**这个函数里**正好是"待自动分配"的语义，
		// 放过去就会新增一个监听端口 0 的节点（net.Listen 遇到 0 会随便挑一个
		// 临时端口，等于配置和实际监听完全对不上），或者写进一个 65536 之类的
		// 非法端口，让配置校验一直报错。
		//
		// 【审查 #28】探测（最多 512 次 net.Listen）在 allocPort 里放到锁外做，
		// 落盘前它会带着最新的占用表复查一次这个端口还没被别人抢走。
		if _, err := a.allocPort("", func(port int) {
			// Automatic allocation probes outside the lock. Another import may
			// have committed this same route while we were probing.
			if dup, ok := a.findDuplicateLocked(n); ok {
				duplicateErr = duplicateNodeError(dup)
				return
			}
			// Port probing released the lock; recheck identity at commit too.
			if a.cfg.Index(n.ID) >= 0 {
				n.ID = a.newNodeIDLocked()
			}
			n.ListenPort = port
			if autoName {
				n.Name = a.suggestNameLocked(n.Protocol)
			}
			a.cfg.Nodes = append(a.cfg.Nodes, n)
		}); err != nil {
			if errors.Is(err, errNoFreePort) {
				return config.Node{}, fmt.Errorf("本机没有可用的本地端口（已扫到 65535），请先释放一个端口再新增")
			}
			return config.Node{}, err
		}
		if duplicateErr != nil {
			return config.Node{}, duplicateErr
		}
	}

	a.Logf("已新增节点「%s」（%s，本地端口 %d）", n.Name, config.ProtocolLabel(n.Protocol), n.ListenPort)
	a.emit(EventNodes, "")
	return n, a.Save()
}

func duplicateNodeError(dup config.Node) error {
	return fmt.Errorf("已存在相同节点「%s」（%s %s），未重复导入；如需同一个远端的第二个本地端口，请用「克隆」",
		dup.Name, config.ProtocolLabel(dup.Protocol), dup.Address())
}

func (a *App) newNodeIDLocked() string {
	for {
		id := config.NewID()
		if a.cfg.Index(id) < 0 {
			return id
		}
	}
}

// findDuplicateLocked 在已持写锁的前提下，找出和 n 是**同一个远端入口**的已有节点。
//
// 判据是 config.Node.IdentityKey（完整远端连接参数，含 TLS 与传输层），
// 与别名、备注、前置、本地端口、统计无关 —— 理由见 AddNode 里审查 #29 的注释。
func (a *App) findDuplicateLocked(n config.Node) (config.Node, bool) {
	key := n.IdentityKey()
	for _, e := range a.cfg.Nodes {
		if e.IdentityKey() == key {
			return e, true
		}
	}
	return config.Node{}, false
}

// UpdateNode 按 ID 替换一个节点。
//
// 如果该节点正在运行且关键字段变了，就重启它（保持运行状态）。
func (a *App) UpdateNode(n config.Node) (config.Node, error) {
	return a.updateNode(n, nil)
}

func (a *App) updateNode(n config.Node, edit *NodeEdit) (config.Node, error) {
	a.saveMu.Lock()
	a.mu.Lock()
	unlocked := false
	unlock := func() { a.mu.Unlock(); a.saveMu.Unlock(); unlocked = true }
	defer func() {
		if !unlocked {
			unlock()
		}
	}()
	idx, err := a.uniqueNodeIndexLocked(n.ID)
	if err != nil {
		return config.Node{}, err
	}
	if idx < 0 {
		return config.Node{}, fmt.Errorf("未找到要更新的节点")
	}
	old := a.cfg.Nodes[idx]
	if edit != nil && edit.EditToken != nodeEditToken(old) || n.SubID != old.SubID {
		return config.Node{}, fmt.Errorf("节点配置或归属已变化，请保留当前输入并重新打开编辑窗口后重试")
	}
	n.SubID, n.SubOrder, n.SubMissing, n.NameFromSub = old.SubID, old.SubOrder, old.SubMissing, old.NameFromSub
	// 编辑对话框可能把监听地址清空、或送来一个空协议；补默认值是**写路径**的活
	// （Validate 已改成只读，不会再替我们补，见 config.NormalizeNode）。
	a.cfg.NormalizeNode(&n)
	// 分组归属也走一次写入路径的校验：对话框给的就是权威值（编辑时 GetNode 会把
	// 当前归属一并带回界面），不存在的分组在这里被清成"手动节点"。
	n.Group = a.normalizeGroupLocked(n)
	// 保留运行时才知道的字段，避免编辑一次就把统计和最近使用时间清空
	n.CreatedAt = old.CreatedAt
	n.StatsDay = old.StatsDay
	n.UpBytes = old.UpBytes
	n.DownBytes = old.DownBytes
	n.LastUsed = old.LastUsed
	// 测试结果是节点属性，界面会单独更新，这里保留旧值
	n.Active = old.Active
	// 【测试结果这一族必须整族保留，不能被表单里的值覆盖】
	// 编辑对话框是"整份 form 深拷贝"后回传的：只要 form 上粘着上一颗节点的
	// realMs / speedMBps（见 NodeDialog 的 bug 记录），保存就会把别人的测速值
	// 写给当前节点 —— 表现是"测了 A，随后每编辑保存一个节点，它就被填上 A 的
	// 396ms / 3.78MB/s"。而这一族本来就只由测试链路（updateTest）写：
	//   - 数值（LatencyMs / RealMs / SpeedMBps）与时间戳（LatencyAt / SpeedAt）；
	//   - 三态判定用的 Failed 族（LatencyFailed / SpeedFailed / TestFailed）；
	//   - 无效判定用的 TestedAt / TestedAddr。
	// 少保留任何一个，都会让"打开编辑→保存"变成一次静默的数据改写。
	// 前端另有同向的剥离（src/nodeform.mjs），两层都拦一道：
	// 前端保证不把运行时字段发出去，后端保证发来了也不采信。
	n.LatencyKind = old.LatencyKind
	n.LatencyMs = old.LatencyMs
	n.RealMs = old.RealMs
	n.SpeedMBps = old.SpeedMBps
	n.LatencyAt = old.LatencyAt
	n.LatencyFailed = old.LatencyFailed
	n.SpeedAt = old.SpeedAt
	n.SpeedFailed = old.SpeedFailed
	n.TestFailed = old.TestFailed
	n.TestedAt = old.TestedAt
	n.TestedAddr = old.TestedAddr
	if edit != nil && edit.TargetGroup != nil {
		target := strings.TrimSpace(*edit.TargetGroup)
		if target != "" && a.cfg.FindSubscription(target) == nil {
			return config.Node{}, fmt.Errorf("目标分组已不存在，请重新选择")
		}
		if old.SubID != "" && old.SubID != target {
			n.SubID, n.SubMissing, n.SubOrder, n.NameFromSub = "", false, 0, ""
		}
		if n.SubID == "" {
			n.Group = target
		}
	}
	if n.ListenPort < 0 || n.ListenPort > 65535 {
		return config.Node{}, fmt.Errorf("本地端口应为 0-65535")
	}
	if fid := n.FrontNodeID(); fid != "" {
		if _, err := a.uniqueNodeIndexLocked(fid); err != nil {
			return config.Node{}, err
		}
	}
	if n.ListenPort != 0 && n.ListenPort != old.ListenPort {
		if owner, used := a.allocatorLocked(n.ID).Project[n.ListenPort]; used {
			return config.Node{}, fmt.Errorf("本地端口 %d 已被「%s」占用", n.ListenPort, owner)
		}
	}
	networkChanged := a.nodeListenerSpecLocked(old) != a.nodeListenerSpecLocked(n)
	var stop []string
	if n.ListenPort == 0 {
		stop, err = a.deactivationIDsLocked([]string{n.ID})
		if err != nil {
			return config.Node{}, err
		}
		if edit != nil && !edit.ConfirmUnassign {
			for _, id := range stop {
				if a.nodeRunningLocked(id) || id == n.ID && old.Active {
					return config.Node{}, fmt.Errorf("运行状态已变化，请重新确认停用并置为未分配")
				}
			}
		}
		n.Active = false
	}
	next := *a.cfg
	next.Nodes = slices.Clone(a.cfg.Nodes)
	next.Nodes[idx] = copyNode(n)
	for i := range next.Nodes {
		if slices.Contains(stop, next.Nodes[i].ID) {
			next.Nodes[i].Active = false
		}
	}
	if edit != nil && old.SubID != "" && n.SubID == "" {
		var anchor []config.Node
		slots := make([]bool, len(a.cfg.Nodes))
		for i, current := range a.cfg.Nodes {
			slots[i] = current.ID == n.ID || nodeBelongsInGroup(current, n.Group)
			if current.ID != n.ID && nodeBelongsInGroup(current, n.Group) {
				anchor = append(anchor, current)
			}
		}
		next.Nodes = moveNodesInConfig(next.Nodes, slots, []string{n.ID}, anchor, "")
	}
	data, err := next.Encode()
	if err == nil {
		err = config.WriteAtomic(a.cfgPath, data)
	}
	if err != nil {
		return config.Node{}, err
	}
	a.cfg.Nodes = next.Nodes
	var stopped []*proxy.Server
	for _, id := range stop {
		if srv := a.servers[id]; srv != nil {
			stopped = append(stopped, srv)
		}
		delete(a.servers, id)
		delete(a.errs, id)
	}
	unlock()

	a.Logf("已更新节点「%s」", n.Name)
	a.emit(EventNodes, "")
	// Stop only the instances detached by this commit, not a newer activation.
	for _, srv := range stopped {
		_ = srv.Stop()
		a.Logf("「%s」已停止，端口 %d 已释放", srv.Name(), srv.ListenPort())
	}

	// Cosmetic edits must not interrupt a running stream.
	if networkChanged && n.ListenPort != 0 && a.serverOf(n.ID) != nil {
		if err := a.restartNode(n.ID); err != nil {
			a.Notify("error", "重启节点失败", fmt.Sprintf("「%s」：%v", n.Name, err))
		}
	}
	// 改的可能就是**全局节点自己**（地址/凭据/前置），全局节点端口那条链路
	// 必须跟着重建才会用上新配置 —— 它是一条独立链路，节点重启不会顺带刷新它。
	if networkChanged {
		a.syncGlobalNodePort()
	}
	// 域名分流的规则表可以指名任意节点：改了这个节点（地址/凭据/前置）之后，
	// 分流端口上那条出口链路同样要重建才会用上新配置。指纹里含被引用节点的
	// 配置，所以这一句只在"真的与规则有关"时才动手（见 rulePortDigest）。
	if networkChanged {
		a.syncRulesPort()
	}
	return n, nil
}

// CloneNode 克隆一个节点（新 ID、新端口、名字加"副本"）。
func (a *App) CloneNode(id string) (config.Node, error) {
	a.mu.Lock()
	idx, err := a.uniqueNodeIndexLocked(id)
	if err != nil {
		a.mu.Unlock()
		return config.Node{}, err
	}
	if idx < 0 {
		a.mu.Unlock()
		return config.Node{}, fmt.Errorf("未找到要克隆的节点")
	}
	src := a.cfg.Nodes[idx]
	dup := copyNode(src)
	dup.ID = a.newNodeIDLocked()
	dup.Group = src.GroupKey()
	dup.SubID, dup.SubOrder, dup.SubMissing, dup.NameFromSub = "", 0, false, ""
	dup.Active = false
	dup.CreatedAt = time.Now()
	dup.LastUsed = time.Time{}
	dup.LatencyMs, dup.RealMs, dup.SpeedMBps, dup.LatencyKind = 0, 0, 0, ""
	// 克隆出来的节点从没测过：连"上次成功值的时间/失败标记"一起清掉。
	// 只清数值不清标记的话，新节点会顶着原节点那份失败标记，界面把它的空值
	// 显示成"失败"（审查 #19 引入的字段，克隆路径同样得跟上）。
	dup.LatencyAt, dup.SpeedAt = time.Time{}, time.Time{}
	dup.LatencyFailed, dup.SpeedFailed = false, false
	dup.TestFailed, dup.TestedAt, dup.TestedAddr = false, time.Time{}, ""
	dup.UpBytes, dup.DownBytes, dup.StatsDay = 0, 0, config.Today()
	a.mu.Unlock()

	// 【审查 #21】克隆也必须先确认真的分到了端口，否则会把 0（=待分配）
	// 或 65536 这类坏端口写进配置里。dup 还没 append 进 a.cfg.Nodes，
	// 分配失败时什么都不用回滚，配置保持原样。
	//
	// 【审查 #28】端口探测同样放到锁外（见 allocPort），落盘前在锁内复查；
	// 名字也留到那一步在锁内最终定 —— 放锁期间另一个克隆可能已经拿走了
	// 「XX-副本」这个名字。
	if _, err := a.allocPort("", func(port int) {
		if a.cfg.Index(dup.ID) >= 0 {
			dup.ID = a.newNodeIDLocked()
		}
		dup.Group = a.normalizeGroupLocked(dup)
		dup.ListenPort = port
		dup.Name = a.uniqueNameLocked(src.Name + "-副本")
		a.cfg.Nodes = append(a.cfg.Nodes, copyNode(dup))
	}); err != nil {
		if errors.Is(err, errNoFreePort) {
			return config.Node{}, fmt.Errorf("本机没有可用的本地端口（已扫到 65535），请先释放一个端口再克隆")
		}
		return config.Node{}, err
	}

	a.Logf("已克隆节点「%s」→「%s」（本地端口 %d）", src.Name, dup.Name, dup.ListenPort)
	a.emit(EventNodes, "")
	return dup, a.Save()
}

// MoveNodes 把若干节点搬到 targetGroup 里的 beforeID 之前（beforeID 为空 = 该组末尾）。
//
// 【为什么只收 id 序列，绝不收"整批节点对象"】界面上的每一行都是 NodeView
// （统计、测试结果、运行状态都在里面），而配置里的是 Node。让界面把"整行"发回来
// 改一改再存，等于把两边字段口径的差异变成静默的数据丢失：NodeView 里没有
// LatencyError / ExitIP / PortPending，却有 LatencyFailed / SpeedFailed 这类只读结论，
// 一次往返就能把 speedMBps、测试时间戳、今日统计擦掉。只传 id 序列，"改什么"就
// 只有本函数一处，别的字段一个字都不动。
//
// 【为什么落点要表达成"某个邻居 id 之前"，而不是屏幕上的下标】
// 组内默认只渲染前 GROUP_LIMIT（200）个（见前端 store.js 的 tableRows），而排序
// 走的是完整列表。前端算出来的可见下标直接当作配置下标的话，"把第 3 行拖到第 2 行"
// 会把节点插到第 200 位之后 —— 看着换了个位置，一刷新就不见了。所以前端只报
// "我要排在哪个节点前面"，下标一律在这里按**完整** cfg.Nodes 现算。
// 这条不变量由 internal/app/movenodes_test.go 的截断场景单测钉住。
//
// 语义（前端 desktop/frontend/src/nodedrag.js 的纯函数与这里一一对应）：
//  1. 物理重排 cfg.Nodes：目标组内一批节点的相对先后 = 它们在数组里的先后，
//     **这是顺序的全局唯一真相**（不是另存一份顺序表，所以换机器/重装跟着配置走）；
//  2. 跨分组时置 Node.Group = targetGroup（空串 = 手动节点那一组）；
//  3. 订阅节点（SubID 非空）只有落在"它自己那条订阅"里才成立：目标分组与
//     SubID 不一致时**清空 SubID**，即"从订阅里取出来，变成手动节点"。
//     提取必须显式（界面会先弹一次确认），而且必须清 SubID 而不是只改 Group：
//     订阅节点的显示归属完全由 SubID 推导（见 config.Node.GroupKey），
//     留着 SubID 它下一帧就跳回原组，而且 mergeSubNodes 会继续把它当订阅节点
//     去刷远端字段 / 标成"机场已下架"（等于后台改写用户刚做的决定）。
//  4. 【使用者拍板】`targetGroup == ""`（「手动节点」那一组）与"拖到别的订阅分组"
//     走**同一条提取路径**，一个字都不特殊：拖过去就等于把它变成手动节点。
//     所以这里没有"手动组拒绝"这一支 —— 订阅节点进手动组时会被提取，
//     于是不变量"手动组里没有还带着 SubID 的节点"照样成立（它已经不带了）。
//     这也是唯一合理的解释：提取出来的节点本来就是手动节点，落到手动组正是它的
//     归宿（旧实现把这条路安全拒绝掉，逼用户先拖到别的分组再拖回来，纯属绕路）。
//
// 非法输入一律**安全拒绝**，不 panic、不半途改一半：
//   - ids 里出现配置里没有的 id → 整体报错（前端列表与配置不一致时应重拉，而不是猜）；
//   - targetGroup 不存在（订阅刚被删、界面拿的是过期列表）→ 按"手动节点那一组"处理
//     并记一条日志（与 normalizeGroupLocked 同一条判据、同一种处置）。
func (a *App) MoveNodes(ids []string, targetGroup string, beforeID string) error {
	if len(ids) == 0 {
		return nil
	}
	// 去重但**保持先后的先后**：ids 的顺序就是它们落在目标位置的先后，
	// 用 map 去重会把顺序丢掉。
	seen := make(map[string]bool, len(ids))
	ordered := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ordered = append(ordered, id)
	}
	if len(ordered) == 0 {
		return nil
	}

	a.mu.Lock()
	// 先全部校验存在性：找到一部分就动手的话，剩下的报错会留下"搬了一半"的配置。
	checkIDs := slices.Clone(ordered)
	if beforeID != "" {
		checkIDs = append(checkIDs, beforeID)
	}
	if _, err := a.nodeIndexesLocked(checkIDs); err != nil {
		a.mu.Unlock()
		return err
	}
	for _, id := range ordered {
		if a.cfg.Index(id) < 0 {
			a.mu.Unlock()
			return fmt.Errorf("未找到要移动的节点（id=%s）；列表可能已过期，请刷新后重试", id)
		}
	}

	// 目标分组的归一化只在这里做一次（前端传的是界面上的分组键，空串/手动组键都归一成空串）。
	target := strings.TrimSpace(targetGroup)
	if target != "" && a.cfg.FindSubscription(target) == nil {
		a.Logf("要移入的分组不存在（%s），这些节点改放到「手动节点」那一组", target)
		target = ""
	}

	// 【曾经在这里跳过"要移进手动组的订阅节点"，现在不再跳过】那条路走的就是
	// 下面循环里的提取分支（target == "" 时清 SubID / 清 Group），与拖到别的
	// 订阅分组完全同一条代码路径 —— 见函数注释第 4 条。这里保持"不筛选"，
	// 是为了让"提到手动组"与"提取进别的组"不可能再被两套判据分别处理而漂移。
	want := ordered

	// 【为什么要留一份搬之前的快照】下面要靠它判断"这次到底动了没有"：
	// 无效/无位移的拖动必须是一个**什么都不写**的空操作（否则每次手抖都会
	// 把订阅节点提取出来，而用户什么都没看见）。快照有两份，对应两种变化：
	//   - beforePos：被移动的这几个节点在**目标分组的先后**里各占第几位；
	//   - beforeGroup：它们各自的显示归属（跨分组 / 提取的结果）。
	beforePos := positionsInGroup(a.cfg.Nodes, want, target)
	beforeGroup := make(map[string]string, len(want))
	for _, id := range want {
		if i := a.cfg.Index(id); i >= 0 {
			beforeGroup[id] = a.cfg.Nodes[i].GroupKey()
		}
	}

	// 【槽位、锚点、归属变化都必须在改归属之前算】它们回答的都是"**移动之前**哪些
	// 节点属于目标分组"：一旦先改了 Group/SubID，被搬走的那个节点就会被算成目标组的
	// 一员（它的新归属就是目标组），于是"空出来的格子"与"新占的格子"重复计算 ——
	// 重建时同一个节点会填两格（节点翻倍），落点下标也会偏。这几件事都收在这一段里。
	// movingSet 记"这次要搬哪些节点"。它在后面还有两处用途：算槽位形状、
	// 以及找回被移动节点的内容（见 moveNodesInConfig 的 ids 参数）。
	movingSet := make(map[string]bool, len(want))
	for _, id := range want {
		movingSet[id] = true
	}
	// 谁的显示归属会变（GroupKey 是显示归属的唯一判据：订阅节点看 SubID、手动节点看 Group）。
	changed := make(map[string]bool, len(want))
	for _, n := range a.cfg.Nodes {
		if !movingSet[n.ID] {
			continue
		}
		changed[n.ID] = n.GroupKey() != target
	}
	// 落点锚点：**搬之前**就属于目标分组、且不是被移动的那些（落点下标在这上面算）。
	anchor := make([]config.Node, 0, len(a.cfg.Nodes))
	for _, n := range a.cfg.Nodes {
		if !movingSet[n.ID] && nodeBelongsInGroup(n, target) {
			anchor = append(anchor, n)
		}
	}
	// 槽位 = "目标分组的最终成员各占哪一格"（moveNodesInConfig 也复核这个等式，
	// 对不上就原样返回 —— 宁可这次不排序，也绝不复制/丢失节点）。
	//
	// 【怎么数出来的】
	//   - 目标组在**搬之前**占着的格子（含被移动者的起始格）全算：组内重排时
	//     那一格由别的成员顶上；
	//   - 留在目标组、这次不动的手动节点：它那一格就是它的；
	//   - 每个"跨组搬进来"的节点要**多占一格**（目标组成员数 +1）：优先借"搬走
	//     让出来的空位"，没有空位就借它自己原来那一格（组是空的时只有这一种）。
	slots := make([]bool, len(a.cfg.Nodes))
	free := make([]int, 0, len(a.cfg.Nodes)) // 可以借用的格子（搬走者让出来的）
	for i, n := range a.cfg.Nodes {
		switch {
		case !movingSet[n.ID]:
			if nodeBelongsInGroup(n, target) {
				slots[i] = true
				continue
			}
			if changed[n.ID] {
				// 它要搬到别的组去：这一格空出来
				free = append(free, i)
			}
		case !changed[n.ID]:
			// 组内重排：它那一格照样由别的成员顶上
			slots[i] = true
		default:
			// 跨组搬走：让出来
			free = append(free, i)
		}
	}
	// 跨组搬进来的那些各领一格。
	for _, id := range want {
		if !changed[id] {
			continue
		}
		if len(free) > 0 {
			slots[free[0]] = true
			free = free[1:]
		}
	}

	var extracted []string
	for _, id := range want {
		// 【按 id 现查下标，不要用"搬之前记下的下标"】循环里前一次可能已经改过
		// 某个节点的字段（合并时数组本身不动，但用现查更稳），而下面重建数组时
		// 它自己那一格的坐标也会变。
		idx := a.cfg.Index(id)
		if idx < 0 {
			continue
		}
		n := a.cfg.Nodes[idx]
		switch {
		case !n.IsSubNode():
			// 手动节点：只改归属。它原来在哪个分组、现在到哪个分组，由 Group 表达。
			a.cfg.Nodes[idx].Group = target
		case n.SubID == target:
			// 在自己那条订阅里挪位置：归属不变，SubID 一个字都不动。
			// 注意不动 SubOrder：组内先后**只**认数组顺序（见函数注释第 1 条），
			// 两份顺序真相迟早会打架。
		default:
			// 从订阅里取出来（显式动作，界面已确认过）。
			//
			// 【为什么"清 SubID 而不是留着"】见函数注释第 3 条：归属由 SubID 推导，
			// 留着它下一帧就跳回原组，而且 mergeSubNodes 会继续当订阅节点处理。
			//
			// 【target == "" 也走这一支，不是特例】提取出来的节点**本来就是手动节点**，
			// 落到手动组正是它的归宿；这里把 Group 一并清空（而不是只清 SubID），
			// 才是"干净的手动节点"（Group 非空只对留在某个订阅分组里的手动节点有意义）。
			a.cfg.Nodes[idx].SubID = ""
			a.cfg.Nodes[idx].Group = target
			a.cfg.Nodes[idx].SubMissing = false
			extracted = append(extracted, n.Name)
			a.Logf("「%s」已从订阅里取出，变成手动节点（分组：%s）", n.Name, groupLabel(a.cfg, target))
		}
	}

	// 归属改完了：按上面算好的槽位重建顺序。
	a.cfg.Nodes = moveNodesInConfig(a.cfg.Nodes, slots, want, anchor, beforeID)

	// 【"什么都没变"的判据为什么要写成这两条】空操作必须是**零副作用**的：不落盘、
	// 不广播（界面一收到 EventNodes 就会重拉整张表，边拖边闪）。而"变了没有"不能看
	// 数组：节点被抽出来又插回去，数组顺序多多少少会动，看数组等于永远"变了"。
	// 真正要问的是两件事：
	//   1. 组内先后变了吗？——  看这几个节点在**目标分组的先后**里各占第几位。
	//      一开始我比的是"它们之间的相对先后"（一个字符串），那是错的：**只有一个节点**
	//      时那个字符串恒等于它自己，于是单节点分组里的真实重排被一律判成空操作、
	//      顺序根本没落盘（单测第一个用例抓到的就是这个）。比位置就没这个问题，
	//      而"拖回原位"照样判得出没动（位置一模一样）。
	//   2. 归属变了吗？——  跨分组、以及"从订阅里取出来"都只体现在归属上，
	//      必须落盘，否则用户看到的是"拖过去了，重启又回去了"。
	reallyMoved := !samePositions(positionsInGroup(a.cfg.Nodes, want, target), beforePos)
	if !reallyMoved {
		for _, id := range want {
			if i := a.cfg.Index(id); i >= 0 {
				if n := a.cfg.Nodes[i]; n.GroupKey() != beforeGroup[id] {
					reallyMoved = true
					break
				}
			}
		}
	}
	if !reallyMoved {
		a.mu.Unlock()
		return nil
	}
	names := make([]string, 0, len(want))
	for _, id := range want {
		if i := a.cfg.Index(id); i >= 0 {
			names = append(names, a.cfg.Nodes[i].Name)
		}
	}
	a.mu.Unlock()

	if len(extracted) > 0 {
		a.Logf("已把 %d 个节点移出订阅（共移动 %d 个）：%s",
			len(extracted), len(want), strings.Join(extracted, "、"))
	}
	a.Logf("已调整 %d 个节点的顺序（目标分组：%s）：%s",
		len(want), groupLabel(a.cfg, target), strings.Join(names, "、"))
	// 与 UpdateNode 同一套：先广播再落盘，界面立刻重画；落盘失败也照样能刷新出真相。
	a.emit(EventNodes, "")
	return a.Save()
}

// groupLabel 返回分组 ID 的可读名字（空串 = 手动节点那一组）。
//
// 只用于日志/通知：查不到订阅记录时把 ID 原样带出来，比编一个名字诚实。
func groupLabel(cfg *config.Config, id string) string {
	if id == "" {
		return "手动节点"
	}
	if s := cfg.FindSubscription(id); s != nil && strings.TrimSpace(s.Name) != "" {
		return s.Name
	}
	return id
}

// positionsInGroup 取"这些节点在目标分组的先后里各占第几位"（下标 → 位置）。
//
// 【为什么是"位置"而不是"它们之间的相对先后"这样的字符串】判据要回答的是
// "这一次操作有没有真的改变组内顺序"。相对先后在同一时刻只有一个节点时恒为
// 它自己，压根没法表达变化（单节点分组里"把它放到末尾"会被误判成空操作，
// 真实的重排反而落不了盘）。位置就精确了：变了就是变了，没变就是没变 ——
// "拖回原位""把最后一个放到末尾"这类空操作仍然判得出没动。
//
// 只统计**属于目标分组**的节点：不在这一组的（比如刚被搬走的）在这份先后里
// 没有位置，不该参与比较。
func positionsInGroup(nodes []config.Node, ids []string, group string) map[string]int {
	pos := make(map[string]int, len(ids))
	for _, id := range ids {
		pos[id] = -1
	}
	n := 0
	for _, node := range nodes {
		if !nodeBelongsInGroup(node, group) {
			continue
		}
		if _, ok := pos[node.ID]; ok {
			pos[node.ID] = n
		}
		n++
	}
	return pos
}

// samePositions 比较两份"位置"表是否完全一致（含"都不在组里"的 -1）。
func samePositions(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// nodeBelongsInGroup 说明一个节点"落在目标分组的槽位上"要不要算数。
//
// 判据与 config.Node.GroupKey 必须一致（那是显示归属的唯一实现）：
//   - 手动组（空串）：只有手动节点算。订阅节点除非先提取，否则它永远显示在自己那条
//     订阅下 —— 这里要是把它算进来，"原地重排"的判据就会与界面看到的完全不是一回事；
//   - 订阅分组：SubID 等于它的节点算（含刚被提取出来的那些，它们的 SubID 已经清空、
//     Group 已指向这里）。
func nodeBelongsInGroup(n config.Node, group string) bool {
	if group == "" {
		return !n.IsSubNode() && strings.TrimSpace(n.Group) == ""
	}
	if n.IsSubNode() {
		return n.SubID == group
	}
	return strings.TrimSpace(n.Group) == group
}

// moveNodesInConfig 在**完整**节点数组上按"槽位"重建顺序，返回新数组。
//
// 参数（调用方必须按下面的约定取好，本函数只做算术，不再自己判归属）：
//   - nodes    移动**之后**的完整节点数组（Group / SubID 已经由调用方改好）
//   - slots    目标分组的最终成员分别落在数组的哪几格。约定：
//     `slots` 里 true 的个数**必须**等于目标分组最终成员数（len(seq)）；
//     被移动节点的起始格由调用方决定算不算（组内重排时它照样是目标组的格子）。
//   - ids      被移动的节点，顺序即它们在新位置的先后
//   - anchor   "移动之前就属于目标分组"的成员，**不含被移动的**（落点下标在这上面算）
//   - beforeID 落点：插在它前面；为空、或它不在 anchor 里 = 放在该组末尾
//
// 【为什么按槽位重建，而不是"从数组里删掉再按下标插入"】
// 数组顺序同时承担两件事：全局的分组出现顺序（界面按节点在数组里的先后建组，
// 见前端 store.js 的 nodeGroups）与组内先后。按下标插入的话，把一个节点搬到
// 另一个分组时，目标组的成员会在数组里散开 —— 界面看起来就是"这一组被拆到别处"。
// 按槽位重建天然满足：
//   - 别的分组占着的位置一个字都不变（于是它们的先后绝不可能被打乱）；
//   - 目标分组占着的位置一格不挪，只是格子里的内容按新的组内先后重排。
//
// 【为什么参数里要带 anchor，而且必须由调用方按"移动之前"取】本函数拿到的是
// **改完归属**的数组，光看它分不清"哪些是本来就属于目标组的、哪些是刚搬进来的"
// （两者现在看起来一模一样）。把这两类混在一起算过一次，代价是节点翻倍：
// 刚搬进来的那个被同时算成"原组空出的格子"与"新组的成员"，重建时多出一格没内容，
// 兜底把原节点补回去 —— 同一个节点在配置里出现两次。
//
// 形状对不上（配置被并发改坏等）时**原样返回**：宁可这次不排序，
// 也绝不能复制或丢掉节点。调用方本该在改归属前就取好这两个快照。
func moveNodesInConfig(nodes []config.Node, slots []bool, ids []string, anchor []config.Node, beforeID string) []config.Node {
	// 最终成员按"新位置"排好：锚点前半 + 被移动的（按 ids 顺序）+ 锚点后半。
	//
	// 【为什么 anchor 直接拼就够】anchor 装的是"移动前属于目标组、且不是被移动的那些"，
	// 被搬走的那些本来就不在里面；而刚搬进来的（moved）插在落点上。三段的先后
	// 就是目标组新的组内先后。其中"被搬走的"节点只体现在**别的**分组那边，
	// 它们在本组的位置由后面的重建自然让出。
	at := len(anchor)
	if beforeID != "" && beforeID != ids[len(ids)-1] {
		for i, n := range anchor {
			if n.ID == beforeID {
				at = i
				break
			}
		}
	}
	index := make(map[string]int, len(nodes))
	for i, n := range nodes {
		index[n.ID] = i
	}
	moved := make([]config.Node, 0, len(ids))
	for _, id := range ids {
		i, ok := index[id]
		if !ok {
			return nodes // 有 id 不在数组里：形状对不上，原样返回
		}
		moved = append(moved, nodes[i])
	}
	seq := make([]config.Node, 0, len(slots))
	seq = append(seq, anchor[:at]...)
	seq = append(seq, moved...)
	seq = append(seq, anchor[at:]...)

	used := 0
	for _, ok := range slots {
		if ok {
			used++
		}
	}
	if used != len(seq) {
		return nodes // 形状对不上：原样返回，绝不复制/丢失节点
	}

	// 按槽位重建：true 的格子依次取 seq 里的下一个，其余格子原样放回。
	out := make([]config.Node, 0, len(nodes))
	next := 0
	for i, n := range nodes {
		if !slots[i] {
			// 【非槽位的格子必须原样放回】它可能坐着一个"刚被搬走"的节点：
			// 归属字段已经改好了，位置留在原地。
			out = append(out, n)
			continue
		}
		out = append(out, seq[next])
		next++
	}
	return out
}

// nodeSlotsOf 算出"目标分组的成员最终落在数组的哪几格"（供单测按生产代码的同一份
// 约定构造输入；生产路径里的槽位算法与它略有不同 —— 生产还要处理"搬进来 / 搬出去"
// 两类节点的格子让渡，见 MoveNodes 里那段注释）。
//
//	slots[i] = 节点 i **移动之前**属于目标分组，或者它**改到了**目标分组
//
// 约定：true 的个数必须等于目标分组的最终成员数，由 moveNodesInConfig 复核
// （对不上就原样返回，绝不复制/丢失节点）。
func nodeSlotsOf(nodes []config.Node, target string, changed map[string]bool) []bool {
	slots := make([]bool, len(nodes))
	for i, n := range nodes {
		slots[i] = nodeBelongsInGroup(n, target) || changed[n.ID]
	}
	return slots
}

// DeleteNodes 删除若干节点，并释放它们的端口。
//
// 如果有别的节点把这个节点当前置，删除后那些节点的前置会失效，
// 这里会把它们的前置改回"直连"并明确告知，避免留下一个静默不通的配置。
func (a *App) DeleteNodes(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	result, err := a.deleteNodes(ids)
	if err != nil {
		return err
	}
	a.finishNodeDeletion(result)
	return nil
}

// GetNode 按 ID 取出节点副本。
func (a *App) GetNode(id string) (config.Node, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	idx, err := a.uniqueNodeIndexLocked(id)
	if err != nil || idx < 0 {
		return config.Node{}, false
	}
	return copyNode(a.cfg.Nodes[idx]), true
}

// NodeConfigs 返回节点配置副本（顺序与配置一致）。
//
// 注意与 stats.go 里的 Nodes() 区分：那个返回的是给界面用的视图。
func (a *App) NodeConfigs() []config.Node {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]config.Node, len(a.cfg.Nodes))
	for i, n := range a.cfg.Nodes {
		out[i] = copyNode(n)
	}
	return out
}

// CountNodes 返回节点总数。
func (a *App) CountNodes() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.cfg.Nodes)
}

// normalizeGroupLocked 校验并归一化一个节点的分组归属，返回可以落盘的取值。
//
// 必须在**已持写锁**的前提下调用：它要查订阅表（a.cfg.Subscriptions）。
//
// 【为什么非法值清成"手动节点"而不是报错】两条写入路径都在改一个**已经存在**的
// 节点：分组刚被删掉时（界面拿的是过期列表），为此把整次编辑/保存拒掉，用户会
// 卡在"改个备注都保存不了"，而报错内容与他想做的事毫无关系。清成手动节点之后
// 这一行换了组，他立刻能在界面上看见，比一个错误弹窗更清楚。
//
// 【为什么"订阅已停用（Disabled）"仍然算合法目标】停用只是不自动更新，那条分组
// 和它的节点都还在列表里；把它排除掉等于"用户想把节点收进某个分组，却因为那个
// 分组不自动更新而做不到"。
func (a *App) normalizeGroupLocked(n config.Node) string {
	// 【订阅带进来的节点一律不接受手动分组】它的归属由 SubID 推导（见
	// config.Node.GroupKey），允许设置的话下次订阅刷新会把它覆盖回推导值，
	// 界面上的分组就会自己跳回原处 —— "看起来保存成功、过一会儿又变回来"
	// 是最难解释的一种。所以这里直接把字段清成空：它永远只跟着订阅走。
	if !n.HasGroup() {
		return ""
	}
	g := strings.TrimSpace(n.Group)
	// 【判据只在这里写一次】"分组存不存在"在前端也有一份同样的实现
	// （desktop/frontend/src/nodegroup.js），两边以测试钉住同一个契约；
	// 后端这一份才是权威：界面传什么都不能绕过它。
	if a.cfg.FindSubscription(g) == nil {
		a.Logf("节点「%s」要放入的分组不存在（%s），已放回「手动节点」那一组", n.Name, g)
		return ""
	}
	return g
}

// ------------------------------------------------------------------
// 前置解析
// ------------------------------------------------------------------

// resolveFront 把节点的"前置"取值解析成一个具体的前置代理配置。
//
//	直连    → direct
//	global  → 设置里的全局前置
//	节点 ID → 用那个节点的本地端口当 SOCKS5 前置
//
// 以节点为前置时**永远走 127.0.0.1**：这是本机内部调用，
// 前置节点就算监听着 0.0.0.0 也没必要绕出去。
func (a *App) resolveFront(n config.Node) (config.Front, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.resolveFrontLocked(n)
}

func (a *App) resolveFrontLocked(n config.Node) (config.Front, error) {
	switch n.FrontKind() {
	case config.FrontDirect:
		return config.Front{Type: config.FrontTypeDirect, TimeoutMs: 10000}, nil
	case config.FrontGlobal:
		f := a.cfg.Front
		if f.TimeoutMs == 0 {
			f.TimeoutMs = 10000
		}
		return f, nil
	default:
		idx, err := a.uniqueNodeIndexLocked(n.FrontNodeID())
		if err != nil {
			return config.Front{}, err
		}
		if idx < 0 {
			return config.Front{}, fmt.Errorf("前置节点不存在，请重新选择前置")
		}
		p := a.cfg.Nodes[idx]
		return config.Front{
			Type:      config.FrontTypeSocks5,
			Host:      "127.0.0.1",
			Port:      p.ListenPort,
			Username:  p.ListenUsername,
			Password:  p.ListenPassword,
			TimeoutMs: 10000,
		}, nil
	}
}

// DescribeFront 返回某节点前置的可读描述（给界面用）。
func (a *App) DescribeFront(n config.Node) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.describeFrontLocked(n)
}

// ------------------------------------------------------------------
// 激活 / 停止
// ------------------------------------------------------------------

// ActivationPlan 是"激活某个节点"时需要连带激活的节点顺序。
type ActivationPlan struct {
	// Order 是从最前面（被依赖的）到最后面的节点 ID 顺序。
	Order []string
	// Auto 是因为"作为别人的前置"而被自动带上的节点 ID。
	Auto []string
}

// PlanActivation 计算要把这些节点激活，需要按什么顺序启动哪些节点。
//
// 规则：如果 A 以前置 B，那么必须先启动 B；顺着前置链一直往前找。
// 顺带做环路检测（配置校验也会查，但改动频率高，这里再兜一道）。
func (a *App) PlanActivation(ids []string) (ActivationPlan, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	byID := map[string]config.Node{}
	counts := map[string]int{}
	for _, n := range a.cfg.Nodes {
		byID[n.ID] = n
		counts[n.ID]++
	}

	const (
		white = 0
		gray  = 1
		black = 2
	)
	state := map[string]int{}
	var order []string
	var auto []string
	explicit := map[string]bool{}
	for _, id := range ids {
		explicit[id] = true
		if _, ok := byID[id]; !ok {
			return ActivationPlan{}, fmt.Errorf("节点不存在")
		}
	}

	var visit func(id string, chain []string) error
	visit = func(id string, chain []string) error {
		if counts[id] > 1 {
			return ambiguousNodeID()
		}
		switch state[id] {
		case black:
			return nil
		case gray:
			return fmt.Errorf("前置链形成了环路：%s", strings.Join(chain, " → "))
		}
		state[id] = gray
		n, ok := byID[id]
		if !ok {
			return fmt.Errorf("节点不存在")
		}
		if fid := n.FrontNodeID(); fid != "" {
			if err := visit(fid, append(chain, n.Name)); err != nil {
				return err
			}
		}
		state[id] = black
		order = append(order, id)
		return nil
	}

	for _, id := range ids {
		if err := visit(id, []string{byID[id].Name}); err != nil {
			return ActivationPlan{}, err
		}
	}

	// auto 从最终的启动顺序里筛出来，而不是在递归途中记录 ——
	// 这样它和 Order 的顺序一致（都是"实际启动顺序"），界面可以直接照着念
	// "将按 A → B → C 的顺序启动"。
	for _, id := range order {
		if !explicit[id] {
			auto = append(auto, id)
		}
	}
	return ActivationPlan{Order: order, Auto: auto}, nil
}

// Activate 激活若干节点（连同它们所需的前置节点）。
func (a *App) Activate(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	plan, err := a.PlanActivation(ids)
	if err != nil {
		return err
	}

	var started, failed []string
	for _, id := range plan.Order {
		a.mu.Lock()
		idx := a.indexOfLocked(id)
		if idx < 0 {
			a.mu.Unlock()
			continue
		}
		n := a.cfg.Nodes[idx]
		needPort := n.PortPending()
		a.mu.Unlock()

		// 【显式激活订阅节点 = 自动分配端口】订阅节点默认不占端口（一次导入可能上千个，
		// 不可能一人一个），但用户**指名**让它跑起来时，分配端口正是他的意图 ——
		// 否则还得先去别处点一次"启用"，多一步而且没道理。
		// 只有"激活全部 / 启动自愈"这类批量路径才跳过未分配的节点（见 ActivateAll）。
		if needPort {
			if _, err := a.allocPort(id, func(port int) {
				if i := a.indexOfLocked(id); i >= 0 {
					a.cfg.Nodes[i].ListenPort = port
				}
			}); err != nil {
				if errors.Is(err, errNoFreePort) {
					failed = append(failed, fmt.Sprintf("「%s」：本机没有可用的本地端口（已扫到 65535）", n.Name))
				} else {
					failed = append(failed, fmt.Sprintf("「%s」：分配本地端口失败：%v", n.Name, err))
				}
				continue
			}
			a.mu.Lock()
			if i := a.indexOfLocked(id); i >= 0 {
				n = a.cfg.Nodes[i]
			}
			a.mu.Unlock()
			a.Logf("已为订阅节点「%s」分配本地端口 %d", n.Name, n.ListenPort)
		}

		a.mu.Lock()
		if i := a.indexOfLocked(id); i >= 0 {
			a.cfg.Nodes[i].Active = true
		}
		already := a.servers[id] != nil && a.servers[id].Running()
		a.mu.Unlock()

		if already {
			continue
		}
		if err := a.startNode(id); err != nil {
			failed = append(failed, fmt.Sprintf("「%s」：%v", n.Name, err))
			continue
		}
		started = append(started, n.Name)
	}

	_ = a.Save()
	a.emit(EventNodes, "")

	// 【激活/停止节点为什么也要通知全局节点端口】这个口**不依赖**节点是否激活，
	// 但它依赖"节点还在、配置没变"。这里通知一次是为了守住那条不变量：
	// 任何一次可能影响"该不该监听"的动作之后，现实都必须被重新对齐一遍 ——
	// 调用方不需要知道具体判据（那正是把状态机收在一处的意义）。
	a.syncGlobalNodePort()

	if len(failed) > 0 {
		a.Notify("error", "部分节点激活失败", strings.Join(failed, "\n"))
	}
	if len(started) > 0 && len(failed) == 0 {
		a.Notify("success", "已激活", strings.Join(started, "、"))
	}
	if len(failed) > 0 {
		return fmt.Errorf("%s", strings.Join(failed, "；"))
	}
	return nil
}

// Deactivate 停止若干节点。
//
// 如果有别的**运行中的**节点把这个节点当前置，那它也会一起被停掉
// （否则那些节点会指向一个已经没人监听的端口，变成静默不通）。
func (a *App) Deactivate(ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	a.mu.RLock()
	closure, err := a.deactivationIDsLocked(ids)
	if err != nil {
		a.mu.RUnlock()
		return err
	}
	want := make(map[string]bool, len(closure))
	for _, id := range closure {
		want[id] = true
	}
	dependents := make([]string, 0)
	names := make([]string, 0)
	for _, n := range a.cfg.Nodes {
		if want[n.ID] {
			names = append(names, n.Name)
			if !containsStr(ids, n.ID) {
				dependents = append(dependents, n.Name)
			}
		}
	}
	a.mu.RUnlock()

	for id := range want {
		_ = a.stopNode(id)
	}

	a.mu.Lock()
	for i := range a.cfg.Nodes {
		if want[a.cfg.Nodes[i].ID] {
			a.cfg.Nodes[i].Active = false
		}
	}
	a.mu.Unlock()

	a.Logf("已停止：%s", strings.Join(names, "、"))
	if len(dependents) > 0 {
		a.Notify("info", "连带停止了依赖节点", strings.Join(dependents, "、"))
	}
	a.persistStats(true)
	a.emit(EventNodes, "")
	// 与 Activate 同一个理由（见那边注释）：任何可能影响"全局节点端口该不该监听"
	// 的动作之后，都只通知状态机一次，判断条件留在它自己那里。
	a.syncGlobalNodePort()
	return a.Save()
}

// ActivateAll 激活全部节点。
func (a *App) ActivateAll() error {
	a.mu.RLock()
	ids := make([]string, 0, len(a.cfg.Nodes))
	skipped := 0
	for _, n := range a.cfg.Nodes {
		if n.PortPending() {
			// 订阅导入的节点默认不占端口，也就**不该**被「激活全部」顺手拉起来：
			// 一次导入可能上千个，全起等于把本机打爆。要哪个由用户点「启用」。
			skipped++
			continue
		}
		ids = append(ids, n.ID)
	}
	a.mu.RUnlock()
	if skipped > 0 {
		a.Logf("「激活全部」跳过了 %d 个尚未启用（未分配本地端口）的订阅节点", skipped)
	}
	return a.Activate(ids)
}

// StopAll 停止全部节点。
func (a *App) StopAll() {
	a.mu.RLock()
	var pending []*helperStart
	for _, p := range a.pendingHelpers {
		p.cancel()
		pending = append(pending, p)
	}
	servers := make([]*proxy.Server, 0, len(a.servers))
	for _, s := range a.servers {
		servers = append(servers, s)
	}
	a.mu.RUnlock()

	for _, p := range pending {
		<-p.done
	}
	for _, s := range servers {
		_ = s.Stop()
	}
	a.mu.Lock()
	a.servers = map[string]*proxy.Server{}
	a.baseUp = map[string]int64{}
	a.baseDown = map[string]int64{}
	a.mu.Unlock()

	a.emit(EventNodes, "")
}

// RestartAll 重启所有正在运行的节点（前置/设置变化后调用）。
func (a *App) RestartAll() {
	a.mu.RLock()
	ids := make([]string, 0)
	for id, s := range a.servers {
		if s.Running() {
			ids = append(ids, id)
		}
	}
	a.mu.RUnlock()
	if len(ids) == 0 {
		return
	}
	a.StopAll()
	if err := a.Activate(ids); err != nil {
		a.Logf("重启节点时出错：%v", err)
	}
}

func (a *App) nodeRunningLocked(id string) bool {
	srv := a.servers[id]
	return srv != nil && srv.Running()
}

// Restart only the requested running listeners, with their front nodes first.
func (a *App) restartRunningNodes(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	order := ids
	if plan, err := a.PlanActivation(ids); err == nil {
		order = plan.Order
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var failed []string
	for _, id := range order {
		if srv := a.serverOf(id); !want[id] || srv == nil || !srv.Running() {
			continue
		}
		if err := a.restartNode(id); err != nil {
			if n, ok := a.GetNode(id); ok {
				failed = append(failed, fmt.Sprintf("「%s」：%v", n.Name, err))
			}
		}
	}
	return failed
}

// AutoActivate 按配置在启动后自动激活上次处于激活状态的节点。
func (a *App) AutoActivate() {
	a.mu.RLock()
	want := a.cfg.Settings.AutoActivateOnLaunch
	ids := make([]string, 0)
	for _, n := range a.cfg.Nodes {
		// 未分配端口的订阅节点不可能真的起来（startNode 会拒绝），所以这里也不要
		// 把它算进"上次处于激活状态"的名单里。
		if n.Active && !n.PortPending() {
			ids = append(ids, n.ID)
		}
	}
	a.mu.RUnlock()

	// 「全局节点端口」也要在启动时自动开始监听（见 globalport.go）。
	//
	// 【为什么放在"要不要自动激活节点"那个开关之外】它与节点是否激活无关：
	// 使用者要的正是"不用激活也能从这个口出去"。跟着 AutoActivateOnLaunch 走的话，
	// 关掉自动激活就等于把这个口也一起关掉了 —— 一个跟它毫无关系的开关。
	// 【为什么要等 300ms】与下面的自动激活同一个理由：此刻监听、日志、界面事件
	// 都还在陆续就位，太早起来的信息会掉在日志文件建好之前。
	a.syncGlobalNodePort()
	// 「分流端口」与它同一个道理、同一个开关之外：域名分流与"哪个节点被激活"
	// 无关（它自己按规则建出口链路）。漏了这一句，"重启程序之后分流口没起来"
	// 就只能靠用户手动去改一次设置来触发对齐。
	a.syncRulesPort()

	if !want || len(ids) == 0 {
		return
	}
	go func() {
		if !a.sleepCtx(300 * time.Millisecond) {
			return
		}
		a.Logf("启动时自动激活上次处于激活状态的节点（%d 个）", len(ids))
		if err := a.Activate(ids); err != nil {
			a.Logf("自动激活出错：%v", err)
		}
	}()
}

// ------------------------------------------------------------------
// 单个节点的启停
// ------------------------------------------------------------------

type helperStart struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (a *App) startNode(id string) error {
	a.mu.Lock()
	idx, identityErr := a.uniqueNodeIndexLocked(id)
	if identityErr != nil {
		a.mu.Unlock()
		return identityErr
	}
	if idx < 0 {
		a.mu.Unlock()
		return fmt.Errorf("节点不存在")
	}
	n := a.cfg.Nodes[idx]
	// 【未分配端口的订阅节点不能启动】net.Listen 遇到端口 0 会随便挑一个临时端口，
	// 于是"配置里写的"和"实际监听的"对不上（审查 #21 记过这个坑）。订阅节点默认不占
	// 端口（一次导入可能上千个），要它跑起来必须先由用户点「启用」分配 —— 见 Node.PortPending。
	if n.PortPending() {
		a.mu.Unlock()
		return fmt.Errorf("「%s」还没分配本地端口：订阅节点点「启用」才会分配并启动", n.Name)
	}
	// 监听地址由 AllowLan 统一决定
	n.ListenHost = a.cfg.ListenHostEffective(n)

	frontCfg, err := a.resolveFrontLocked(n)
	if err != nil {
		a.setErrLocked(id, err.Error())
		a.mu.Unlock()
		return err
	}

	// 端口占用检查：端口是"本地代理端口"，被占了必须明确报出来。
	// 注意排除节点自己 —— 重启时它自己的端口当然算"自己占着"。
	//
	// 【审查 #28】探测（systemBusy 会真的 bind 一次）放在下面放锁之后做：
	// al 与 n 是在同一把锁下取的快照，所以"端口非法 / 被本项目别的节点占用"
	// 这一半仍然是**和配置读取一致**的原子判断（纯内存查表），
	// 只有"系统占用"那一半是锁外的系统调用。放锁窗口里配置若被改动，
	// 最终以 srv.Start() 的 bind 为准 —— 那时失败同样会报出来，不会静默生效。
	al := a.allocatorLocked(id)

	// 空闲超时来自全局设置（界面「网络设置 → 空闲自动断开」默认 300s）。
	// 【别再退回 node.Timeout()】那是拨号超时（固定 15s），拿它当空闲超时
	// 会让这个设置彻底失效，并且 15 秒静默就掐断链路。
	idle := a.cfg.Settings.IdleTimeout()
	options := proxyOptionsFrom(a.cfg.Settings)
	ctx := context.Background()
	if n.Protocol == config.ProtocolTsubasa {
		select {
		case <-a.closing:
			a.mu.Unlock()
			return context.Canceled
		default:
		}
		if a.pendingHelpers[id] != nil {
			a.mu.Unlock()
			return errors.New("yamabiko 正在启动")
		}
		if a.pendingHelpers == nil {
			a.pendingHelpers = make(map[string]*helperStart)
		}
		p := &helperStart{done: make(chan struct{})}
		ctx, p.cancel = context.WithCancel(ctx)
		a.pendingHelpers[id] = p
		defer func() {
			p.cancel()
			a.mu.Lock()
			delete(a.pendingHelpers, id)
			close(p.done)
			a.mu.Unlock()
		}()
	}
	a.mu.Unlock()

	if st := al.Check(n.ListenPort); !st.Free {
		a.mu.Lock()
		a.setErrLocked(id, st.Message)
		a.mu.Unlock()
		return fmt.Errorf("%s", st.Message)
	}

	srv, err := proxy.NewServerWithOptions(n, frontCfg, idle, a.logfFor(n.Name), options)
	if err != nil {
		a.mu.Lock()
		a.setErrLocked(id, err.Error())
		a.mu.Unlock()
		return fmt.Errorf("构造失败: %w", err)
	}

	if err := srv.StartContext(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		a.mu.Lock()
		a.setErrLocked(id, err.Error())
		a.mu.Unlock()
		return err
	}

	// 【为什么必须先把旧服务摘出来、放锁之后才 Stop】
	// Stop() 会关监听、断开全部活动连接，并等内核把实例排空
	// （WireGuard 还要等收包协程退出、sing-box/mihomo 要等实例关闭），
	// 是一个**阻塞**调用。a.mu 是全局写锁，界面上的每一次读取
	// （节点列表、统计、端口自检）都得先拿它 —— 持着锁去 Stop，
	// 整个窗口就会跟着卡住，看起来就是"点了启动之后界面冻死"。
	//
	// 旧服务确实可能还在运行：从 startNode 读配置到抢锁发布之间没有锁保护，
	// 期间设置/节点可能已被改动或被另一次激活抢先发布，于是这里的
	// a.servers[id] 会是一个**监听地址与当前配置已经不同**、但仍在跑的实例。
	//
	// 【顺序】先在锁内发布新服务（任何时刻 map 里都是最新的那个），
	// 放锁后再停旧服务：
	//   - 反过来先停旧再发布，会给并发的 stopNode 留一个"map 里没有服务"
	//     的窗口，它停不掉任何东西，随后我们发布出去的新服务就没人管了
	//     （一直在监听、界面也停不掉）；
	//   - 先发布则不会漏掉新服务，而多停一次旧服务是无害的 ——
	//     Server.Stop 内部有 started 守卫，重复调用直接返回。
	a.mu.Lock()
	if ctx.Err() != nil {
		a.mu.Unlock()
		_ = srv.Stop()
		return ctx.Err()
	}
	old := a.servers[id]
	a.servers[id] = srv
	delete(a.errs, id)
	a.mu.Unlock()

	if old != nil {
		_ = old.Stop()
	}

	a.Logf("「%s」已启动，监听 %s（前置：%s；出口：%s）",
		n.Name, srv.Addr(), a.DescribeFront(n), n.Describe())
	a.emit(EventNodes, "")
	return nil
}

func (a *App) stopNode(id string) error {
	a.mu.Lock()
	p := a.pendingHelpers[id]
	if p != nil {
		p.cancel()
	}
	srv := a.servers[id]
	delete(a.servers, id)
	delete(a.errs, id)
	a.mu.Unlock()
	if p != nil {
		<-p.done
	}
	if srv != nil {
		_ = srv.Stop()
		a.Logf("「%s」已停止，端口 %d 已释放", srv.Name(), srv.ListenPort())
	}
	a.emit(EventNodes, "")
	return nil
}

func (a *App) restartNode(id string) error {
	_ = a.stopNode(id)
	return a.startNode(id)
}

// logfFor 给某条链路生成带名字前缀的日志函数。
// logfFor 是底层日志（代理 handler、内核适配层）的统一出口。
//
// 【为什么不在这里加 [节点名]】handler 自己已经加了一次（internal/proxy/handler.go 的
// Handler.logf）；两层各加一次会让每一行出现两个一模一样的方括号 —— 使用者实测日志里
// 有 400 多行是那样，又长又乱。内核适配层的日志自带 「名字」，去掉这里的前缀也不会
// 丢掉"这行属于哪个节点"的信息。参数保留是为了调用点对称，故意不再使用。
func (a *App) logfFor(_ string) func(string, ...any) {
	return func(format string, args ...any) {
		a.Logf(format, args...)
	}
}

func (a *App) setErrLocked(id, msg string) { a.errs[id] = msg }

// errOf 返回节点最近一次错误。
func (a *App) errOf(id string) string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.errs[id]
}

// ------------------------------------------------------------------
// 命名辅助
// ------------------------------------------------------------------

func (a *App) suggestNameLocked(protocol string) string {
	base := config.ProtocolLabel(protocol)
	return a.uniqueNameLocked(base)
}

func (a *App) uniqueNameLocked(base string) string {
	if strings.TrimSpace(base) == "" {
		base = "节点"
	}
	used := map[string]bool{}
	for _, n := range a.cfg.Nodes {
		used[n.Name] = true
	}
	if !used[base] {
		return base
	}
	for i := 2; i < 10000; i++ {
		cand := fmt.Sprintf("%s-%d", base, i)
		if !used[cand] {
			return cand
		}
	}
	return base + "-" + config.NewID()
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
