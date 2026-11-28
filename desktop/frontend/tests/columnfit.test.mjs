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
  fillSurplusWidths,
  headerMinWidth,
} from '../src/columnfit.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

/** 当前可见的列定义（按 DEFAULT_VISIBLE 的顺序，最后一个是填充列）。 */
const defaultCols = () => DEFAULT_VISIBLE.map(columnByKey)

/** 一套布局里每一列的下限之和。sortKey 非空时那一列多一个排序图标的宽度（见下）。 */
function sumFloors(cols, sortKey = '') {
  return cols.reduce((s, c) => s + headerMinWidth(c, { minColWidth: MIN_COL_WIDTH, sortKey }), 0)
}

/** 一套布局里每一列的下限之和。 */
const sum = (o) => Object.values(o).reduce((a, b) => a + b, 0)

/** 断言：没有任何一列低于它的表头下限（下限本身就是"表头不该换行"的门槛）。 */
function assertNoColumnBelowHeaderFloor(widths, cols, minColWidth = MIN_COL_WIDTH, sortKey = '') {
  for (const c of cols) {
    const floor = headerMinWidth(c, { minColWidth, sortKey })
    assert.ok(
      widths[c.key] >= floor,
      `「${c.label}」被压到 ${widths[c.key]}px，低于表头下限 ${floor}px（表头会换行/被切）`,
    )
  }
}

// ---------------------------------------------------------------------------
// 一、表头下限本身
// ---------------------------------------------------------------------------

test('表头下限（未排序）：留的文字空间 = 内边距之外全给标签，不留排序图标位', () => {
  // 【为什么这里**不**扣 SORT_ICON_PX】未排序的列头不显示排序标志（CSS 里
  // .caret-wrapper 是 display:none，连盒子都不生成），所以它的下限里也不该有图标位。
  // 这条断言把"两边必须一致"钉住：一旦有人只改了一边（比如 CSS 藏了、
  // 下限还算着图标），这里就会红。
  for (const c of ALL_COLUMNS) {
    const floor = headerMinWidth(c, { minColWidth: MIN_COL_WIDTH })
    const textRoom = floor - CELL_PADDING_PX
    assert.ok(
      textRoom >= estimateTextWidth(c.label),
      `「${c.label}」：可用文字宽度 ${textRoom}px < 标签估算宽度 ${estimateTextWidth(c.label)}px`,
    )
    assert.ok(floor >= MIN_COL_WIDTH, `「${c.label}」的下限低于全局拖拽下限`)
  }
})

