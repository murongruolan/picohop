/**
 * 右键菜单 / 子菜单的定位判定（T2.6 语义：优先上翻 → 两侧都不够再夹 → 整屏装不下才压矮+滚）。
 *
 * 【这些用例为什么能红（不是装饰性的"类名存在"断言）】
 * 断言的是**可算的数字**：菜单矩形的左/上边缘、以及"菜单底部有没有超出视口"。
 * 把 src/menuplace.js 换回"估高"那套（忽略传入的 height、直接用 440 顶掉），
 * 下面第 ① 组立刻变红 —— 这正是这次要修的那个 bug 的机器判据。
 *
 * 【T2.6 改了规则，所以旧断言必须跟着改】老规则是"上滑到刚好贴住下沿留白"，
 * 新规则是"整体翻到指针上方（底边贴指针）"。例如 y=645、h=543 时：
 *   老：top = 701 - 8 - 543 = 150（菜单顶部离指针 495px，第一项离指针很远）
 *   新：top = 645 - 543 = 102（菜单底边正好落在指针处，往下越长越往上长）
 * 保留老断言等于把已修掉的行为钉回测试里，所以下面全部按新语义重写。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import {
  placeMenu,
  placeSubmenu,
  scrollHints,
  MENU_EDGE_MARGIN,
  viewportSize,
} from '../src/menuplace.js'

/** 视口 1164x701 是开发机上真机量到的值（见报告里的真机数据）。 */
const VW = 1164
const VH = 701

/** 真机上节点右键菜单的实测尺寸（15 项 + 3 条分隔线 + 标题）。 */
const MENU_W = 237
const MENU_H = 543

/** 视口能完整装下一份菜单的判定线：VH - 2*margin = 685。 */
const FIT_H = VH - MENU_EDGE_MARGIN * 2

const place = (o) =>
  placeMenu({ viewportWidth: VW, viewportHeight: VH, width: MENU_W, height: MENU_H, ...o })

// ---------------------------------------------------------------------------
// ① 底部溢出：贴底下边缘右键（真机上复现的那个场景）
// ---------------------------------------------------------------------------
test('贴底下边缘右键：整份菜单翻到指针上方，底边贴指针、不出视口', () => {
  const r = place({ x: 300, y: 645 })
  assert.equal(r.top, 645 - MENU_H, '菜单底边贴在指针处（优先上翻）')
  assert.equal(r.placement, 'up')
  assert.equal(r.flippedUp, true)
  assert.ok(r.top >= MENU_EDGE_MARGIN, `顶部 ${r.top} 不得越过上沿留白`)
  assert.ok(r.top + MENU_H <= VH - MENU_EDGE_MARGIN, '底部不越界')
  assert.equal(r.scrollable, false, '543 的菜单在 701 的视口里放得下，不该出现滚动条')
})

test('指针在视口上半部：正常向下弹，不动 top', () => {
  const r = place({ x: 300, y: 100 })
  assert.equal(r.top, 100)
  assert.equal(r.placement, 'down')
  assert.equal(r.shifted, false)
})

test('指针在 y=690（贴底 11px）：上翻，而不是甩到"贴住下沿留白"', () => {
  const r = place({ x: 300, y: 690 })
  assert.equal(r.placement, 'up')
  assert.equal(r.top, 690 - MENU_H, '147：底边贴指针')
  assert.notEqual(r.top, VH - MENU_EDGE_MARGIN - MENU_H, '老规则（150）已经作废')
})

test('指针在 y=400（上下单侧都略超）：夹取，保证 100% 完整露出', () => {
  const r = place({ x: 300, y: 400 })
  assert.equal(r.placement, 'clamped')
  assert.equal(r.top, VH - MENU_EDGE_MARGIN - MENU_H, '夹到上限 150')
  assert.ok(r.top >= MENU_EDGE_MARGIN && r.top + MENU_H <= VH - MENU_EDGE_MARGIN)
})

test('菜单高度正好等于可用高度（vh-2*margin）：能装下，走夹取不压矮', () => {
  const r = place({ x: 300, y: 645, height: FIT_H })
  assert.equal(r.scrollable, false, '刚好装得下就不该滚')
  assert.equal(r.top, MENU_EDGE_MARGIN)
  assert.equal(r.maxHeight, FIT_H)
})

