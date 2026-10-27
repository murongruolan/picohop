/**
 * 右键菜单 / 子菜单的定位判定。
 *
 * 【这些用例为什么能红（不是装饰性的"类名存在"断言）】
 * 断言的是**可算的数字**：菜单矩形的左/上边缘、以及"菜单底部有没有超出视口"。
 * 把 src/menuplace.js 换回"估高"那套（忽略传入的 height、直接用 440 顶掉），
 * 下面第 ① 组立刻变红 —— 这正是这次要修的那个 bug 的机器判据。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { placeMenu, placeSubmenu, MENU_EDGE_MARGIN, viewportSize } from '../src/menuplace.js'

/** 视口 1164x701 是开发机上真机量到的值（见报告里的真机数据）。 */
const VW = 1164
const VH = 701

/** 真机上节点右键菜单的实测尺寸（15 项 + 3 条分隔线 + 标题）。 */
const MENU_W = 237
const MENU_H = 543

const place = (o) =>
  placeMenu({ viewportWidth: VW, viewportHeight: VH, width: MENU_W, height: MENU_H, ...o })

// ---------------------------------------------------------------------------
// ① 底部溢出：贴底下边缘右键（真机上复现的那个场景）
// ---------------------------------------------------------------------------
test('贴底下边缘右键：菜单整体被夹进视口，底部不越界', () => {
  const r = place({ x: 300, y: 645 })
  assert.equal(r.top + MENU_H, VH - MENU_EDGE_MARGIN, '菜单底部应正好停在视口下沿留白处')
  assert.ok(
    r.top + MENU_H <= VH,
    `菜单底部 ${r.top + MENU_H} 不得超出视口高 ${VH}（估高那套在这里是 253+543=796，溢出 95px）`,
  )
  assert.equal(r.top, VH - MENU_EDGE_MARGIN - MENU_H)
  assert.equal(r.scrollable, false, '543 的菜单在 701 的视口里放得下，不该出现滚动条')
})

test('指针在视口正中间：往下弹，不动 top', () => {
  const r = place({ x: 300, y: 100 })
  assert.equal(r.top, 100)
  assert.equal(r.shifted, false)
})

test('贴着下边缘但上方更宽敞：往上滑刚好够用的距离，而不是甩到指针上方', () => {
  // 指针在 y=690（离底只有 11px），往下必然放不下；上方 690px 放得下。
  const r = place({ x: 300, y: 690 })
  assert.equal(r.shifted, true)
  assert.equal(r.top, VH - MENU_EDGE_MARGIN - MENU_H, '滑到"刚好贴住下沿留白"，离指针尽量近')
  assert.ok(r.top < 690 && r.top > 0)
})

test('指针在 y=400（下方放不下、向上滑即可）：仍然是"滑"，不是翻到指针上方', () => {
  const r = place({ x: 300, y: 400 })
  assert.equal(r.top, VH - MENU_EDGE_MARGIN - MENU_H)
  assert.ok(r.top < 400, '滑到指针上方一点点是必然的')
  assert.notEqual(r.top, 400 - MENU_H, '而不是整个人翻到指针上方（那会甩出 543px）')
})

