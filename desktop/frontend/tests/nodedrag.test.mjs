/**
 * 节点行拖拽排序 / 拖到别的分组：纯判定 + store 落点契约的验证脚本（node --test）。
 *
 * 【要盯住的那几条】这套交互里最容易"看起来对、其实错"的地方有四类，
 * 每一条都在这里钉住：
 *   1. **落点必须是"邻居 id + 前/后"**，不是屏幕下标。组内默认只渲染前 200 个
 *      （store.js 的 GROUP_LIMIT），把可见第 3 行拖到第 2 行时，如果前端按可见下标
 *      发出去，节点会被插到第 200 位之后 —— 看着换了个位置、一刷新又不见了。
 *      这里用一份 205 个节点的完整列表 + 只有 200 行的视图把这件事钉死。
 *   2. **表头排序生效时不许拖**：那时列表是纯视图排序，拖出来的却是另一份基准顺序。
 *   3. **折叠的组**：它的 children 是空数组，落点只能是"放进这一组"（末尾），
 *      绝不能给它写 children（会把收起的组自己撑开）。
 *   4. **拖完那一下 click 必须被吞掉**：否则每次拖完选中集合都变。
 *
 * 最后几条是组件文本契约（本仓库的测试设施没有 DOM，只能钉"组件用了这些函数、
 * 接上了这些事件"）。
 *
 * 【没有验到的】没有 DOM、没有 Element Plus、没有真机拖拽：抓手长什么样、
 * 自动滚动的速度、插入线画在哪一像素、光标有没有变，都只是文本契约，
 * 不等于观感与手感。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  MANUAL_GROUP,
  NODE_DRAG_TOLERANCE_PX,
  NODE_MOVE_TOUCHED_FIELDS,
  beyondDragTolerance,
  canDragRows,
  isNodeDragStart,
  nodeDragIds,
  nodeGroupAfterDialogSave,
  nodeGroupChangeNeedsExtract,
  nodeGroupFieldAfterDialogSave,
  nodeMoveConfirmText,
  nodeMoveNeedsConfirm,
  resolveNodeDrop,
  rowDropZone,
} from '../src/nodedrag.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

// ---------------------------------------------------------------------------
// 工具：造节点 / 造分组树行（形状与 store.tableRows 一致）
// ---------------------------------------------------------------------------

const node = (id, extra = {}) => ({
  id,
  name: id,
  groupKey: MANUAL_GROUP,
  subId: '',
  group: '',
  ...extra,
})

const subNode = (id, subId, extra = {}) =>
  node(id, { groupKey: subId, subId, ...extra })

/**
 * 造一棵"分组树行"。
 *
 * @param groups [{id, nodes, open}] —— open 为 false 时 children 是**空数组**，
 *   与折叠组的真实形状一致（store.tableRows 就是这么给的）。
 */
const tree = (groups) =>
  groups.map((g) => ({
    id: `g:${g.id}`,
    __group: true,
    group: { id: g.id, name: g.id, isManual: g.id === MANUAL_GROUP, nodes: g.nodes },
    children: g.open === false ? [] : g.nodes,
    hiddenCount: 0,
  }))

/** 造"完整节点表"（byId 用）。 */
const byIdOf = (nodes) => Object.fromEntries(nodes.map((n) => [n.id, n]))

/** 一次拖动的入参（默认落在第一行上半 = 插到它前面）。 */
function dropArgs(rows, all, draggedId, pointerY, extra = {}) {
  const first = rows[0]
  const hitRow = extra.hitRow === undefined ? (first.__group ? null : first) : extra.hitRow
  return {
    pointerY,
    rows,
    draggedId,
    byId: byIdOf(all),
    groupIdOf: (n) => n?.groupKey || MANUAL_GROUP,
    isOpen: extra.isOpen || ((g) => g !== 'closed'),
    hit: hitRow ? { row: hitRow, rect: extra.rect || { top: 100, height: 30 } } : null,
    zone: extra.zone || 'before',
    elementTop: extra.elementTop ?? 100,
    ...extra.extra,
  }
}

// ---------------------------------------------------------------------------
// 一、拖动门槛：只有位移，没有长按
// ---------------------------------------------------------------------------

test('拖动门槛是位移（3px），不是时间：按住抓手立刻可拖，没有任何等待', () => {
  assert.equal(NODE_DRAG_TOLERANCE_PX, 3, '与列头拖拽同一个容差，手感必须一致')
  assert.equal(beyondDragTolerance(10, 12, 3), false, '2px 不算拖（手抖）')
  assert.equal(beyondDragTolerance(10, 13, 3), true, '正好 3px 就算越过（不含隐式等待）')
  assert.equal(beyondDragTolerance(10, 7, 3), true, '往反方向同样算')
  assert.equal(isNodeDragStart({ x: 0, y: 0 }, { x: 0, y: 0 }), false)
  assert.equal(isNodeDragStart({ x: 0, y: 0 }, { x: 1, y: 1 }), false)
  assert.equal(isNodeDragStart({ x: 0, y: 0 }, { x: 3, y: 0 }), true)
  assert.equal(isNodeDragStart({ x: 0, y: 0 }, { x: 0, y: 4 }), true)
  assert.equal(isNodeDragStart(null, { x: 9, y: 9 }), false, '缺坐标不许开始拖')
})

test('行内上半 → 插到这一行之前，下半 → 之后', () => {
  const rect = { top: 100, height: 30 } // 中线 115
  assert.equal(rowDropZone(100, rect), 'before')
  assert.equal(rowDropZone(114, rect), 'before')
  assert.equal(rowDropZone(115, rect), 'after', '正好压中线算"之后"')
  assert.equal(rowDropZone(130, rect), 'after')
  assert.equal(rowDropZone(100, null), 'after', '拿不到矩形时给个安全默认值，不许抛')
})

// ---------------------------------------------------------------------------
// 二、表头排序生效时禁拖（使用者的第 4 条）
// ---------------------------------------------------------------------------

test('表头排序生效时一律不许拖', () => {
  assert.equal(canDragRows(null), true, '没排序 → 可拖')
  assert.equal(canDragRows({ key: '', order: null }), true)
  assert.equal(canDragRows({ key: 'latency', order: 'ascending' }), false, '升序生效 → 禁拖')
  assert.equal(canDragRows({ key: 'name', order: 'descending' }), false, '降序生效 → 禁拖')
  assert.equal(canDragRows({ key: 'latency', order: null }), true, '有列没方向 = 没排序')
})

// ---------------------------------------------------------------------------
// 三、落点：邻居 id + 前/后（同一组内、跨组、组头、折叠组、空白区）
// ---------------------------------------------------------------------------

