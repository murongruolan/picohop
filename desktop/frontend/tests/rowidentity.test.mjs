/**
 * 行级视觉状态必须按**行身份**决定，不按下标。
 *
 * 【为什么要专门一组用例】使用者实报的偶发缺陷是「鼠标压在「手动节点」某一行上，
 * 隔着分组头的「kc 分组第一个节点」也自己变色」。取证结论是那一行被 **CSS `:hover`
 * 伪类**点亮（classList 干净，但 td 计算底色是 rgba(79,124,255,.1)），而浏览器的
 * 命中测试缓存会在表体每秒重建之后与真实布局错开 —— 同一个指针位置可以命中两个元素。
 *
 * 修法就是不再让伪类决定"哪一行亮"：状态只有一个**身份字符串**，亮哪一行由纯函数算。
 * 所以这组用例盯的是那条不变式：**给定行集合与目标行，应当高亮的行集合只含目标行**，
 * 而且必须是"跨过分组头也一样"。混在行集合里的分组头行、折叠/截断造成的行集合变化
 * 都必须改变不了这条结论 —— 按下标实现的版本会在下面第 3、4 条上直接红。
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import {
  hoverKeyFromEventTarget,
  nextHighlightKey,
  rowIdentity,
  rowIsHighlighted,
  shiftRangeIds,
} from '../src/rowidentity.js'

// ---------------------------------------------------------------------------
// 造数据：与 store.tableRows 同形状（组行 + 展开组里的节点行）
// ---------------------------------------------------------------------------
const node = (id, name) => ({ id, name, state: 'idle' })
const groupRow = (gid, nodes) => ({
  id: `g:${gid}`,
  __group: true,
  group: { id: gid, name: gid, isManual: gid === '__manual', nodes },
  children: nodes,
  hiddenCount: 0,
})

/** 与真机一致的行集合：手动组 3 行 → 手动组头 → kc 组头 → kc 6 行。 */
function realisticRows() {
  const manual = [node('m1', '手动节点 1'), node('m2', '手动节点 2'), node('m3', '手动节点 3')]
  const kc = [1, 2, 3, 4, 5, 6].map((i) => node(`k${i}`, `kc 节点 ${i}`))
  return [groupRow('__manual', manual), ...manual, groupRow('kc', kc), ...kc]
}

/** 对一整个行集合求"哪些行会被点亮"。 */
const highlightedNames = (rows, targetKey) =>
  rows.filter((r) => rowIsHighlighted(r, targetKey)).map((r) => r.name || `组:${r.group.name}`)

// ---------------------------------------------------------------------------
// 一、身份
// ---------------------------------------------------------------------------
test('rowIdentity：组行与节点行用不同前缀，且节点 id 与组 id 相同也不会互相点亮', () => {
  const g = groupRow('kc', [])
  const n = node('kc', 'kc')
  assert.equal(rowIdentity(g), 'g:kc')
  assert.equal(rowIdentity(n), 'kc')
  assert.notEqual(rowIdentity(g), rowIdentity(n), '同名组与节点必须是两个身份')
  // 真实数据里 el-table 的 row-key 也是这么写的（store.js 的 'g:' + g.id），
  // 所以身份字符串就是 DOM 上 data-row-key 的值，两边不会漂。
  assert.equal(g.id, rowIdentity(g), '组行的 el-table key 与身份必须一致')
  assert.equal(n.id, rowIdentity(n), '节点行的 el-table key 与身份必须一致')
})

test('rowIdentity：缺 id / 空目标一律给空串（点不亮，而不是点错一行）', () => {
  assert.equal(rowIdentity(null), '')
  assert.equal(rowIdentity(undefined), '')
  assert.equal(rowIdentity({}), '')
  assert.equal(rowIdentity({ __group: true }), '')
  assert.equal(rowIdentity({ __group: true, group: {} }), '')
})