test('表头下限（正在排序）：只有那一列多留一个排序图标位', () => {
  // 【门槛设为"文字 + 内边距 + 图标"时，正好多 16px】用一个下限由文字决定的列
  // 来验（下限 = max(目录 min, 文字 + 内边距 + 图标)）：
  const textLimited = { key: 'abc', label: 'ABCDEFGHIJ', min: 40 } // 文字 70px
  const plain = headerMinWidth(textLimited, { minColWidth: 40 })
  const sorted = headerMinWidth(textLimited, { minColWidth: 40, sortKey: 'abc' })
  assert.equal(plain, Math.ceil(estimateTextWidth('ABCDEFGHIJ') * 1.06) + CELL_PADDING_PX)
  assert.equal(sorted - plain, SORT_ICON_PX, '正在排序的那一列必须正好多出一个图标位')

  // 【真实列上则不是"无条件 +16"】下限取 max(目录 min, 文字 + 内边距 + 图标)：
  // 所以只有目录 min 卡在"文字 + 内边距"附近的那几列会因为图标而变宽，
  // 而且变宽量是**被目录 min 截掉一部分**的（例如「本地端口」：文字 + 内边距 = 96，
  // 目录 min = 90 → 只多 6px）；目录 min 已经兜住的列则一分都不多。
  // 两类都钉住 —— 写错成"每一列都 +16"（那就是使用者投诉的占位）或
  // "排序列完全不 +16"（箭头会去挤标签）都会当场变红。
  const iconDelta = (key) =>
    headerMinWidth(columnByKey(key), { minColWidth: MIN_COL_WIDTH, sortKey: key }) -
    headerMinWidth(columnByKey(key), { minColWidth: MIN_COL_WIDTH })
  // 【"目录 min 已经兜住"这一类的代表现在是「类型」】它的下限是 PROTOCOL_COL_MIN(121)，
  // 远高于"表头文字 + 内边距"算出来的 52px，所以排序图标加不进任何宽度 —— 这是**对的**：
  // 下限不是文字决定的，就没有"为图标变宽"的余地。原来这里用「类型」举例"应当明显变宽"，
  // 那是它 min=56 时的事；那个 min 正是本次要修的缺陷（标签被切），不能再退回去。
  assert.equal(
    iconDelta('protocol'),
    0,
    `「类型」的下限已经由标签宽度兜住，排序不该再让它变宽（实际 +${iconDelta('protocol')}px）；` +
      '若这里不再是 0，说明 PROTOCOL_COL_MIN 被改回了"文字下限"量级 —— 标签又会被切',
  )
  // 真正"由文字下限决定"的那一类，排序时必须明显变宽（出口 IP：文字 + 内边距 = 74 > min 76 附近）
  assert.ok(
    iconDelta('exitIp') >= SORT_ICON_PX - 4,
    `「出口 IP」的目录 min 低于文字下限，排序时应当明显为图标变宽（实际 +${iconDelta('exitIp')}px）`,
  )
  assert.ok(iconDelta('listenPort') > 0, '「本地端口」排序时应当为图标变宽')
  assert.ok(iconDelta('latency') > 0, '「延迟(ms)」排序时应当为图标变宽')
  assert.ok(iconDelta('speed') > 0, '「速度(MB/s)」排序时应当为图标变宽')

  for (const key of ['name', 'listenPort', 'latency', 'speed']) {
    const col = columnByKey(key)
    const base = headerMinWidth(col, { minColWidth: MIN_COL_WIDTH })
    const withIcon = headerMinWidth(col, { minColWidth: MIN_COL_WIDTH, sortKey: key })
    assert.ok(withIcon >= base, `「${col.label}」的下限不该因为排序而变小`)
    assert.ok(
      withIcon - base <= SORT_ICON_PX,
      `「${col.label}」因为排序最多只该多出一个图标位，实际多了 ${withIcon - base}px`,
    )
    // 换别的列排序时，这一列**不能**跟着多留（否则又变成"未排序也被挤窄"）。
    // 这里特意用「类型」当排序列：它既不在这个循环的名单里，也是真实可排的四列之一。
    assert.equal(
      headerMinWidth(col, { minColWidth: MIN_COL_WIDTH, sortKey: 'protocol' }),
      base,
      `「${col.label}」没在排序，不该因为"别处有排序"而多留图标位`,
    )
  }

  // 每一个 sortKey 都必须让"总和"**最多**抬高 SORT_ICON_PX：不重复、不遗漏、不叠加
  // —— 若有第二列也吃到了图标位，总和就会超过 +16，这条正好挡住"给所有列都加"。
  // 注意下限会被目录 min 截掉一部分，所以真实列上可能只 +9（见上面的 iconDelta），
  // 边界是"<= 16"而不是"== 16"。
  const cols = defaultCols()
  const floors = sumFloors(cols)
  for (const key of ['name', 'listenPort', 'latency', 'speed']) {
    const delta = sumFloors(cols, key) - floors
    assert.ok(delta >= 0, `排序列换成「${key}」时全表下限之和不该变小（实际 ${delta}）`)
    assert.ok(delta <= SORT_ICON_PX, `「${key}」排序最多只该让总下限多一个图标位，实际 +${delta}px`)
  }
  assert.equal(sumFloors(cols, '不存在的列'), floors, 'sortKey 指向不可见的列时不该有任何列多留')

  // 【"只给一列"这条规则本身怎么钉住】拿两个标签足够长的列：它们各自的下限都由
  // 文字决定（不被目录 min 截断），于是"总和恰好 +16"是一个精确等式 ——
  // 只要有人把图标位加到了每一列上（哪怕只多加一列），这里立刻变成 +32。
  const longLabeled = [
    { key: 'protocol', label: '类型类型类型', width: 106, min: 56 },
    { key: 'latency', label: '延迟延迟延迟', width: 94, min: 92 },
  ]
  assert.equal(sumFloors(longLabeled, 'protocol'), sumFloors(longLabeled) + SORT_ICON_PX)
  assert.equal(sumFloors(longLabeled, 'latency'), sumFloors(longLabeled) + SORT_ICON_PX)
  assert.equal(
    sumFloors(longLabeled, 'speed'),
    sumFloors(longLabeled),
    'sortKey 指向不在这一屏里的列时，谁都不该多留',
  )
})