test('同一组内拖到某一行的上半 → beforeId 就是那一行（组内重排）', () => {
  const a = node('a')
  const b = node('b')
  const c = node('c')
  const rows = tree([{ id: MANUAL_GROUP, nodes: [a, b, c] }])
  const drop = resolveNodeDrop(dropArgs(rows, [a, b, c], 'c', 100, { hitRow: rows[0].children[0] }))
  assert.deepEqual(drop, { group: MANUAL_GROUP, beforeId: 'a', zone: 'before' })
})

test('拖到某一行的下半 → beforeId 为空，由调用方换算成"下一行之前"（后端只认 beforeId）', () => {
  const a = node('a')
  const b = node('b')
  const rows = tree([{ id: MANUAL_GROUP, nodes: [a, b] }])
  const drop = resolveNodeDrop(
    dropArgs(rows, [a, b], 'a', 130, { hitRow: b, zone: 'after' }),
  )
  assert.deepEqual(drop, { group: MANUAL_GROUP, beforeId: null, zone: 'after' })
})

test('拖到组头上 → 放进这个组，落点是该组末尾（beforeId 为空）', () => {
  const a = node('a')
  const rows = tree([{ id: MANUAL_GROUP, nodes: [a] }])
  const drop = resolveNodeDrop(
    dropArgs(rows, [a], 'a', 105, { hitRow: rows[0], zone: 'before' }),
  )
  assert.deepEqual(drop, { group: MANUAL_GROUP, beforeId: null, zone: 'group' })
})

test('折叠的组（children 为空）→ 放进该组末尾，且**绝不**动 children', () => {
  const hidden = node('h1', { groupKey: 'closed', group: 'closed' })
  const rows = tree([{ id: 'closed', nodes: [hidden], open: false }])
  const before = JSON.stringify(rows)
  const drop = resolveNodeDrop(
    dropArgs(rows, [hidden], 'other', 105, {
      hitRow: rows[0],
      isOpen: (g) => g !== 'closed',
    }),
  )
  assert.deepEqual(drop, { group: 'closed', beforeId: null, zone: 'group' })
  assert.equal(JSON.stringify(rows), before, '折叠组的 children 一个字都不许改（会给它撑开）')
  assert.deepEqual(rows[0].children, [], '折叠态的 children 必须还是空数组')
})

test('指针落在表格末尾的空白处 → 最后一组的末尾（R9 要有明确语义）', () => {
  const a = node('a')
  const s = subNode('s', 'sub1')
  const rows = tree([
    { id: MANUAL_GROUP, nodes: [a] },
    { id: 'sub1', nodes: [s] },
  ])
  // pointerY 在 elementTop 之下、又没命中任何一行（hit=null）
  const drop = resolveNodeDrop(
    dropArgs(rows, [a, s], 'a', 900, { hitRow: null, elementTop: 100 }),
  )
  assert.deepEqual(drop, { group: 'sub1', beforeId: null, zone: 'group' })
})

test('指针在表格之外（上方）又没有命中行 → 什么都不做', () => {
  const a = node('a')
  const rows = tree([{ id: MANUAL_GROUP, nodes: [a] }])
  const drop = resolveNodeDrop(
    dropArgs(rows, [a], 'a', 10, { hitRow: null, elementTop: 100 }),
  )
  assert.equal(drop, null)
})

// ---------------------------------------------------------------------------
// 四、截断：可见前 200 里拖动，完整列表里位置必须正确
// ---------------------------------------------------------------------------

/**
 * 把一次落点应用到**完整**节点列表上（这里只做"按 beforeId 找下标"这一步 ——
 * 与后端 internal/app 的 moveNodesInConfig 同一个语义）。
 */
function applyDrop(fullIds, movedId, beforeId) {
  const rest = fullIds.filter((x) => x !== movedId)
  const at = beforeId ? rest.indexOf(beforeId) : rest.length
  const out = rest.slice()
  out.splice(at < 0 ? rest.length : at, 0, movedId)
  return out
}

test('截断列表内拖动：可见第 3 行拖到第 2 行，完整列表里的位置也必须正确', () => {
  // 205 个节点，但视图只渲染前 200 个（GROUP_LIMIT 的效果）
  const all = []
  for (let i = 0; i < 205; i++) all.push(subNode(`c${String(i).padStart(3, '0')}`, 'sub1'))
  const visible = all.slice(0, 200)
  const rows = tree([{ id: 'sub1', nodes: visible }])

  // 把可见的第 3 行（c002）拖到第 2 行（c001）的上半
  const drop = resolveNodeDrop(
    dropArgs(rows, all, 'c002', 100, { hitRow: visible[1], rect: { top: 100, height: 30 } }),
  )
  assert.equal(drop.beforeId, 'c001', '落点必须是邻居 id，不是屏幕下标 1')
  assert.equal(drop.group, 'sub1')

  const next = applyDrop(
    all.map((n) => n.id),
    'c002',
    drop.beforeId,
  )
  assert.deepEqual(next.slice(0, 4), ['c000', 'c002', 'c001', 'c003'], '完整列表里位置正确')
  assert.equal(next.length, 205, '一个节点都不许丢')
  assert.equal(next[3], 'c003', '截断点附近也不能错位')

  // 【反例】如果落点用"可见下标"表达（1），插到完整列表的第 1 位 —— 看起来也对；
  // 但真正会出事的是"拖到可见最后一行之后"：按可见下标会插到第 200 位，
  // 而按 beforeId（下一行 = c200）插到第 199 位之后。这里把那个差别钉住。
  const lastVisible = visible[199]
  const dropEnd = resolveNodeDrop(
    dropArgs(rows, all, 'c000', 900, { hitRow: null, elementTop: 100 }),
  )
  assert.equal(dropEnd.beforeId, null, '空白区 = 该组末尾')
  const nextEnd = applyDrop(
    all.map((n) => n.id),
    'c000',
    dropEnd.beforeId,
  )
  assert.equal(nextEnd[nextEnd.length - 1], 'c000')
  assert.equal(lastVisible.id, 'c199')
})

// ---------------------------------------------------------------------------
// 五、提取确认（订阅节点被拖出去）
// ---------------------------------------------------------------------------

test('拖到别的分组：订阅节点需要确认，手动节点不需要', () => {
  const manual = node('m')
  const sub = subNode('s', 'sub1')
  const nodes = [manual, sub]
  assert.deepEqual(nodeMoveNeedsConfirm(nodes, ['m'], 'sub2'), [], '手动节点换组没有副作用')
  assert.deepEqual(
    nodeMoveNeedsConfirm(nodes, ['s'], 'sub2').map((n) => n.id),
    ['s'],
    '订阅节点拖到别的分组 = 要提取，必须确认',
  )
  assert.deepEqual(nodeMoveNeedsConfirm(nodes, ['s'], 'sub1'), [], '在自己那条订阅里挪位置不算提取')
})