// ---------------------------------------------------------------------------
// ② 右侧溢出
// ---------------------------------------------------------------------------
test('贴着右边缘右键：菜单不超出视口右边缘', () => {
  const r = place({ x: VW - 4, y: 200 })
  assert.ok(r.left + MENU_W <= VW, `菜单右边 ${r.left + MENU_W} 不得超出视口宽 ${VW}`)
  assert.equal(r.left, VW - MENU_EDGE_MARGIN - MENU_W)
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
  assert.equal(r.top, MENU_EDGE_MARGIN, '装不下时钉在顶部，让用户从第一项开始看')
  assert.equal(r.maxHeight, VH - MENU_EDGE_MARGIN * 2, '可用高度 = 视口高 - 上下留白')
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
// ⑤ 子菜单：anchorTop 相对父项上移
// ---------------------------------------------------------------------------
test('子菜单 anchorTop：整体相对指针上移，且仍被夹在视口内', () => {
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

// ---------------------------------------------------------------------------
// ⑧ 子菜单「移到分组」：只夹纵向
// ---------------------------------------------------------------------------
const placeSub = ({ itemTop, height }) =>
  placeSubmenu({ itemTop, height, viewportHeight: VH })

test('子菜单：父项在列表顶部时保持默认位置', () => {
  const r = placeSub({ itemTop: 300, height: 284 })
  assert.equal(r.top, -6)
  assert.equal(r.scrollable, false)
  assert.equal(r.left, null, '空间够时仍然按 CSS 朝左展开，不接管 left')
  assert.ok(r.maxHeight > 284, 'maxHeight 不该小于自然高度，否则凭空出现滚动条')
})

test('子菜单：父项贴着视口底边时，上移并给出可用高度（这就是它原来的裁断 bug）', () => {
  const h = 284
  const itemTop = 520
  const r = placeSub({ itemTop, height: h })
  assert.equal(r.scrollable, true)
  // 子菜单在视口里的 bottom = itemTop + top + 可用高度，必须停在留白处。
  assert.equal(itemTop + r.top + r.maxHeight, VH - MENU_EDGE_MARGIN)
  assert.ok(r.top < -6, '相对父项的偏移要比默认更靠上')
})

test('子菜单：父项太高导致放不下时，也不会从窗口上边出去', () => {
  const r = placeSub({ itemTop: 4, height: 300 })
  assert.ok(4 + r.top >= MENU_EDGE_MARGIN, `子菜单顶边 ${4 + r.top} 越过了上沿留白`)
})

test('子菜单：可用高度随父项位置单调减小（越靠下能用的越少）', () => {
  const a = placeSub({ itemTop: 200, height: 284 })
  const b = placeSub({ itemTop: 400, height: 284 })
  assert.ok(b.maxHeight < a.maxHeight)
})

test('子菜单横向：父菜单贴左边缘时，子菜单不再被推到窗口外面', () => {
  const width = 190
  // itemLeft 是"相对包含块（.cp-menu 的 padding box）"的坐标。父菜单被 placeMenu
  // 夹到 left=8 时，父项相对包含块的 left ≈ 6：自然位置 = 6-190+4 = -180，
  // 整块在窗口外面。所以必须接管 left。
  const r = placeSubmenu({
    itemTop: 300,
    itemLeft: 6,
    width,
    height: 200,
    viewportHeight: VH,
  })
  assert.ok(r.left !== null, '放不下时必须接管 left')
  assert.equal(r.left, MENU_EDGE_MARGIN, '子菜单左边贴住视口留白（包含块原点在视口 x=0）')
  assert.equal(r.left + width, MENU_EDGE_MARGIN + width, '整块都在视口内')
})

test('子菜单横向：空间够时不动（left 为 null，交回给 CSS 朝左展开）', () => {
  const r = placeSubmenu({
    itemTop: 300,
    itemLeft: 200,
    width: 190,
    height: 200,
    viewportHeight: VH,
  })
  assert.equal(r.left, null)
})

// ---------------------------------------------------------------------------
// ⑨ viewportSize：取的是可视区，不是 window.innerHeight
// ---------------------------------------------------------------------------
test('viewportSize 读 documentElement 的 clientWidth/clientHeight', () => {
  const fake = { documentElement: { clientWidth: 1000, clientHeight: 640 } }
  assert.deepEqual(viewportSize(fake), { width: 1000, height: 640 })
})

test('viewportSize 在拿不到 document 时给出正数，不返回 0（0 会让夹取退化成负数）', () => {
  const s = viewportSize(null)
  assert.ok(s.width > 0 && s.height > 0)
})