test('表头下限：估算把汉字按满宽算，别把「延迟(ms)」算成放得下', () => {
  // 汉字 13px / ASCII 7px：这是这套估算的全部前提。写错的话所有下限都会偏窄。
  assert.equal(estimateTextWidth('延迟'), 26)
  assert.equal(estimateTextWidth('(ms)'), 28)
  assert.equal(estimateTextWidth('延迟(ms)'), 54)
  assert.equal(estimateTextWidth(''), 0)
  // 纯 ASCII 的列名（TLS）本来就短：下限不该因为估算而明显变大。
  // 未排序的「TLS」下限由目录的 min(56) 说了算 —— 减去内边距只剩 32px，
  // 装 21px 的标签够用，图标那 16px 是"正在排序时才付"的。
  const tlsFloor = headerMinWidth({ key: 'tls', label: 'TLS', min: 56 })
  assert.equal(tlsFloor, 56, '「TLS」未排序时的下限应当就是目录里的 56px')
  assert.ok(
    tlsFloor - CELL_PADDING_PX >= estimateTextWidth('TLS'),
    '「TLS」未排序时也必须有放得下标签的文字区',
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
  // 默认八列**未排序**时的表头下限之和是 674px：可用宽度只要不小于它，
  // 就必须精确铺满，不该出现横向滚动。这个数是算出来的（sumFloors），
  // 不写死 —— 列目录一改（加列、改标签），写死的数字就会变成一条假断言。
  assert.ok(
    sum(w) >= sumFloors(cols),
    `总宽 ${sum(w)}px 不该低于"八列下限之和"，否则说明有列被压到表头以下`,
  )
})

test('首次打开：没排序时所有列都按"不含排序图标"算下限（不再为不显示的标志留白）', () => {
  const cols = defaultCols()
  const avail = 1265
  const noSort = fitColumnWidths({ available: avail, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  // 排序列多一个图标位 → 那一列要更宽；但总宽必须仍然精确铺满，
  // 所以省下来的空间只会被别的列吸收，不会在右端留一条白边。
  const sorted = fitColumnWidths({
    available: avail,
    cols,
    storedWidths: {},
    minColWidth: MIN_COL_WIDTH,
    sortKey: 'listenPort',
  })
  assert.equal(sum(sorted), avail, '有排序列时也必须精确铺满（多出来的 16px 由别的列让出）')
  assertNoColumnBelowHeaderFloor(sorted, cols, MIN_COL_WIDTH, 'listenPort')
  // 【为什么用两条明细断言，而不是比"总和"】总宽两边都精确等于 avail，所以"谁多谁少"
  // 只能逐列看。下限抬高会同时产生两个方向的影响：这一列的分母变大（它自己多分到），
  // 可分的富余变小（别的列各让一点）—— 两种效应混在一起，比总和什么也看不出。
  assert.ok(
    sorted.listenPort > noSort.listenPort,
    `正在排序的那一列下限更高，应当分到更多宽度（本地端口 ${noSort.listenPort} → ${sorted.listenPort}）`,
  )
  assert.ok(
    sorted.transport < noSort.transport,
    `多出来的那点宽度要从别处让出（传输协议 ${noSort.transport} → ${sorted.transport}）`,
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
  // 未排序的下限之和 674 < 994，所以仍然放得下：没有横向滚动的必要
  assert.equal(sum(w), avail)
  // 最宽的那一列也被压缩了（证明"按可用宽度分配"确实起作用）
  assert.ok(w.server < 300, `「地址」应被压到 300 以下，实际 ${w.server}`)
})

test('极窄窗口（下限都放不下）：每列取下限，整表横向滚动而不是把列压塌', () => {
  const cols = defaultCols()
  const avail = 500
  const w = fitColumnWidths({ available: avail, cols, storedWidths: {}, minColWidth: MIN_COL_WIDTH })
  assert.equal(sum(w), sumFloors(cols), '极窄区间里每列都取下限，总宽 = 下限之和')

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
  const exact = sumFloors(cols)
  const w = fitColumnWidths({
    available: exact,
    cols,
    storedWidths: {},
    minColWidth: MIN_COL_WIDTH,
  })
  assert.equal(sum(w), exact, '正好放得下时必须精确铺满（此时不该有横向滚动条）')
  assertNoColumnBelowHeaderFloor(w, cols)
  // 再少 1px 就进入"每列取下限"的区间，结果不再随可用宽度缩小
  const under = fitColumnWidths({
    available: exact - 1,
    cols,
    storedWidths: {},
    minColWidth: MIN_COL_WIDTH,
  })
  assert.equal(sum(under), exact, '低于下限之和以后，总宽不再跟着可用宽度缩')
  assert.deepEqual(under, w, '这一区间里布局是稳定的（不会越缩越窄）')
})

test('极窄 + 正在排序：排序列的下限自带图标位，横向滚动的总宽跟着它走', () => {
  const cols = defaultCols()
  const w = fitColumnWidths({
    available: 500,
    cols,
    storedWidths: {},
    minColWidth: MIN_COL_WIDTH,
    sortKey: 'latency',
  })
  const exact = sumFloors(cols, 'latency')
  assert.equal(sum(w), exact, '排序列多 16px，滚动区的总宽也应当是"排序列带图标的下限之和"')
  assert.ok(
    w.latency >= headerMinWidth(columnByKey('latency'), { minColWidth: MIN_COL_WIDTH, sortKey: 'latency' }),
    '排序列在最窄的区间里也必须放得下"标签 + 箭头"',
  )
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

// ---------------------------------------------------------------------------
// 五、"排序标志不该挤占列宽"这条要求在界面侧真的落地了
// ---------------------------------------------------------------------------
/**
 * 【这些是文本契约检查，不是 DOM 验证】本设施没有 DOM（见文件末尾），所以下面用
 * 正则去读 CSS / 组件源码，证明"规则写了、入口传了参数"。真正的渲染结果
 * （未排序的表头里到底有没有那个 24px 的盒子）只能靠真窗口或 DOM 测试来验。
 * 这里能挡住的是"改坏"：有人把规则删了、或者只算宽度不改 CSS 造成的两边不一致。
 */
test('排序标志：未排序的列头把它整块藏掉，只有正在排序的那一列放回来', () => {
  const vue = src('../src/components/NodeTable.vue')

  // 1) 隐藏：必须是 display:none 而不是 visibility:hidden —— 后者仍占排版宽度，
  //    等于没解决"被图标挤占列宽"这件事。
  const hide = vue.match(/\.cp-table-wrap\s+\.el-table__header\s+th\s+\.caret-wrapper\s*\{([^}]*)\}/)
  assert.ok(hide, '找不到隐藏 .caret-wrapper 的规则（未排序的列头又会显示排序标志）')
  assert.match(hide[1], /display:\s*none/, '隐藏必须用 display:none（visibility:hidden 仍然占宽度）')

  // 2) 显示：只给正在排序的那一列。类名来自 Element Plus 2.14.7：
  //    th 的 class 里带 column.order（'ascending' / 'descending'），见
  //    node_modules/element-plus/es/components/table/src/table-header/style.helper.mjs
  const show = vue.match(
    /\.cp-table-wrap\s+\.el-table__header\s+th:is\(([^)]*)\)\s+\.caret-wrapper\s*\{([^}]*)\}/,
  )
  assert.ok(show, '找不到"排序列显示箭头"的规则')
  assert.match(show[1], /ascending/, '显示规则要覆盖 .ascending（升序那一列）')
  assert.match(show[1], /descending/, '显示规则要覆盖 .descending（降序那一列）')
  assert.match(show[2], /display:\s*(inline-flex|inline-block|block)/, '排序列要把它放回排版')
})

test('排序标志的宽度：NodeTable 把"正在排序的列"传给自适应（未排序的列不留图标位）', () => {
  const vue = src('../src/components/NodeTable.vue')
  const fit = vue.match(/store\.fitAutoColumnWidths\([\s\S]*?\n\s*\)/)
  assert.ok(fit, '找不到 fitAutoColumnWidths 的调用')
  assert.match(
    fit[0],
    /active\.value\?\.key/,
    '自适应必须知道"现在排的是哪一列"：不知道就只能给每一列都留图标位',
  )

  // 换一列排序 = 另一列要多 16px，所以排序状态必须在重算的依赖里
  const watch = vue.match(/watch\(\s*\[([\s\S]*?)\]\s*,\s*applyFit/)
  assert.ok(watch, '找不到 applyFit 的 watch 依赖数组')
  assert.match(
    watch[1],
    /active\.value\?\.key/,
    '排序状态不在依赖里的话，换一列排序后宽度还按旧的排序列算（新排序列的表头会被挤）',
  )

  // store 这一层要真的把 sortKey 透传下去，不能接住就丢
  const store = src('../src/store.js')
  const fn = store.match(/fitAutoColumnWidths\(([^)]*)\)\s*\{([\s\S]*?)\n    \}/)
  assert.ok(fn, '找不到 store.fitAutoColumnWidths')
  assert.match(fn[1], /sortKey/, '入口签名要收 sortKey')
  assert.match(fn[2], /sortKey/, '入口要把 sortKey 转交给 fitColumnWidths')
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
 * ⑩ 宽屏铺满（T2.9-A）：`fillSurplusWidths` 只放大、不缩小。
 *
 * 【为什么这批用例是"主人截图那块白板"的机器判据】用户拖过列宽之后，自适应永久让位，
 * 而拖拽记录的总宽常常小于窗口宽 —— 旧行为下表格右边就空一块。新函数的规矩是
 * "总宽小于可用宽度就按权重补满、总宽不小于可用宽度就一个像素都不动"。
 */
const itemsOf = (widths, mins = {}) =>
  Object.entries(widths).map(([key, width]) => ({ key, width, min: mins[key] || 0 }))

test('总宽小于可用宽度：按权重同比例放大，总和精确等于可用宽度', () => {
  const items = itemsOf({ a: 200, b: 100, c: 300 })
  const out = fillSurplusWidths({ available: 1200, items, tailKey: 'c' })
  assert.ok(out)
  assert.equal(Object.values(out).reduce((s, w) => s + w, 0), 1200, '不能留 1px 白边')
  assert.ok(out.a > 200 && out.b > 100 && out.c > 300, '每一列都要变大')
  assert.ok(out.a > out.b, '宽的列放大的绝对值也该更多（按权重，不是平均分）')
})

test('放大后各列的相对比例基本保持（不是把长列拉平）', () => {
  const items = itemsOf({ a: 200, b: 100 })
  const out = fillSurplusWidths({ available: 900, items, tailKey: 'b' })
  const ratio = out.a / out.b
  assert.ok(Math.abs(ratio - 2) < 0.05, '比例应接近 2，实际 ' + ratio)
})

test('总宽已经铺满：返回 null，不产生任何抖动', () => {
  const items = itemsOf({ a: 400, b: 400 })
  assert.equal(fillSurplusWidths({ available: 800, items, tailKey: 'b' }), null)
})

test('总宽超过可用宽度（窄窗）：返回 null，保留横向滚动而不是压窄列', () => {
  const items = itemsOf({ a: 600, b: 600 })
  assert.equal(fillSurplusWidths({ available: 800, items, tailKey: 'b' }), null)
})

test('1px 容差：总量与可用宽度只差 1px 时不动（避免取整来回抖）', () => {
  const items = itemsOf({ a: 400, b: 399 })
  assert.equal(fillSurplusWidths({ available: 800, items, tailKey: 'b' }), null)
})

test('min 兜底：宽度小于下限时按线下限参与分配（不会把列压到看不见）', () => {
  const items = itemsOf({ a: 10, b: 10 }, { a: 100, b: 100 })
  const out = fillSurplusWidths({ available: 400, items, tailKey: 'b' })
  assert.ok(out.a >= 100 && out.b >= 100)
  assert.equal(out.a + out.b, 400)
})

test('单列：直接吃满', () => {
  const out = fillSurplusWidths({ available: 900, items: itemsOf({ a: 300 }), tailKey: 'a' })
  assert.equal(out.a, 900)
})

test('空列集合 / 可用宽度为 0 / 数据脏：一律返回 null（不炸也不乱动）', () => {
  assert.equal(fillSurplusWidths({ available: 800, items: [] }), null)
  assert.equal(fillSurplusWidths({ available: 0, items: itemsOf({ a: 100 }) }), null)
  assert.equal(fillSurplusWidths({ available: 800, items: null }), null)
  assert.doesNotThrow(() => fillSurplusWidths({ available: 800, items: [{ key: 'a', width: NaN }] }))
})

test('没有传 tailKey 时，最后一列自动吃掉零头', () => {
  const out = fillSurplusWidths({ available: 1001, items: itemsOf({ a: 200, b: 200, c: 200 }) })
  assert.equal(Object.values(out).reduce((s, w) => s + w, 0), 1001)
})

test('组件接线：用户模式才铺满，自适应模式跳过（避免 1px 抖动）', () => {
  const src = readFileSync(new URL('../src/components/NodeTable.vue', import.meta.url), 'utf8')
  assert.match(src, /if \(autoMode\.value\) return null/, '自适应模式必须直接跳过')
  assert.match(src, /fillSurplusWidths\(/, '必须调用铺满函数')
  assert.match(src, /const filled = fillWidths\.value[\s\S]{0,80}return filled\[c\.key\]/, 'widthOf 要优先用铺满结果')
  assert.match(src, /if \(fillWidths\.value\) return undefined/, '铺满生效时不再给 min-width（否则走弹性列分支）')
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