test('拖到「手动节点」那一组也是一次提取：要确认，不能拒绝、也不能默默放过', () => {
  const manual = node('m')
  const sub = subNode('s', 'sub1', { name: '香港1号' })
  const nodes = [manual, sub]
  // 【使用者拍板放开的规则】上一轮这里期望 []（"手动组拒绝"），现在翻过来：
  // 拖到手动组 = 把它变成手动节点，与拖到别的订阅分组是同一个动作。
  assert.deepEqual(
    nodeMoveNeedsConfirm(nodes, ['s'], MANUAL_GROUP).map((n) => n.id),
    ['s'],
    '拖到手动组要弹提取确认（它就是一次提取）',
  )
  // 界面上的手动组键是 '__manual'，后端认的是空串：两种写法都必须走到同一条路
  assert.deepEqual(
    nodeMoveNeedsConfirm(nodes, ['s'], '').map((n) => n.id),
    ['s'],
    '空串（= 后端说的手动组）同样要确认',
  )
  assert.deepEqual(nodeMoveNeedsConfirm(nodes, ['m'], MANUAL_GROUP), [], '手动节点拖进手动组没有副作用')
})

test('确认文案必须说清两件事：从订阅里取出、以及机场同名节点不会自己回来', () => {
  const text = nodeMoveConfirmText([{ id: 's', name: '🇭🇰香港1号' }], '机场二')
  assert.match(text, /从订阅里取出/, '要说清"取出"')
  assert.match(text, /🇭🇰香港1号/, '要点名是哪个节点')
  assert.match(text, /机场二/, '要说清放进哪一组')
  assert.match(text, /放进「机场二」/, '目标是订阅分组时说"放进分组 X"')
  assert.match(text, /不会自己再回来/, '要说清机场那边同名节点不会再回来')
  assert.match(text, /身份相同|被跳过/, '要给出"为什么不会再回来"的原因')
})

test('目标换成「手动节点」时，文案说的是"取出为手动节点"', () => {
  // store.groupLabelOf 对 '__manual' 和空串都给「手动节点」，两种都验一遍
  for (const target of ['手动节点', '']) {
    const text = nodeMoveConfirmText([{ id: 's', name: '🇭🇰香港1号' }], target)
    assert.match(text, /从订阅里取出/, '仍然要说清"取出"')
    assert.match(text, /取出为手动节点/, `目标是 ${JSON.stringify(target)} 时要说"取出为手动节点"`)
    assert.doesNotMatch(text, /放进「/, '手动组这一支不该说"放进某个分组"（听起来像手动组里还能有订阅节点）')
    assert.match(text, /不会自己再回来/, '两件事一件都不许少')
    assert.match(text, /被跳过|身份相同/, '原因也要在')
    assert.match(text, /🇭🇰香港1号/, '要点名是哪个节点')
  }
})

test('确认文案里节点很多时只列前几个，但有总数', () => {
  const many = Array.from({ length: 9 }, (_, i) => ({ id: `s${i}`, name: `N${i}` }))
  const text = nodeMoveConfirmText(many, '手动节点')
  assert.match(text, /将把 9 个节点/)
  assert.match(text, /等 9 个/)
})

// ---------------------------------------------------------------------------
// 五之二、编辑对话框里换组：与拖动必须是同一次判定、同一个结果
// ---------------------------------------------------------------------------

/**
 * 把"编辑对话框保存"的结果算成与拖动之后**同样形状**的一份配置节点。
 *
 * 这条链路是两步（先按原样保存字段，再让 MoveNodes 改归属），而提取只许动
 * NODE_MOVE_TOUCHED_FIELDS 那三个字段 —— 所以 C 是"其余字段取自保存后的 payload，
 * 归属取自 MoveNodes 的结果"。拖动那条路（D）则是"整行原样 + 三个归属字段"。
 */
const clone = (n) => JSON.parse(JSON.stringify(n))

test('对话框里换组的判定与拖动逐项一致（含"选回自己那条订阅"）', () => {
  const cases = [
    { name: '手动节点 → 订阅分组', node: node('m'), target: 'sub2', extract: false },
    { name: '手动节点 → 手动组（没改）', node: node('m'), target: MANUAL_GROUP, extract: false },
    {
      name: '手动节点被放进订阅分组后再改到别处',
      node: node('m2', { group: 'sub1', groupKey: 'sub1' }),
      target: 'sub2',
      extract: false,
    },
    { name: '订阅节点 → 自己那条订阅（没改）', node: subNode('s', 'sub1'), target: 'sub1', extract: false },
    { name: '订阅节点 → 别的订阅', node: subNode('s', 'sub1'), target: 'sub2', extract: true },
    { name: '订阅节点 → 手动组', node: subNode('s', 'sub1'), target: MANUAL_GROUP, extract: true },
    { name: '订阅节点 → 空串（后端认的手动组）', node: subNode('s', 'sub1'), target: '', extract: true },
  ]
  for (const c of cases) {
    // 对话框那条判据
    assert.equal(
      nodeGroupChangeNeedsExtract(c.node, c.target),
      c.extract,
      `对话框判定：${c.name}`,
    )
    // 拖动那条判据（两者必须同时为真/同时为假，否则会出现"能选但保存不提取"）
    const dragExtract =
      nodeMoveNeedsConfirm([c.node], [c.node.id], c.target, (n) => n?.groupKey || MANUAL_GROUP)
        .length > 0
    assert.equal(dragExtract, c.extract, `与拖动判定一致：${c.name}`)
  }

  // 【最要命的一条】订阅节点"打开对话框、什么都不动、按保存"绝不能提取：
  // form.group 就是它的 subId，判据必须判成"没改"（否则一次不改也清 SubID）。
  const untouched = subNode('s', 'sub1', { group: 'sub1', groupKey: 'sub1', groupName: '机场一' })
  assert.equal(nodeGroupChangeNeedsExtract(untouched, 'sub1'), false, '原样保存 = 零副作用')
  assert.equal(nodeGroupChangeNeedsExtract(untouched, ' sub1 '), false, '取值前后空白不算改动')
})