// ---------------------------------------------------------------------------
// ② 右侧溢出
// ---------------------------------------------------------------------------
test('贴着右边缘右键：菜单不超出视口右边缘（右展不够则左翻）', () => {
  const r = place({ x: VW - 4, y: 200 })
  assert.ok(r.left + MENU_W <= VW, `菜单右边 ${r.left + MENU_W} 不得超出视口宽 ${VW}`)
  assert.equal(r.hPlacement, 'left')
  assert.equal(r.left, VW - 4 - MENU_W, '贴指针左边缘展开')
})

test('左右两侧都不够（指针在中间、菜单很宽）：夹进视口', () => {
  const r = place({ x: 600, y: 200, width: 700 })
  assert.ok(600 + 700 > VW - MENU_EDGE_MARGIN, '前提：右侧放不下')
  assert.ok(600 - 700 < MENU_EDGE_MARGIN, '前提：左侧也放不下')
  assert.equal(r.hPlacement, 'clamped')
  assert.equal(r.left, VW - MENU_EDGE_MARGIN - 700, '夹到右沿留白，整块仍在视口内')
  assert.equal(r.left + 700, VW - MENU_EDGE_MARGIN)
})

test('右侧放不下、左侧放得下：向左翻（贴着指针左边缘展开）', () => {
  const r = place({ x: VW - 200, y: 200 })
  assert.equal(r.hPlacement, 'left')
  assert.equal(r.left, VW - 200 - MENU_W)
})

test('超宽的菜单（比视口还宽）也不越右：靠自身的 max-width 处理', () => {
  const r = placeMenu({ x: 500, y: 200, width: VW + 200, height: 100, viewportWidth: VW, viewportHeight: VH })
  assert.equal(r.left, MENU_EDGE_MARGIN, '夹不到就贴左边留白，绝不给出负坐标')
})

// ---------------------------------------------------------------------------
// ③ 菜单比视口还高：钉在顶部 + 可滚，而不是溢出
// ---------------------------------------------------------------------------
test('菜单高于视口：贴顶、可滚，且不越界', () => {
  const tall = VH + 260
  const r = place({ x: 120, y: 400, height: tall })
  assert.equal(r.scrollable, true)
  assert.equal(r.placement, 'scroll')
  assert.equal(r.top, MENU_EDGE_MARGIN, '装不下时钉在顶部，让用户从第一项开始看')
  assert.equal(r.maxHeight, FIT_H, '可用高度 = 视口高 - 上下留白')
  assert.equal(r.top + r.maxHeight, VH - MENU_EDGE_MARGIN, '滚动区底部同样不越界')
})

test('菜单高于视口时，滚动区最大高度必须小于菜单自然高度（否则等于没滚）', () => {
  const tall = VH + 260
  const r = place({ x: 120, y: 400, height: tall })
  assert.ok(r.maxHeight < tall, `maxHeight ${r.maxHeight} 应小于菜单高 ${tall}`)
})

// ---------------------------------------------------------------------------
// ④ 正常情况：空间够就贴着指针，且 maxHeight 不产生副作用
// ---------------------------------------------------------------------------
test('空间充足（下方放得下整份菜单）：贴着指针弹出', () => {
  const r = place({ x: 240, y: 120 })
  assert.deepEqual(
    { left: r.left, top: r.top, scrollable: r.scrollable, shifted: r.shifted },
    { left: 240, top: 120, scrollable: false, shifted: false },
  )
  assert.ok(r.maxHeight >= MENU_H, 'maxHeight 不能小于菜单本身，否则会凭空出现滚动条')
})

test('鼠标贴左上角：不出现负坐标', () => {
  const r = place({ x: 0, y: 0 })
  assert.equal(r.left, MENU_EDGE_MARGIN)
  assert.equal(r.top, MENU_EDGE_MARGIN)
})