// ---------------------------------------------------------------------------
// 二、只含目标行（这条是本次缺陷的直接不变式）
// ---------------------------------------------------------------------------
test('只有目标那一行被点亮 —— 行集合里夹着分组头也一样', () => {
  const rows = realisticRows()
  assert.equal(rows.length, 11, '造出来的行集合要先对（2 个组头 + 9 个节点）')
  for (const r of rows) {
    const key = rowIdentity(r)
    const lit = highlightedNames(rows, key)
    assert.deepEqual(lit, [r.name || `组:${r.group.name}`], `点亮 ${key} 时不该有第二行跟着亮`)
  }
})

test('跨过分组头：悬停「手动节点 3」绝不许点亮「kc 节点 1」', () => {
  const rows = realisticRows()
  // 这两个在界面上正是隔着「手动节点 3 → kc 组头 → kc 节点 1」的邻居关系：
  // 使用者看到的"鼠标在手动节点上、kc 分组第一个节点也变色"就是它们俩。
  const lit = highlightedNames(rows, 'm3')
  assert.deepEqual(lit, ['手动节点 3'])
  assert.ok(!lit.includes('kc 节点 1'), '跨分组头不许串行（这正是实报的现象）')
  // 反过来也一样
  assert.deepEqual(highlightedNames(rows, 'k1'), ['kc 节点 1'])
})

test('下标漂移不会改变结论：同一份行集合删掉/插入分组头行后仍然只亮目标行', () => {
  const rows = realisticRows()
  // ① 前面插一个组头行（真实场景：订阅列表刷新后多出一个组）
  const withExtra = [groupRow('extra', []), ...rows]
  assert.deepEqual(highlightedNames(withExtra, 'm3'), ['手动节点 3'])
  assert.deepEqual(highlightedNames(withExtra, 'k1'), ['kc 节点 1'])
  // ② kc 组折叠（children 清空、节点行全部不在集合里）：只亮组头，节点一行都不亮
  const collapsed = rows.filter((r) => !['k1', 'k2', 'k3', 'k4', 'k5', 'k6'].includes(r.id))
  assert.deepEqual(highlightedNames(collapsed, rowIdentity(collapsed.find((r) => r.group?.id === 'kc'))), [
    '组:kc',
  ])
  // ③ 组内被 GROUP_LIMIT 截断（只剩前 2 个）：目标不在集合里 → 一行都不亮
  const truncated = [
    groupRow('__manual', [node('m1', '手动节点 1'), node('m2', '手动节点 2')]),
    node('m1', '手动节点 1'),
    node('m2', '手动节点 2'),
  ]
  assert.deepEqual(highlightedNames(truncated, 'k1'), [], '目标行不在集合里时不许点亮别的行')
})

test('按下标实现的版本在这条上会红：同一个下标在两份行集合里指向不同的行', () => {
  // 说明上面几条为什么必要。真实数据里行集合会变（展开/收起、筛选、截断），
  // 所以"第 i 行"只在算它的那一刻成立：
  const manual = [node('m1', '手动节点 1'), node('m2', '手动节点 2'), node('m3', '手动节点 3')]
  const kc = [1, 2, 3, 4, 5, 6].map((i) => node(`k${i}`, `kc 节点 ${i}`))
  const onlyManual = [groupRow('__manual', manual), ...manual]
  const both = realisticRows()
  // 同一个下标 3：只看手动组时是「手动节点 3」，两个组都展开时是「kc 组头」。
  assert.equal(rowIdentity(onlyManual[3]), 'm3')
  assert.equal(rowIdentity(both[3]), 'm3')
  // 而把手动组折叠起来（它只剩组头一行）之后，下标 3 变成了 kc 组的节点：
  const manualCollapsed = [groupRow('__manual', manual), groupRow('kc', kc), ...kc]
  assert.equal(manualCollapsed[3], kc[1], '行集合一变，同一个下标就指到另一个组的另一行')
  assert.notEqual(rowIdentity(both[3]), rowIdentity(manualCollapsed[3]))
  // 按身份则与行集合无关：无论在哪一份里，'m3' 都只点亮它自己
  for (const rows of [onlyManual, both, manualCollapsed]) {
    assert.deepEqual(
      rows.filter((r) => rowIsHighlighted(r, 'm3')).map((r) => r?.name).filter(Boolean),
      rows.some((r) => r.id === 'm3') ? ['手动节点 3'] : [],
    )
  }
})