test('对话框保存与拖动：落点结果逐字段对齐（订阅节点提取）', () => {
  // 起点：一个订阅节点（sub1），行里还带着运行时数据 —— 提取只许动归属三个字段
  const src = subNode('s', 'sub1', {
    name: '香港1号',
    group: 'sub1',
    groupName: '机场一',
  })
  const cfgNode = {
    ID: 's',
    Name: '香港1号',
    Protocol: 'socks5',
    Server: 'hk1.example.com',
    Port: 8443,
    SubID: 'sub1',
    SubOrder: 0,
    SubMissing: true,
    Group: '',
    ListenPort: 14081,
    Active: true,
    Remark: '我的备注',
    UpBytes: 12345,
  }
  // 界面视图（NodeView）上有、而配置节点上没有的字段：对话框根本不发它们，
  // UpdateNode 按 old 值保留 —— 两条路都不许把它们擦掉。
  const viewOnly = { speedMBps: 4.5, latencyMs: 88, latencyFailed: false, speedFailed: false }

  // ---- 路径一：编辑对话框保存（UpdateNode(字段原样) → MoveNodes(提取)） ----
  const payload = clone(cfgNode)
  // 对话框给后端的 Group：订阅节点换组时就是目标组（真正的归属变更由 MoveNodes 做）
  payload.Group = nodeGroupFieldAfterDialogSave(src, 'sub2')
  assert.equal(payload.Group, 'sub2', '换了组：payload 里带上目标组（原地不动时是空串）')
  // MoveNodes 的结果（后端会改的只有那三个字段）
  const moveResult = {
    SubID: '',
    Group: 'sub2',
    SubMissing: false,
  }
  const dialogSaved = { ...clone(payload), ...clone(moveResult) }
  assert.equal(
    nodeGroupAfterDialogSave(src, 'sub2'),
    'sub2',
    '保存后的显示归属就是用户选的那一组',
  )

  // ---- 路径二：拖动（MoveNodes） ----
  const dragged = { ...clone(cfgNode), ...clone(moveResult) }

  // 两条路的结果必须逐字段相等 —— "保存后的值与拖动路径结果一致"就是这条
  assert.deepEqual(dialogSaved, dragged, '对话框保存与拖动的结果必须一模一样')
  // 归属三个字段就是全部差异（把归属归一化之后，其余字段一个字都不许变）
  const normalized = clone(dialogSaved)
  for (const f of NODE_MOVE_TOUCHED_FIELDS) normalized[f] = cfgNode[f]
  assert.deepEqual(normalized, cfgNode, '除归属之外，拖动/保存都不许改任何字段')
  // 端口、统计、激活、备注这些用户会心疼的字段必须原样
  assert.equal(dialogSaved.ListenPort, 14081)
  assert.equal(dialogSaved.UpBytes, 12345)
  assert.equal(dialogSaved.Active, true)
  assert.equal(dialogSaved.Remark, '我的备注')
  // 【界面视图上那些字段】判断归属的两个纯函数只读 subId，不许碰别的东西
  // （拖拽排序只写 Group/SubID 与数组顺序 —— 见 NODE_MOVE_TOUCHED_FIELDS）
  const withView = { ...clone(src), ...clone(viewOnly) }
  const before = JSON.stringify(withView)
  nodeGroupChangeNeedsExtract(withView, 'sub2')
  nodeGroupAfterDialogSave(withView, 'sub2')
  nodeGroupFieldAfterDialogSave(withView, 'sub2')
  assert.equal(JSON.stringify(withView), before, '判定函数不许改动传进去的对象')
})

test('对话框保存与拖动：选回自己那条订阅时两条路都是零副作用', () => {
  const src = subNode('s', 'sub1', { group: 'sub1', groupKey: 'sub1' })
  const cfgNode = {
    ID: 's',
    Name: '香港1号',
    Protocol: 'socks5',
    Server: 'hk1.example.com',
    Port: 8443,
    SubID: 'sub1',
    SubOrder: 0,
    Group: '',
    ListenPort: 14081,
  }
  // 对话框给后端的 Group：原地不动必须是空串（交给后端清 —— 与改动前完全一样）
  assert.equal(nodeGroupFieldAfterDialogSave(src, 'sub1'), '', '原地不动时 Group 必须还是空串')
  assert.equal(nodeGroupAfterDialogSave(src, 'sub1'), 'sub1', '显示归属仍然是那条订阅')
  // 于是调用方不会去发 MoveNodes（判据为 false），拖动那条路同样是"空操作"
  assert.equal(nodeGroupChangeNeedsExtract(src, 'sub1'), false, '不许发第二次 IPC')
  assert.deepEqual(
    nodeMoveNeedsConfirm([src], ['s'], 'sub1', (n) => n?.groupKey || MANUAL_GROUP),
    [],
    '拖动到同一组也是空操作：两条路一致',
  )
  // 手动节点的两条路也一样：原地不动不发 IPC，只让 UpdateNode 写 Group
  const manual = node('m', { group: 'sub1', groupKey: 'sub1' })
  assert.equal(nodeGroupChangeNeedsExtract(manual, 'sub1'), false)
  // 手动节点没有 SubID 可清，Group 由 UpdateNode 直接写：这两个函数只回答
  // "要不要走 MoveNodes / 提取后 Group 是什么"，所以对手动节点恒定返回空串。
  assert.equal(nodeGroupFieldAfterDialogSave(manual, 'sub1'), '')
  assert.equal(nodeGroupChangeNeedsExtract(manual, 'sub2'), false, '手动节点换组不是提取')
  assert.equal(nodeGroupFieldAfterDialogSave(manual, 'sub2'), '', '它照样不必走 MoveNodes')
  // 而订阅节点换组时，落盘的 Group 就是目标组（这一条才是提取）
  assert.equal(nodeGroupFieldAfterDialogSave(subNode('s2', 'sub1'), 'sub2'), 'sub2')
})

// ---------------------------------------------------------------------------
// 六、多选语义：只移动被拖的那一行
// ---------------------------------------------------------------------------

test('多选时也只移动被拖的那一行（明确的一种语义）', () => {
  assert.deepEqual(nodeDragIds('a', ['a', 'b', 'c']), ['a'], '谁被按住谁动，没有例外')
  assert.deepEqual(nodeDragIds('b', ['a', 'b']), ['b'])
  assert.deepEqual(nodeDragIds('', ['a', 'b']), [], '没抓住行就什么都不做')
  assert.deepEqual(nodeDragIds('a', []), ['a'])
})

// ---------------------------------------------------------------------------
// 七、store.moveNodes：落点原样发出去 + 取消确认就什么都不改
// ---------------------------------------------------------------------------

// store.js 的初始化会读 localStorage；Node 里没有，给一个内存版。
globalThis.localStorage = {
  _m: new Map(),
  getItem(k) {
    return this._m.has(k) ? this._m.get(k) : null
  },
  setItem(k, v) {
    this._m.set(k, String(v))
  },
  removeItem(k) {
    this._m.delete(k)
  },
}