test('还没量到尺寸（height 缺失/NaN）不会算出 NaN 或负 top', () => {
  const r = placeMenu({ x: 100, y: 300, width: NaN, height: NaN, viewportWidth: VW, viewportHeight: VH })
  assert.ok(Number.isFinite(r.left) && Number.isFinite(r.top))
  assert.equal(r.top, 300)
  assert.ok(r.left >= MENU_EDGE_MARGIN)
})

// ---------------------------------------------------------------------------
// ⑤ anchorTop：整体相对指针上移（日志菜单/小箭头锚点用）
// ---------------------------------------------------------------------------
test('anchorTop：整体相对指针上移，且仍被夹在视口内', () => {
  const sub = { width: 190, height: 200 }
  const down = placeMenu({ x: 700, y: 400, ...sub, viewportWidth: VW, viewportHeight: VH })
  const up = placeMenu({ x: 700, y: 400, ...sub, anchorTop: 6, viewportWidth: VW, viewportHeight: VH })
  assert.equal(up.top, down.top - 6)
})

// ---------------------------------------------------------------------------
// ⑥ 真机那个 bug 的"防复发"判据：菜单再长一项也不会越界
// ---------------------------------------------------------------------------
test('菜单每加一项（+30px）：底部永远不越界', () => {
  for (const extra of [0, 30, 60, 90, 300, 900]) {
    const h = MENU_H + extra
    const r = place({ x: 300, y: 645, height: h })
    const bottom = r.top + Math.min(h, r.maxHeight)
    assert.ok(
      bottom <= VH - MENU_EDGE_MARGIN,
      `菜单高 ${h} 时底部 ${bottom} 越界了（视口 ${VH}）`,
    )
    assert.ok(r.top >= MENU_EDGE_MARGIN, `菜单高 ${h} 时顶部 ${r.top} 越界了`)
  }
})

test('【防复发判据】用真实高度而不是任何常数：高度一变，落点立刻跟着变', () => {
  const a = place({ x: 300, y: 645, height: 543 })
  const b = place({ x: 300, y: 645, height: 573 })
  assert.equal(a.top - b.top, 30, '菜单长高 30px，落点必须同步上移 30px（估高那套不会动）')
})

test('【压矮回环判据】被压矮后的高度（= 自己 maxHeight）再喂进来，落点不再变化', () => {
  const tall = VH + 260
  const r1 = place({ x: 120, y: 400, height: tall })
  // 真机上第二遍量到的 offsetHeight 就是 maxHeight（被 max-height 压过的那份）
  const r2 = place({ x: 120, y: 400, height: r1.maxHeight })
  assert.equal(r2.top, r1.top, '压矮后再量不会把菜单又挪走一格（这就是 >2px 阈值的意义）')
  assert.equal(r2.scrollable, false, '685 正好装得下，所以第二遍不该再判成"要滚"')
})

// ---------------------------------------------------------------------------
// ⑦ 子菜单「移到分组」：按父项视口矩形定位，先右后左、先下后上、装不下才滚
// ---------------------------------------------------------------------------
const placeSub = (o) =>
  placeSubmenu({ width: 190, height: 200, viewportWidth: VW, viewportHeight: VH, ...o })

test('子菜单：父项在中间，贴在右侧并与顶部对齐', () => {
  const r = placeSub({ itemRect: { left: 100, right: 300, top: 300, bottom: 330 } })
  assert.equal(r.side, 'right')
  assert.equal(r.left, 300 + 2, '右边缘 + gap')
  assert.equal(r.top, 300)
  assert.equal(r.placement, 'down')
  assert.equal(r.scrollable, false)
  assert.equal(r.maxHeight, 200, 'maxHeight 不小于自然高度，不凭空出现滚动条')
})

test('子菜单：父项贴着视口右边缘 → 翻到左侧（不再被推到窗口外面）', () => {
  const r = placeSub({ itemRect: { left: 1000, right: 1150, top: 300, bottom: 330 } })
  assert.equal(r.side, 'left')
  assert.equal(r.left, 1000 - 2 - 190, '左边缘 = 父项左边缘 - gap - 宽度')
  assert.ok(r.left >= MENU_EDGE_MARGIN && r.left + 190 <= VW)
})