// ---------------------------------------------------------------------------
// 三、只有一个写入点（"同时亮两行"在结构上不可能）
// ---------------------------------------------------------------------------
test('nextHighlightKey：同一行内反复移动不产生新值（不触发无谓重渲染）', () => {
  assert.equal(nextHighlightKey('m1', 'm1'), 'm1')
  assert.equal(nextHighlightKey('', ''), '')
  assert.equal(nextHighlightKey('', undefined), '', 'undefined 归一成空串')
})

test('nextHighlightKey：换行 = 换值，而且新值里不可能同时含有两行', () => {
  const a = nextHighlightKey('m1', 'k1')
  assert.equal(a, 'k1')
  assert.equal(typeof a, 'string', '状态是单个字符串：结构上无法同时表达两行')
  // 移开 = 空串（全都不亮），不需要任何"清理另一行"的路径
  assert.equal(nextHighlightKey('k1', ''), '')
  assert.equal(nextHighlightKey('k1', null), '')
})

// ---------------------------------------------------------------------------
// 四、从事件目标取身份（这里最容易退化成"读下标"）
// ---------------------------------------------------------------------------
const fakeTr = (key, innerKey) => ({
  dataset: key ? { rowKey: key } : {},
  querySelector: (sel) =>
    sel === '[data-row-key]' && innerKey
      ? { getAttribute: () => innerKey }
      : null,
})
const fakeChild = (key, innerKey) => ({ closest: (sel) => (sel.includes('tr') ? fakeTr(key, innerKey) : null) })

test('hoverKeyFromEventTarget：从任意后代元素往上取 tr 上的身份，而不是位置', () => {
  assert.equal(hoverKeyFromEventTarget(fakeChild('m3')), 'm3')
  // 真实结构：tr 上没有属性，身份落在**这一行内部**的元素上（组件透传下去的
  // data-row-key 被 Element Plus 的 td 包了一层，实测事件 target 是单元格里的 span）
  assert.equal(hoverKeyFromEventTarget(fakeChild('', 'k1')), 'k1', '要能读行内元素上的身份')
  assert.equal(hoverKeyFromEventTarget(fakeChild('m3', 'k1')), 'm3', 'tr 自己有就用 tr 的')
  assert.equal(hoverKeyFromEventTarget(fakeChild('')), '', '没有身份的 tr 给空串（不猜）')
  assert.equal(hoverKeyFromEventTarget({ closest: () => null }), '', '不在任何行上 = 空串')
  assert.equal(hoverKeyFromEventTarget(null), '')
  assert.equal(hoverKeyFromEventTarget(undefined), '')
})

// ---------------------------------------------------------------------------
// 五、Shift 范围选择：锚点也必须是身份
// ---------------------------------------------------------------------------
test('shiftRangeIds：锚点是 id，分组展开/收起造成下标平移也不会选错行', () => {
  const list = [node('m1'), node('m2'), node('m3'), node('k1'), node('k2'), node('k3')]
  assert.deepEqual(shiftRangeIds(list, 'm1', 'm3'), ['m1', 'm2', 'm3'])
  assert.deepEqual(shiftRangeIds(list, 'm3', 'm1'), ['m1', 'm2', 'm3'], '反向拖选同范围')
  assert.deepEqual(shiftRangeIds(list, 'm2', 'm2'), ['m2'])
  // 折叠了一组、列表整体平移之后，同一个锚点 id 仍然从它自己算起
  const shifted = [node('k1'), node('k2'), node('k3')]
  assert.deepEqual(shiftRangeIds(shifted, 'k1', 'k3'), ['k1', 'k2', 'k3'])
  // 锚点已经不在列表里（比如它被筛掉了）：返回空，绝不退化成一个猜出来的范围
  assert.deepEqual(shiftRangeIds(shifted, 'm1', 'k3'), [])
  assert.deepEqual(shiftRangeIds(shifted, 'k1', 'm9'), [])
  assert.deepEqual(shiftRangeIds(null, 'k1', 'k3'), [])
})