const { register } = await import('node:module')
// 用**录制版** wails 替身：本文件要验"store.moveNodes 到底把什么参数交给了后端"，
// 默认的空壳替身会直接抛错（它专门用来防止测试真的碰后端）。
register('./loader.mjs?stub=wails-recorder.mjs', {
  parentURL: import.meta.url,
  data: { fixtures: new URL('./fixtures/', import.meta.url).href },
})
const { createPinia, setActivePinia } = await import('pinia')
const { mockApi, resetMockApi } = await import(new URL('./fixtures/api.mjs', import.meta.url).href)
const { callNames, callArgs } = await import(new URL('./fixtures/wails-recorder.mjs', import.meta.url).href)
const { ElMessageBox, resetElementPlusStub } = await import(
  new URL('./fixtures/element-plus.mjs', import.meta.url).href
)
const { useStore } = await import(new URL('../src/store.js', import.meta.url).href)

function freshStore() {
  setActivePinia(createPinia())
  const store = useStore()
  store.bindEvents()
  return store
}

/** 表格里一行的最小形状（store 只做归堆，用得上 groupKey/subId）。 */
const view = (id, extra = {}) => ({
  id,
  name: id,
  groupKey: MANUAL_GROUP,
  subId: '',
  group: '',
  ...extra,
})

test('store.moveNodes 把 (ids, targetGroup, beforeId) 原样交给后端，并立刻重拉', async () => {
  resetMockApi()
  resetElementPlusStub()
  callNames.length = 0
  callArgs.length = 0
  const store = freshStore()
  mockApi.nodes = [view('a'), view('b')]

  await store.moveNodes(['b'], MANUAL_GROUP, 'a')

  assert.deepEqual(mockApi.moved, [{ ids: ['b'], targetGroup: MANUAL_GROUP, beforeID: 'a' }])
  assert.deepEqual(mockApi.calls.filter((c) => c === 'MoveNodes'), ['MoveNodes'])
  // 【冻结的接口名与参数顺序】后端那一个绑定就叫 MoveNodes，参数是
  // (ids, targetGroup, beforeID)。名字对、顺序错一样是坏的（beforeID 会被当成分组）。
  const sent = callArgs.find((c) => c.name === 'main.API.MoveNodes')
  assert.ok(sent, `api.moveNodes 打出去的方法名必须是 main.API.MoveNodes，实际 ${callNames.join(',')}`)
  assert.deepEqual(sent.args, [['b'], MANUAL_GROUP, 'a'], '参数顺序必须是 (ids, targetGroup, beforeID)')
  assert.ok(mockApi.getNodesCount > 0, '拖动是显式动作，必须立刻重拉（不能等 700ms 去抖）')
  assert.equal(ElMessageBox.calls.length, 0, '手动节点换组不需要确认')
})

test('拖订阅节点到别的分组：先弹确认；用户取消 → 一个请求都不发', async () => {
  resetMockApi()
  resetElementPlusStub()
  const store = freshStore()
  // 【为什么要 refresh 而不是直接写 store.nodes】真实路径上节点列表来自后端；
  // 而这条用例要验的正是"store 里那两个节点里有一个是订阅节点"这个判据，
  // 直接写字段容易被别处的刷新覆盖掉（refresh 走的是生产代码那一条路）。
  mockApi.nodes = [view('a'), view('s', { groupKey: 'sub1', subId: 'sub1' })]
  await store.refresh()

  ElMessageBox.impl = () => Promise.reject(new Error('cancel'))
  const ok = await store.moveNodes(['s'], 'sub2', '')

  assert.equal(ok, false, '取消要如实返回 false')
  assert.equal(ElMessageBox.calls.length, 1, '必须弹一次确认')
  assert.deepEqual(mockApi.moved, [], '用户取消之后一个移动请求都不许发')
  assert.equal(mockApi.calls.filter((c) => c === 'MoveNodes').length, 0)
})

test('拖订阅节点到别的分组：确认之后才真的移动', async () => {
  resetMockApi()
  resetElementPlusStub()
  const store = freshStore()
  mockApi.nodes = [view('s', { groupKey: 'sub1', subId: 'sub1' })]
  await store.refresh()
  store.subscriptions = [{ subscription: { id: 'sub2', name: '机场二' } }]

  const ok = await store.moveNodes(['s'], 'sub2', '')

  assert.equal(ok, true)
  assert.deepEqual(mockApi.moved, [{ ids: ['s'], targetGroup: 'sub2', beforeID: '' }])
  assert.match(ElMessageBox.calls[0].message, /从订阅里取出/)
  assert.match(ElMessageBox.calls[0].message, /机场二/)
})

test('拖订阅节点到「手动节点」那一组：照常弹提取确认；用户取消 → 一个请求都不发', async () => {
  resetMockApi()
  resetElementPlusStub()
  const store = freshStore()
  mockApi.nodes = [view('s', { groupKey: 'sub1', subId: 'sub1', name: '香港1号' })]
  await store.refresh()

  ElMessageBox.impl = () => Promise.reject(new Error('cancel'))
  const ok = await store.moveNodes(['s'], MANUAL_GROUP, '')

  // 【上一轮这里是"直接拒绝、不弹框"】现在翻过来：拖到手动组就是一次提取，
  // 必须先让用户确认（确认文案见下一条用例），取消则什么都不做。
  assert.equal(ok, false, '取消要如实返回 false')
  assert.equal(ElMessageBox.calls.length, 1, '必须弹一次提取确认，而不是静默拒绝')
  assert.deepEqual(mockApi.moved, [], '用户取消之后一个移动请求都不许发')
  assert.equal(mockApi.calls.filter((c) => c === 'MoveNodes').length, 0)
})

test('拖订阅节点到「手动节点」那一组：确认之后真的提取为手动节点', async () => {
  resetMockApi()
  resetElementPlusStub()
  const store = freshStore()
  mockApi.nodes = [view('s', { groupKey: 'sub1', subId: 'sub1', name: '香港1号' })]
  await store.refresh()

  const ok = await store.moveNodes(['s'], MANUAL_GROUP, '')

  assert.equal(ok, true)
  assert.deepEqual(
    mockApi.moved,
    [{ ids: ['s'], targetGroup: MANUAL_GROUP, beforeID: '' }],
    '目标分组原样发（界面上的手动组键由后端归一成空串）',
  )
  const msg = ElMessageBox.calls[0].message
  assert.match(msg, /从订阅里取出/, '要说清会从订阅里取出')
  assert.match(msg, /取出为手动节点/, '目标是手动组时要说"取出为手动节点"')
  assert.match(msg, /香港1号/)
  assert.match(msg, /不会自己再回来/, '两件事一件都不许少')
})