test('子菜单：两侧都放不下（窄视口）→ 夹进视口，绝不给出负坐标', () => {
  const r = placeSubmenu({
    itemRect: { left: 100, right: 300, top: 300, bottom: 330 },
    width: 190,
    height: 200,
    viewportWidth: 400,
    viewportHeight: VH,
  })
  assert.equal(r.side, 'clamped')
  assert.equal(r.left, MENU_EDGE_MARGIN)
  assert.ok(r.left >= 0)
})

test('子菜单：父项贴着视口底边 → 向上翻，底边贴父项底边（这就是它原来的裁断 bug）', () => {
  const r = placeSub({ itemRect: { left: 100, right: 300, top: 600, bottom: 630 } })
  assert.equal(r.placement, 'up')
  assert.equal(r.flipped, true)
  assert.equal(r.top, 630 - 200, '底边贴父项底边')
  assert.ok(r.top + 200 <= VH - MENU_EDGE_MARGIN)
})

test('子菜单：上下单侧都略超 → 夹取，保证完整露出', () => {
  const r = placeSub({ itemRect: { left: 100, right: 300, top: 100, bottom: 130 }, height: 650 })
  assert.equal(r.placement, 'clamped')
  assert.equal(r.top, VH - MENU_EDGE_MARGIN - 650)
})

test('子菜单：比视口还高 → 钉住 + 独立 maxHeight + 可滚', () => {
  const r = placeSub({ itemRect: { left: 100, right: 300, top: 300, bottom: 330 }, height: VH + 40 })
  assert.equal(r.placement, 'scroll')
  assert.equal(r.scrollable, true)
  assert.equal(r.top, MENU_EDGE_MARGIN)
  assert.equal(r.maxHeight, FIT_H)
})

test('子菜单：父项矩形缺失时退化成"贴左上留白"，不产生 NaN', () => {
  const r = placeSub({})
  assert.ok(Number.isFinite(r.left) && Number.isFinite(r.top))
  assert.ok(r.left >= MENU_EDGE_MARGIN && r.top >= MENU_EDGE_MARGIN)
})

// ---------------------------------------------------------------------------
// ⑧ viewportSize
// ---------------------------------------------------------------------------
test('viewportSize 读 documentElement 的 clientWidth/clientHeight', () => {
  const fake = { documentElement: { clientWidth: 1000, clientHeight: 640 } }
  assert.deepEqual(viewportSize(fake), { width: 1000, height: 640 })
})

test('viewportSize 在拿不到 document 时给出正数，不返回 0（0 会让夹取退化成负数）', () => {
  const s = viewportSize(null)
  assert.ok(s.width > 0 && s.height > 0)
})

// ---------------------------------------------------------------------------
// ⑨ 滚动提示条（T2.6 第 3 步：消灭"看起来像被切了"）
// ---------------------------------------------------------------------------
test('scrollHints：内容装得下 → 不提示、可滚为假', () => {
  assert.deepEqual(scrollHints({ scrollTop: 0, clientHeight: 300, scrollHeight: 300 }), {
    canUp: false,
    canDown: false,
    scrollable: false,
  })
})

test('scrollHints：在最顶部 → 只有"下面还有"', () => {
  const h = scrollHints({ scrollTop: 0, clientHeight: 100, scrollHeight: 300 })
  assert.equal(h.canUp, false)
  assert.equal(h.canDown, true)
  assert.equal(h.scrollable, true)
})

test('scrollHints：滚到中间 → 上下都提示', () => {
  const h = scrollHints({ scrollTop: 100, clientHeight: 100, scrollHeight: 300 })
  assert.equal(h.canUp, true)
  assert.equal(h.canDown, true)
})

test('scrollHints：滚到底 → 只剩"上面还有"', () => {
  const h = scrollHints({ scrollTop: 200, clientHeight: 100, scrollHeight: 300 })
  assert.equal(h.canUp, true)
  assert.equal(h.canDown, false, '到底时下箭头必须消失，否则提示会永远挂着')
})

test('scrollHints：1px 取整误差不触发提示（否则滚到底会闪一下）', () => {
  const h = scrollHints({ scrollTop: 199, clientHeight: 100, scrollHeight: 300, tolerance: 1 })
  assert.equal(h.canDown, false, '差 1px 当作到底')
})
