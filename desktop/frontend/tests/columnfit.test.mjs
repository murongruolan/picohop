/**
 * columnfit.js（首次打开 / 缩放窗口时的列宽自适应）的验证脚本（node --test）。
 *
 * 【为什么这些用例值得单独写】"另一台电脑上首次打开，表头被挤到换行"这件事，
 * 在真机上复现要一台更窄的机器或改缩放；而它的核心是一段纯算术 —— 抽成纯函数之后，
 * 窄窗口、极窄窗口、有用户自定义、宽度记录里有已删除的列、可见列变化，
 * 全都能在这里一次性钉住。
 *
 * 【这里验的是"算得对"，不是"画出来对"】本文件全部在没有 DOM 的 Node 里跑：
 * 它证明的是"每列 >= 表头下限、总宽 == 可用宽度、最后一列吃零头"这些**数字关系**。
 * 「字体换算成像素」这一步是估算（estimateTextWidth），所以下面每一处断言都留了
 * 保守余量，而不是要求估算值等于某个精确数。真窗口里的观感（1280×720 下
 * 「延迟(ms)」是否真的不换行）本设施验不了，见文件末尾的说明。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { ALL_COLUMNS, DEFAULT_VISIBLE, MIN_COL_WIDTH, columnByKey } from '../src/columns.js'
import {
  CELL_PADDING_PX,
  SORT_ICON_PX,
  estimateTextWidth,
  fitColumnWidths,
  headerMinWidth,
} from '../src/columnfit.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

/** 当前可见的列定义（按 DEFAULT_VISIBLE 的顺序，最后一个是填充列）。 */
const defaultCols = () => DEFAULT_VISIBLE.map(columnByKey)

/** 一套布局里每一列的下限之和。 */
const sum = (o) => Object.values(o).reduce((a, b) => a + b, 0)

/** 断言：没有任何一列低于它的表头下限（下限本身就是"表头不该换行"的门槛）。 */
function assertNoColumnBelowHeaderFloor(widths, cols, minColWidth = MIN_COL_WIDTH) {
  for (const c of cols) {
    const floor = headerMinWidth(c, { minColWidth })
    assert.ok(
      widths[c.key] >= floor,
      `「${c.label}」被压到 ${widths[c.key]}px，低于表头下限 ${floor}px（表头会换行/被切）`,
    )
  }
}

// ---------------------------------------------------------------------------
// 一、表头下限本身
// ---------------------------------------------------------------------------

test('表头下限：扣掉内边距与排序图标后仍放得下标签', () => {
  for (const c of ALL_COLUMNS) {
    const floor = headerMinWidth(c, { minColWidth: MIN_COL_WIDTH })
    const textRoom = floor - CELL_PADDING_PX - SORT_ICON_PX
    assert.ok(
      textRoom >= estimateTextWidth(c.label),
      `「${c.label}」：可用文字宽度 ${textRoom}px < 标签估算宽度 ${estimateTextWidth(c.label)}px`,
    )
    assert.ok(floor >= MIN_COL_WIDTH, `「${c.label}」的下限低于全局拖拽下限`)
  }
})

test('表头下限：估算把汉字按满宽算，别把「延迟(ms)」算成放得下', () => {
  // 汉字 13px / ASCII 7px：这是这套估算的全部前提。写错的话所有下限都会偏窄。
  assert.equal(estimateTextWidth('延迟'), 26)
  assert.equal(estimateTextWidth('(ms)'), 28)
  assert.equal(estimateTextWidth('延迟(ms)'), 54)
  assert.equal(estimateTextWidth(''), 0)
  // 纯 ASCII 的列名（TLS）本来就短：下限不该因为估算而明显变大
  const tlsFloor = headerMinWidth({ key: 'tls', label: 'TLS', min: 56 })
  assert.ok(
    tlsFloor <= 56 + 8,
    `「TLS」这种短标签的下限不该被撑到 ${tlsFloor}px（内边距 + 排序图标之外只剩几个像素）`,
  )
})

// ---------------------------------------------------------------------------
// 二、首次打开：按可用宽度分配，且没人低于下限
// ---------------------------------------------------------------------------