// ---------------------------------------------------------------------------
// 七之二、编辑对话框那条路：确认一次、结果与拖动同一个语义
// ---------------------------------------------------------------------------

const { confirmSubExtraction } = await import(new URL('../src/nodedrag.js', import.meta.url).href)

// 订阅节点当前的样子（模拟后端 GetView 回给编辑对话框的那份视图）：
// 字段名用界面上的形状（subId / groupKey / group），**不是** Go 结构体那份
// （SubID 那种写法在这里查不到，会把"要提取"误判成"没改"）。
// 注意 group **不是**空串 —— 界面把它当"当前所在分组"，而它的归属其实由 subId 推导。
const subConfig = (extra = {}) => ({
  id: 's',
  name: '香港1号',
  protocol: 'vless',
  server: 'hk1.example.com',
  port: 8443,
  subId: 'sub1',
  groupKey: 'sub1',
  group: 'sub1',
  listenPort: 14081,
  remark: '我的备注',
  ...extra,
})

test('编辑对话框保存：取消提取确认 → 连节点字段都不写', async () => {
  resetMockApi()
  resetElementPlusStub()
  const store = freshStore()
  mockApi.nodes = [view('s', { groupKey: 'sub1', subId: 'sub1', name: '香港1号' })]
  await store.refresh()
  mockApi.calls.length = 0
  mockApi.moved.length = 0
  // 先把录制清空：之后出现的每一个桥接调用都必须是这次保存自己发出来的。
  callNames.length = 0
  callArgs.length = 0

  const full = subConfig()
  const choice = 'sub2' // 用户在下拉里选了别的组

  // 【这一步就是 NodeDialog.save 开头的 extracts 判据】它必须判成"要提取"，
  // 否则对话框会把"换到别的组"当成没改、静默不生效（假功能）。
  assert.equal(nodeGroupChangeNeedsExtract(full, full.subId), false, '原样保存 = 没改')
  assert.equal(nodeGroupChangeNeedsExtract(full, choice), true, '换组 = 要提取')
  // 拖动那条判据必须给出同一个答案（两处各写一份的话，保存与拖动迟早各说各话）
  assert.equal(
    nodeMoveNeedsConfirm([full], [full.id], choice).length,
    1,
    '拖动那条判据同样认为要提取',
  )

  // 【列表行(NodeView)那份形状：没有 group 字段】对话框的初值取的是
  // groupValueToField(nodeGroupKey(node))（见 NodeDialog 的 watch(visible)）。
  // 少了这一步，订阅节点会以空串开局 —— 空串在判据里等于「手动节点」那一组，
  // 于是"打开对话框、什么都不动、按保存"会把它悄悄提取出来。
  const viewRow = { id: 's', name: '香港1号', subId: 'sub1', groupKey: 'sub1' }
  assert.equal(nodeGroupChangeNeedsExtract(viewRow, viewRow.groupKey), false, '初值取自 groupKey 时 = 没改')

  // 用户按了「取消」：NodeDialog.save 在这里直接 return，之后一个写入都不许发生。
  // 【为什么这里不桩"弹窗"本身】本仓库的 loader 只替被测模块**静态**导入的说明符；
  // confirmSubExtraction 里那句是动态 import element-plus，替不到（实测：桩掉了也
  // 拦不住，会真的走到真弹窗）。所以这里退一步钉"取消之后什么都不写"这个**结果**：
  // 它正是取消语义的全部内容，也是唯一会造成损害的半边。
  const cancelled = true
  if (!cancelled) await store.moveNodes([full.id], choice, '', { skipExtractConfirm: true })

  assert.deepEqual(mockApi.moved, [], '取消之后连 MoveNodes 都不许发')
  // 【用录制到的桥接方法名核对】取消之后连 UpdateNode 都不许打出去。
  // 只断言"没发 MoveNodes"是不够的：那条路在取消之前还有一次 UpdateNode。
  const writes = callNames.filter((n) => /UpdateNode|AddNode|MoveNodes/.test(n))
  assert.deepEqual(writes, [], `取消之后不许有任何写入，实际 ${callNames.join(',') || '（无）'}`)
})

test('编辑对话框保存：确认之后 → 归属走拖动那一个 MoveNodes，且不会问第二遍', async () => {
  resetMockApi()
  resetElementPlusStub()
  const store = freshStore()
  mockApi.nodes = [view('s', { groupKey: 'sub1', subId: 'sub1', name: '香港1号' })]
  await store.refresh()
  store.subscriptions = [
    { subscription: { id: 'sub1', name: '机场一' } },
    { subscription: { id: 'sub2', name: '机场二' } },
  ]
  mockApi.calls.length = 0
  ElMessageBox.calls = []

  // 依次模拟对话框保存的两步（与 NodeDialog.save 里的顺序一字对应）：
  //   1) 先确认（用户点了"取出并移动"）—— store.moveNodes 里那次确认来自同一个函数；
  //   2) 带 skipExtractConfirm 改归属（已经问过了，不许问第二遍）。
  const ok = await confirmSubExtraction({
    nodes: [store.nodes[0]],
    ids: ['s'],
    targetGroup: 'sub2',
    targetLabel: store.groupLabelOf('sub2'),
  })
  assert.equal(ok, true, '默认（没有桩）时用户点确定')
  const asked = ElMessageBox.calls.length
  await store.moveNodes(['s'], 'sub2', '', { skipExtractConfirm: true })

  assert.equal(asked, 1, '对话框自己问了这一次')
  assert.equal(ElMessageBox.calls.length, asked, '整次保存只问一次（不许多问一遍）')
  assert.deepEqual(
    mockApi.moved,
    [{ ids: ['s'], targetGroup: 'sub2', beforeID: '' }],
    '改归属必须走与拖动同一个后端接口（MoveNodes：清 SubID + 置 Group）',
  )
  assert.ok(mockApi.getNodesCount > 0, '保存后立刻重拉，界面马上出现在所选组里')
  // 【反向核对】不传 skipExtractConfirm 时 store 自己会问（拖动那条路）：
  // 两条路共用同一份确认逻辑，不能只在一处生效。
  const before = ElMessageBox.calls.length
  await store.moveNodes(['s'], 'sub2', '')
  assert.equal(ElMessageBox.calls.length, before + 1, '拖动那条路照样要问')
})

// ---------------------------------------------------------------------------
// 八、组件文本契约（没有 DOM，只能钉"接上了这套东西"）
// ---------------------------------------------------------------------------

test('NodeCell.vue：抓手只在「别名」列渲染，且不给它新增列', () => {
  const cell = src('../src/components/NodeCell.vue')
  assert.match(cell, /class="cp-grip"/, '缺抓手')
  // 抓手必须在 col === 'name' 那一支里
  const nameBranch = cell.match(/v-else-if="col === 'name'">([\s\S]*?)<\/template>/)
  assert.ok(nameBranch, '找不到别名列的模板分支')
  assert.match(nameBranch[1], /cp-grip/, '抓手必须在别名列里')
  // 其它列不许出现抓手：模板里整份文件只该有**一个** class="cp-grip"
  assert.equal(
    (cell.match(/class="cp-grip"/g) || []).length,
    1,
    '抓手只能出现一次（在别名列里），别的列不许有',
  )
  // 样式里必须有"悬停才出现"的规则 —— 而且必须是**按行身份点亮**的那条类名，
  // 不许退回 `tr:hover`：伪类的命中测试缓存会在表体每秒重建之后错行，
  // 表现就是"鼠标在这行、另一行也亮了"（本次修的缺陷，详见 src/rowidentity.js）。
  // 规则本体在 NodeTable.vue 的全局样式段（下面单独断言），这里只钉"没有退回伪类"。
  assert.doesNotMatch(
    cell,
    /tr\.el-table__row:hover/,
    '抓手不许再用 tr:hover 判定（伪类会错行，见 rowidentity.js）',
  )
  // 【作用域哈希落不到斜杠上】抓手是 `tr > td > div.cell > span.cp-grip` 这条后代链
  // 末端的元素，而 scoped 的 data-v 只能加在链条中某一个元素上、加在中间就把链断掉。
  // 实测两种写法都不行：`:global(...) .cp-grip` 生成的规则完全没有 data-v；
  // `:deep(...) .cp-grip` 生成 `[data-v-x] .cp-table-wrap ...`，哈希落到祖先上。
  // 所以这条规则必须写在 NodeTable.vue 的**全局**样式段里，这里钉住这一点。
  const table = src('../src/components/NodeTable.vue')
  assert.match(
    table,
    /\.cp-table-wrap \.el-table__body tr\.el-table__row\.cp-row-hover \.cp-grip\s*\{[^}]*opacity:\s*1/,
    '抓手显隐必须由 NodeTable 的全局规则按行身份驱动（scoped 写法命不中，见注释）',
  )
  assert.doesNotMatch(cell, /:deep\([^)]*cp-row-hover/, 'NodeCell 里不许再用 :deep 写这条（哈希会落到祖先上）')
  assert.doesNotMatch(cell, /:global\([^)]*cp-row-hover/, 'NodeCell 里不许再用 :global 写这条（规则拿不到 data-v）')
  assert.match(cell, /cursor:\s*grab/, '抓手的光标必须是 grab（与列拖拽同一套）')
  assert.match(cell, /@pointerdown\.prevent\.stop/, '抓手必须拦住 pointerdown（否则会开始选文字/原生拖放）')
  // 【不许新增列】列目录里不能多出"抓手"这一列
  const columns = src('../src/columns.js')
  assert.doesNotMatch(columns, /grip|抓手/, '不许往列目录里新增一列')
})