test('首次打开（1280 宽）：总宽精确等于可用宽度，且每列都放得下表头', () => {
  const cols = defaultCols()
  const avail = 1265
  const w = fitColumnWidths({ available: avail, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })

  assert.equal(sum(w), avail, '四舍五入的零头必须归到最后一列，总宽不能差 1px')
  assertNoColumnBelowHeaderFloor(w, cols)
  // 默认八列的表头下限之和是 719px（见下面"极窄窗口"那条用例）：可用宽度只要不小于它，
  // 就必须精确铺满，不该出现横向滚动。
  assert.ok(
    sum(w) >= 719,
    `总宽 ${sum(w)}px 不该低于"八列下限之和"，否则说明有列被压到表头以下`,
  )
})

test('首次打开（1920 宽）：宽裕时按比例分，长列拿得多', () => {
  const cols = defaultCols()
  const avail = 1900
  const w = fitColumnWidths({ available: avail, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.equal(sum(w), avail)
  assertNoColumnBelowHeaderFloor(w, cols)
  // 「地址」声明宽度 300（最长），「类型」106：宽裕时地址必须明显更宽
  assert.ok(w.server > w.protocol, '按比例分配时「地址」应该比「类型」宽')
  assert.ok(w.name > w.listenPort, '「别名」（208）应该比「本地端口」（100）宽')
})

test('窄窗口（1000 宽）：列变窄但一个都不低于下限', () => {
  const cols = defaultCols()
  const avail = 994
  const w = fitColumnWidths({ available: avail, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assertNoColumnBelowHeaderFloor(w, cols)
  // 下限之和 719 < 994，所以仍然放得下：没有横向滚动的必要
  assert.equal(sum(w), avail)
  // 最宽的那一列也被压缩了（证明"按可用宽度分配"确实起作用）
  assert.ok(w.server < 300, `「地址」应被压到 300 以下，实际 ${w.server}`)
})

test('极窄窗口（下限都放不下）：每列取下限，整表横向滚动而不是把列压塌', () => {
  const cols = defaultCols()
  // 719 是默认八列的表头下限之和：比它小就是"再分也分不下去"的区间
  const avail = 500
  const w = fitColumnWidths({ available: avail, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.equal(sum(w), 719, '极窄区间里每列都取下限，总宽 = 下限之和')

  assertNoColumnBelowHeaderFloor(w, cols)
  for (const c of cols) {
    assert.ok(w[c.key] > 0, `「${c.label}」不能是 0 宽（列会叠在一起）`)
    assert.ok(Number.isFinite(w[c.key]), `「${c.label}」的宽度必须是有限数`)
  }
  // 【关键】这时候**不**把总宽硬压到可用宽度：宁可横向滚动，也不让表头换行
  assert.ok(sum(w) > avail, '极窄时应保持下限总宽（触发横向滚动），而不是继续压缩')
})

test('边界：可用宽度正好等于下限之和时，既不滚动也不压塌', () => {
  const cols = defaultCols()
  const w = fitColumnWidths({ available: 719, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.equal(sum(w), 719, '正好放得下时必须精确铺满（此时不该有横向滚动条）')
  assertNoColumnBelowHeaderFloor(w, cols)
  // 再少 1px 就进入"每列取下限"的区间，结果不再随可用宽度缩小
  const under = fitColumnWidths({ available: 718, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.equal(sum(under), 719, '低于下限之和以后，总宽不再跟着可用宽度缩')
  assert.deepEqual(under, w, '这一区间里布局是稳定的（不会越缩越窄）')
})

test('可用宽度还没量出来（0 / 负数 / 非数）：返回 null，调用方保持现状', () => {
  const cols = defaultCols()
  for (const bad of [0, -100, NaN, undefined, null, '']) {
    assert.equal(
      fitColumnWidths({ available: bad, cols, minColWidth: MIN_COL_WIDTH }),
      null,
      `available=${String(bad)} 时不该返回一份宽度`,
    )
  }
  assert.equal(
    fitColumnWidths({ available: 1000, cols: [], minColWidth: MIN_COL_WIDTH }),
    null,
    '没有可见列时不该返回一份宽度（否则表格会变成白板）',
  )
})

test('只剩一列（就是填充列）：它自己吃满整个宽度', () => {
  const cols = [columnByKey('server')]
  const w = fitColumnWidths({ available: 900, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.equal(w.server, 900)
})

// ---------------------------------------------------------------------------
// 三、与"用户自定义"的边界
// ---------------------------------------------------------------------------

test('用户自定义过列宽：记录里那些列当作下限，且不许低于表头下限', () => {
  const cols = defaultCols()
  // 用户把「类型」拖到 200px 宽
  const w = fitColumnWidths({
    available: 1265,
    cols,
    storedWidths: { protocol: 200 },
    minColWidth: MIN_COL_WIDTH,
  })
  assert.ok(w.protocol >= 200, `用户拖到的 200px 必须被尊重（实际 ${w.protocol}）`)
  assertNoColumnBelowHeaderFloor(w, cols)
  assert.equal(sum(w), 1265)
})

test('用户把某列拖到低于目录下限：仍不低于"表头下限"（拖不坏表头）', () => {
  const cols = defaultCols()
  const w = fitColumnWidths({
    available: 1265,
    cols,
    storedWidths: { latency: 56 },
    minColWidth: MIN_COL_WIDTH,
  })
  const floor = headerMinWidth(columnByKey('latency'), { minColWidth: MIN_COL_WIDTH })
  assert.ok(w.latency >= floor, '「延迟(ms)」的宽度不能低于它自己的表头下限')
})

test('宽度记录里含已删除/已隐藏的列：安全忽略，不影响结果', () => {
  const cols = defaultCols()
  const base = fitColumnWidths({ available: 1265, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  const withGhost = fitColumnWidths({
    available: 1265,
    cols,
    // totalConn 在老版本里可能是可见列；'已删除的列' 是纯粹不存在的 key
    storedWidths: { totalConn: 300, 已删除的列: 500, '': 1 },
    minColWidth: MIN_COL_WIDTH,
  })
  // totalConn 现在不可见 → 不该出现在结果里
  assert.equal(withGhost.totalConn, undefined, '不可见的列不该出现在宽度表里')
  // 其余列的宽度不能被这些"幽灵记录"带偏
  assert.deepEqual(withGhost, base, '记录里的无关条目不该改变可见列的布局')
})

test('可见列变化（隐藏再显示 / 换一套列）：重新分配且仍然精确铺满', () => {
  const all = DEFAULT_VISIBLE.map(columnByKey)
  const fewer = all.filter((c) => c.key !== 'server' && c.key !== 'transport')
  const w1 = fitColumnWidths({ available: 1265, cols: fewer, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.equal(sum(w1), 1265, '列少了也必须是精确铺满')
  assertNoColumnBelowHeaderFloor(w1, fewer)
  assert.equal(w1.server, undefined)

  // 再把它们显示回来：结果必须与"一开始就显示这些列"完全一致
  const w2 = fitColumnWidths({ available: 1265, cols: all, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  const w3 = fitColumnWidths({ available: 1265, cols: all, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.deepEqual(w2, w3, '同一份输入必须得到同一份结果（隐藏再显示不能漂移）')
  // 填充列跟着变：fewer 的最后一个是 speed，all 的最后一个也是 speed
  assert.ok(w1.speed > 0 && w2.speed > 0, '填充列必须始终有宽度')
})

test('填充列（最后一列）负责吃掉零头：换哪一列当最后一列都成立', () => {
  const cols = [columnByKey('protocol'), columnByKey('name'), columnByKey('latency')]
  for (const avail of [300, 301, 302, 401, 500, 1265]) {
    const w = fitColumnWidths({ available: avail, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
    assert.equal(sum(w), avail, `available=${avail} 时总宽不等于可用宽度`)
    assertNoColumnBelowHeaderFloor(w, cols)
  }
})

// ---------------------------------------------------------------------------
// 四、与组件/CSS 的契约（纯文本检查：算得对不等于用上了）
// ---------------------------------------------------------------------------

test('表头在 CSS 里不换行（这是"表头两行"的最后一道防线）', () => {
  const css = src('../src/components/NodeTable.vue')
  const m = css.match(/\.cp-table-wrap\s+\.el-table__header\s+th\s+\.cell\s*\{([^}]*)\}/)
  assert.ok(m, 'NodeTable.vue 里找不到表头的 .cell 规则')
  assert.match(m[1], /white-space:\s*nowrap/, '表头单元格必须 white-space: nowrap')
})

test('NodeTable 用 ResizeObserver 量容器宽度（窗口缩放 / 主题切换都要重算）', () => {
  const vue = src('../src/components/NodeTable.vue')
  assert.match(vue, /new ResizeObserver\(/, '没挂 ResizeObserver 就不会在缩放窗口时重算')
  assert.match(vue, /resizeObserver\.observe\(/, 'ResizeObserver 必须真的 observe 容器')
  assert.match(vue, /resizeObserver\?\.disconnect\(\)/, '卸载时必须断开（否则整表泄漏）')
  assert.match(vue, /store\.fitAutoColumnWidths\(/, '没调用 store 的自适应入口')
  assert.match(vue, /doLayout/, '宽度改完要触发一次重排，否则列头不跟着变')
})

test('NodeTable：用户自定义优先于自适应，最后才退回目录默认宽度', () => {
  const vue = src('../src/components/NodeTable.vue')
  // widthOf 的取值顺序：columnWidths → autoColumnWidths → 目录 width
  const body = vue.match(/function widthOf\(c\)\s*\{([\s\S]*?)\n\}/)
  assert.ok(body, '找不到 widthOf')
  const src1 = body[1]
  const iUser = src1.indexOf('store.columnWidths[c.key]')
  const iAuto = src1.indexOf('store.autoColumnWidths[c.key]')
  const iDefault = src1.indexOf('c.width')
  assert.ok(iUser >= 0 && iAuto >= 0 && iDefault >= 0, 'widthOf 的三级取值缺了一件')
  assert.ok(iUser < iAuto, '用户自定义必须排在自适应前面（拖过就不能被重算覆盖）')
  assert.ok(iAuto < iDefault, '自适应必须排在目录默认宽度前面（否则自适应等于没生效）')

  // 拖过一次列宽就把自适应永久关掉
  const drag = vue.match(/function onHeaderDragEnd\([\s\S]*?\n\}/)
  assert.ok(drag, '找不到 onHeaderDragEnd')
  assert.match(drag[0], /autoMode\.value\s*=\s*false/, '拖过列宽必须关掉自适应')

  // 「重置列宽」之后要能回到自适应（否则点了没反应，要等下一次缩放窗口）
  assert.match(vue, /autoMode\.value\s*=\s*true/, '没有任何地方把自适应重新打开')
  assert.match(
    vue,
    /watch\(\s*\[[^\]]*autoMode[^\]]*\]/,
    'autoMode 变了要能触发一次重算，否则"重置列宽后仍按旧宽度画"',
  )
})

test('store：自适应结果不落盘，用户拖过之后清空自适应，重置列宽后重新自适应', () => {
  const js = src('../src/store.js')
  // autoColumnWidths 是 state 里的字段，但**不该**被写进 localStorage
  assert.doesNotMatch(
    js,
    /localStorage\.setItem\([^)]*autoColumnWidths/,
    '自适应宽度是"这台机器这次窗口多宽"的产物，落盘会让换机器打开时用上旧宽度',
  )
  const setW = js.match(/setColumnWidth\(key, width\)\s*\{([\s\S]*?)\n    \}/)
  assert.ok(setW, '找不到 setColumnWidth')
  assert.match(setW[1], /this\.autoColumnWidths = \{\}/, '用户拖过之后必须清掉自适应宽度')
  assert.match(setW[1], /LS_COL_WIDTHS/, '用户拖出来的宽度仍然要落盘')

  const resetW = js.match(/resetColumnWidths\(\)\s*\{([\s\S]*?)\n    \}/)
  assert.ok(resetW, '找不到 resetColumnWidths')
  assert.match(resetW[1], /removeItem\(LS_COL_WIDTHS\)/, '「重置列宽」要清掉用户记录')
  assert.match(resetW[1], /this\.autoColumnWidths = \{\}/, '「重置列宽」后应当回到自适应')
})

/**
 * 【本文件没有验到的】
 *   - 真窗口里的观感：没有在 1280×720（或更窄）的真实窗口里看过表头是否真的单行 ——
 *     这里证明的是"算出来的宽度 >= 表头下限"，而"下限是否真的够"依赖
 *     estimateTextWidth 的 13px/7px 换算与系统字体。真机上字体若明显更宽，
 *     仍然可能出现省略号（不是换行）；那时该调的是 columnfit.js 的换算系数。
 *   - ResizeObserver 的真实回调时序、Element Plus 内部的 re-layout：
 *     组件里的那几行只做了文本契约检查，没有 DOM 环境下的事件级验证。
 */