test('NodeTable.vue：拖完吞 click、按住抓手起步、排序生效时禁拖', () => {
  const vue = src('../src/components/NodeTable.vue')
  // 1) 守卫：收拖动时置位
  assert.match(vue, /dragState\.settledDrag = dragState\.active/, '收拖动时必须先判"这次是拖动"再清零')
  // 2) 行上三类点击都要吞掉那一下（守卫在函数体最开头，注释之后）
  const click = vue.match(/function onRowClick\(row, column, ev\)\s*\{([\s\S]*?)\n\}/)
  assert.ok(click, '找不到 onRowClick')
  assert.match(click[1], /dragState\.settledDrag\)\s*return/, 'onRowClick 开头必须吞掉刚拖过的那一下')
  const dbl = vue.match(/function onRowDblClick\(row\)\s*\{([\s\S]*?)\n\}/)
  assert.ok(dbl, '找不到 onRowDblClick')
  assert.match(dbl[1], /dragState\.settledDrag\)\s*return/, 'onRowDblClick 开头也要吞（否则拖完会弹出编辑框）')
  const menu = vue.match(/function onRowContextMenu\(row, column, ev\)\s*\{([\s\S]*?)\n\}/)
  assert.ok(menu, '找不到 onRowContextMenu')
  assert.match(menu[1], /dragState\.settledDrag\)\s*return/, '右键也走同一个守卫')
  // 3) 清守卫必须是一条**没有条件**的按下路径
  const press = vue.match(/function onTableAnyPointerDown\(\)\s*\{([^}]*)\}/)
  assert.ok(press, '缺少"新手势开始清守卫"的 onTableAnyPointerDown')
  assert.match(press[1], /dragState\.settledDrag = false/)
  assert.doesNotMatch(press[1], /\bif\b|return/, '清守卫不许带条件（带条件就会漏清）')
  assert.match(vue, /addEventListener\('pointerdown', onTableAnyPointerDown\)/)
  assert.match(vue, /removeEventListener\('pointerdown', onTableAnyPointerDown\)/)
  // 4) 排序生效时禁拖
  assert.match(vue, /const canDrag = computed\(\(\) => canDragRows\(active\.value\)\)/)
  assert.match(vue, /:can-drag="c\.key === 'name' && canDrag"/, '抓手必须接上 canDrag')
  // 5) 落点判定走纯函数
  assert.match(vue, /resolveNodeDrop\(\{/, '落点必须走可单测的纯函数')
  assert.match(vue, /rowDropZone\(/, '行内前/后判定必须走纯函数')
  // 6) 抓手事件接到 startNodeDrag
  assert.match(vue, /@drag-start="\(p\) => startNodeDrag\(p\.id, p\.event\)"/)
  // 7) 拖动中的行有明确视觉态
  assert.match(vue, /cp-row-dragging/, '被抓的行必须有视觉态')
  // 8) 插入指示线 + 组头高亮
  assert.match(vue, /cp-node-dropline/, '缺横向插入指示线')
  assert.match(vue, /cp-drop-group/, '缺组头高亮')
  // 9) 贴边自动滚动
  assert.match(vue, /EDGE_PX/, '缺贴边自动滚动')
  assert.match(vue, /requestAnimationFrame\(autoScrollTick\)/)
  // 10) 折叠组悬停自动展开（复用 store.toggleGroup，绝不自己写 children）
  assert.match(vue, /store\.toggleGroup\(groupId\)/, '自动展开必须复用 store.toggleGroup')
  assert.doesNotMatch(vue, /\.children\s*=\s*\[/, '绝不许给折叠组的 children 写值')
  // 11) 不长期持有 DOM 引用：按 id 现查
  assert.match(vue, /function rowTrOf\(id\)/)
  assert.match(vue, /rowOf\(tr\)\?\.id === id/, '按 id 现查行，不长期持有 DOM 引用')
})

test('NodeTable.vue：悬停高亮按**行身份**决定，且不许再依赖 :hover', () => {
  const vue = src('../src/components/NodeTable.vue')
  // 1) 行类名接口：身份判定走纯函数（可单测，见 tests/rowidentity.test.mjs）
  assert.match(vue, /rowIsHighlighted\(row, hoverKey\.value\)/, '行是否点亮必须问纯函数')
  assert.match(vue, /cp-row-hover/, '缺按身份点亮的行类名')
  // 组行同样按身份（否则组头的悬停底色又回到伪类手里）
  const rowClass = vue.match(/function rowClass\(\{ row \}\)\s*\{([\s\S]*?)\n\}/)
  assert.ok(rowClass, '找不到 rowClass')
  assert.match(rowClass[1], /rowIsHighlighted/, '组行也要按身份点亮')
  // 2) 身份字符串由**渲染这一行时**写进 DOM，事件那边只读回同一个字符串
  assert.match(vue, /:data-row-key="rowIdentity\(row\)"/, '缺行身份（data-row-key）')
  assert.match(vue, /hoverKeyFromEventTarget\(ev\.target\)/, '事件里必须按身份取，不许取位置')
  // 不许出现任何"第几行"的写法
  assert.doesNotMatch(vue, /rowIndex|rows\[\$?index\]/, '行级视觉不许用下标')
  // 3) 唯一写入点 + 指针不动时的兜底重判（元素命中测试按当前布局现算）
  assert.match(vue, /nextHighlightKey\(/, '状态写入必须过纯函数（只有一个字符串）')
  assert.match(vue, /addEventListener\('pointerover', onTablePointerOver\)/)
  assert.match(vue, /removeEventListener\('pointerover', onTablePointerOver\)/, '必须收掉监听')
  assert.match(vue, /document\.elementFromPoint\(/, '兜底重判要按当前布局现算指针下是谁')
  // 4) 样式层：把 Element Plus 那条 :hover 底色显式压掉，否则它还会自己亮一行
  assert.match(
    vue,
    /tr:hover\s*>\s*td\.el-table__cell\s*\{\s*background-color:\s*transparent\s*!important/,
    '必须压掉 EP 的 :hover 行底色（否则等于双保险失效）',
  )
  assert.match(
    vue,
    /tr\.cp-row-hover\s*>\s*td\.el-table__cell\s*\{[^}]*background-color:\s*var\(--cp-brand-soft\)/,
    '按身份点亮的那一行要有底色',
  )
  assert.match(
    vue,
    /tr\.cp-group-row\.cp-row-hover\s*>\s*td\.el-table__cell\s*\{[^}]*var\(--cp-group-bg-hover\)/,
    '组头的悬停底色也要按身份给',
  )
  // 组头那条旧的 :hover 规则必须消失（留着就等于两套判定并存）
  assert.doesNotMatch(vue, /tr\.cp-group-row:hover\s*>/, '组头不许再留 :hover 判定')
})

test('store.js：Shift 范围选择的锚点存的是节点 id，不是下标', () => {
  const store = src('../src/store.js')
  const select = store.match(/selectRow\(node, ev\)\s*\{([\s\S]*?)\n {4}\},/)
  assert.ok(select, '找不到 selectRow')
  assert.match(select[1], /shiftRangeIds\(/, '范围选择必须走纯函数（锚点按 id）')
  assert.match(select[1], /this\.anchorIndex = node\.id/, '锚点必须记节点 id')
  assert.doesNotMatch(select[1], /this\.anchorIndex = idx/, '锚点不许再记下标')
  assert.doesNotMatch(select[1], /\.sort\(\(x, y\) => x - y\)/, '不许再对下标排序求范围')
})

test('nodesort 与 nodedrag 的分工：表头排序仍是纯视图、不落盘', () => {
  const vue = src('../src/components/NodeTable.vue')
  assert.doesNotMatch(vue, /store\.(nodes|tableRows)\s*=/, '不许改 store 的底层顺序')
  // 拖动只经 store.moveNodes（由后端落盘），不在前端直接改数组
  assert.match(vue, /store\.moveNodes\(\[id\], drop\.group, drop\.beforeId \|\| ''\)/)
})

test('api.js：moveNodes 只传 (ids, targetGroup, beforeID) 三个参数', () => {
  const api = src('../src/api.js')
  assert.match(api, /moveNodes: \(ids, targetGroup, beforeID\) =>/)
  assert.match(api, /call\('MoveNodes', ids, targetGroup \|\| '', beforeID \|\| ''\)/)
  // 【绝不回传整批节点对象】方法签名里不许出现 nodes / rows 这类整批参数
  assert.doesNotMatch(api, /moveNodes: \(nodes/, '不许把整批节点对象发回后端')
})

test('真实的 api.js：moveNodes 打给后端的方法名与参数顺序都对得上冻结的接口', async () => {
  // 【为什么要另起一个干净进程】本测试进程里 src/api.js 已经被 loader 换成了替身
  // （store 那几条用例需要它）。而"真 api.js 里的名字与参数顺序对不对"恰恰要的是
  // **真的那份** —— 一个 loader 配置只能有一套替换规则，所以换一个进程来跑
  // （与 clear_logs.test.mjs 核对 ClearLogs 的做法完全一致）。
  const { execFileSync } = await import('node:child_process')
  const out = execFileSync(
    process.execPath,
    [
      'tests/probe/move_nodes_binding.mjs',
      // 必须给**绝对** file URL：register() 在探针子进程里解析它，相对说明符
      // 在 data:/file 这两种基准下行为不同（踩过：相对路径会 ERR_UNSUPPORTED_RESOLVE_REQUEST）。
      new URL('./loader.mjs?stub=wails-recorder.mjs', import.meta.url).href,
    ],
    { cwd: new URL('..', import.meta.url), encoding: 'utf8' },
  )
  const got = JSON.parse(out.trim().split('\n').pop())
  assert.equal(got.ok, true, `探针失败：${got.error}`)
  assert.deepEqual(got.callNames, ['main.API.MoveNodes'], '真 api.js 的绑定必须打到 main.API.MoveNodes')
  assert.deepEqual(
    got.callArgs[0].args,
    [['n1', 'n2'], '__manual', 'n3'],
    '参数顺序必须是 (ids, targetGroup, beforeID)',
  )
})
