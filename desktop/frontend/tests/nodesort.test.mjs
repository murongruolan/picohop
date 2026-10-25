/**
 * nodesort.js 的验证脚本（node --test）。
 *
 * 【为什么这些用例值得写】排序里有三处"错了用户一眼就能看出来、但代码上看不出"的地方：
 *   1. 三态循环（升 → 降 → 还原）。写错的典型是"第三次点击变成再升一次"，
 *      于是还原这条路彻底没有，用户只能靠刷新列表回到原样；
 *   2. 别名的比较规则。用 `<` 比码点会同时错三件事：A10 跑到 A9 前面、
 *      中文按码点乱序、emoji 前缀的节点被甩到一头 —— 用例把它们逐条钉住；
 *   3. 「没有值」的沉底。未分配端口、没测出延迟、测速失败在**两个方向**都必须在最后；
 *      写成"当 0 参与比较"的话升序时第一屏会全是「未分配」。
 * 另外两条是硬约束：只有组内节点重排（分组头不动），以及排序**绝不碰**底层数组
 * （碰了的话"第三次点击还原"就不可靠了）。
 *
 * 【没有验到的】这里没有 DOM、没有 Element Plus、没有真机点击：
 *   箭头长什么样、点击落到 sort-change 的时序、拖拽之后那一下是否真的被吞掉，
 *   都只是用文本契约钉住"组件用了这些函数、接上了这些事件"，不等于观感与手感。
 *   本仓库的测试设施跑不了真机交互。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  SORTABLE_KEYS,
  activeSort,
  latestLatency,
  nextSortState,
  sortRows,
} from '../src/nodesort.js'

const src = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

/** 造一个节点。默认给一份"什么都没测过"的干净字段，用例只覆盖自己关心的那几个。 */
const node = (id, extra = {}) => ({
  id,
  name: id,
  listenPort: 0,
  portPending: false,
  latencyKind: '',
  latencyMs: 0,
  realMs: 0,
  speedMbps: 0,
  ...extra,
})

/**
 * 造一棵"分组树行"：组行 + 组内节点，和 store.tableRows 的形状一致。
 * 组行是顶层行（分组头），节点挂在它的 children 上。
 */
const tree = (groups) =>
  groups.map((g) => ({
    id: `g:${g.id}`,
    __group: true,
    group: { id: g.id, name: g.id, nodes: g.nodes },
    children: g.nodes,
    hiddenCount: 0,
  }))

/** 只取每组的 children 顺序（这是排序唯一该动的东西）。 */
const orderOf = (rows) => rows.map((r) => r.children.map((n) => n.id))

// ---------------------------------------------------------------------------
// 一、可排序的列：只有产品要求的这四列
// ---------------------------------------------------------------------------

test('只有别名 / 本地端口 / 延迟 / 速度四列可排序', () => {
  assert.deepEqual(SORTABLE_KEYS, ['name', 'listenPort', 'latency', 'speed'])
})

// ---------------------------------------------------------------------------
// 二、三态循环：升 → 降 → 还原
// ---------------------------------------------------------------------------

test('同一列连点三次：升 → 降 → 关闭（还原）', () => {
  let s = { key: '', order: null }
  s = nextSortState(s, 'latency')
  assert.deepEqual(s, { key: 'latency', order: 'ascending' }, '第一次必须升序')
  s = nextSortState(s, 'latency')
  assert.deepEqual(s, { key: 'latency', order: 'descending' }, '第二次降序')
  s = nextSortState(s, 'latency')
  assert.deepEqual(s, { key: '', order: null }, '第三次必须整个关掉（列也要清掉）')
  // 关掉之后再点，从头开始
  s = nextSortState(s, 'latency')
  assert.deepEqual(s, { key: 'latency', order: 'ascending' })
})

test('点另一列：从升序开始，旧列的状态整个丢掉（箭头才不会再留在旧列上）', () => {
  let s = nextSortState({ key: '', order: null }, 'latency')
  s = nextSortState(s, 'latency')
  assert.equal(s.order, 'descending', '先在延迟列上排到降序')
  const next = nextSortState(s, 'name')
  assert.deepEqual(next, { key: 'name', order: 'ascending' }, '换列必须从升序开始')
  assert.equal(next.key === 'latency', false, '旧列不能还留在状态里')
})

test('同一列但方向是空的（隐藏列清过状态）：从升序重新开始', () => {
  assert.deepEqual(nextSortState({ key: 'speed', order: null }, 'speed'), {
    key: 'speed',
    order: 'ascending',
  })
})

test('prop 是空串（比如排序被清掉那次）：当作关闭，不当成排一列空列', () => {
  assert.deepEqual(nextSortState({ key: 'name', order: 'ascending' }, ''), {
    key: '',
    order: null,
  })
})

test('activeSort：点过排序的列被隐藏后，必须当作没排序', () => {
  const s = { key: 'latency', order: 'ascending' }
  assert.deepEqual(activeSort(s, ['name', 'latency']), s, '还显示着就照排')
  assert.equal(activeSort(s, ['name', 'speed']), null, '被隐藏了就不排（箭头也不该在）')
  assert.equal(activeSort({ key: '', order: null }, ['name']), null)
})

// ---------------------------------------------------------------------------
// 三、别名：Collator 而不是码点比较
// ---------------------------------------------------------------------------

test('别名：A9 排在 A10 前面（numeric: true；用 < 比会反过来）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('a10', { name: 'A10(x1)' }),
        node('a9', { name: 'A9(x1)' }),
        node('a2', { name: 'A2(x1)' }),
      ],
    },
  ]
  const out = sortRows(rows, { key: 'name', order: 'ascending' })
  assert.deepEqual(orderOf(out), [['a2', 'a9', 'a10']])
  assert.deepEqual(
    sortRows(rows, { key: 'name', order: 'descending' }).map((r) => r.children.map((n) => n.id)),
    [['a10', 'a9', 'a2']],
  )
})

test('别名：大小写/全半角混排不产生离谱顺序（sensitivity: base）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [node('b', { name: 'beta' }), node('a', { name: 'Alpha' }), node('c', { name: 'ALPHA' })],
    },
  ]
  const ids = sortRows(rows, { key: 'name', order: 'ascending' })[0].children.map((n) => n.id)
  // Alpha 与 ALPHA 视为同一个键（顺序由稳定性保持：Alpha 在前），整体排在 beta 前
  assert.deepEqual(ids, ['a', 'c', 'b'])
})

test('别名：中文按拼音排（不是按码点），前提是运行环境里有 zh 的排序数据', () => {
  // 「啊」(U+554A) 的码点比「波」(U+6CE2) 大，但拼音 a < bo。
  // 码点比较会给出 [波, 啊]，拼音比较给出 [啊, 波]。
  const rows = [
    { id: 'g', __group: true, children: [node('bo', { name: '波' }), node('a', { name: '啊' })] },
  ]
  const ids = sortRows(rows, { key: 'name', order: 'ascending' })[0].children.map((n) => n.id)
  const zh = Intl.Collator.supportedLocalesOf(['zh-Hans-CN', 'zh'])
  if (!zh.length) {
    // 精简 ICU：拿不到中文排序数据时退回默认排序 —— 这里只声明"没验到"，不当成失败。
    assert.ok(ids.length === 2)
    return
  }
  assert.deepEqual(ids, ['a', 'bo'], '中文必须按拼音排')
})

test('别名：emoji / [HKBN] 这类前缀不会把顺序弄乱（同前缀之间仍按后续内容排）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('hk-b', { name: '🇭🇰 香港-Sha Tin B3 [HKBN]' }),
        node('hk-a', { name: '🇭🇰 香港-Sha Tin A3 流媒体(x1) | [HKBN] [家宽/住宅]' }),
        node('plain', { name: 'B7(x1)' }),
      ],
    },
  ]
  const ids = sortRows(rows, { key: 'name', order: 'ascending' })[0].children.map((n) => n.id)
  // 关键结论：hash 稳定、同前缀的两条按 A3/B3 的相对顺序排（A3 在前）。
  assert.ok(ids.indexOf('hk-a') < ids.indexOf('hk-b'), `A3 必须排在 B3 前面：${ids.join(',')}`)
  // 并且升序的反向就是降序（不是"两次都长一样"）
  const desc = sortRows(rows, { key: 'name', order: 'descending' })[0].children.map((n) => n.id)
  assert.deepEqual(desc, [...ids].reverse())
})

test('别名：完全相同的名字保持原顺序（稳定排序）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('n1', { name: '同名' }),
        node('n2', { name: '同名' }),
        node('n3', { name: '同名' }),
        node('n4', { name: '同名' }),
        node('n5', { name: '同名' }),
      ],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'name', order: 'ascending' })), [
    ['n1', 'n2', 'n3', 'n4', 'n5'],
  ])
  // 降序同样要保持相对顺序（相等的元素不因为方向而翻转）
  assert.deepEqual(orderOf(sortRows(rows, { key: 'name', order: 'descending' })), [
    ['n1', 'n2', 'n3', 'n4', 'n5'],
  ])
})

test('别名：纯数字名按数值而不是按字符排', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [node('n100', { name: '100' }), node('n9', { name: '9' }), node('n20', { name: '20' })],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'name', order: 'ascending' })), [['n9', 'n20', 'n100']])
})

// ---------------------------------------------------------------------------
// 四、本地端口：数值比较，未分配在**两个方向**都沉底
// ---------------------------------------------------------------------------

test('本地端口：按数值升/降序（不是按字符串：8080 要排在 909 后面）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [node('b', { listenPort: 909 }), node('a', { listenPort: 8080 })],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'listenPort', order: 'ascending' })), [['b', 'a']])
  assert.deepEqual(orderOf(sortRows(rows, { key: 'listenPort', order: 'descending' })), [['a', 'b']])
})

test('本地端口：未分配（portPending / 端口 0）在升序和降序里都排最后', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('p-pending', { portPending: true, listenPort: 0 }),
        node('p-500', { listenPort: 500 }),
        node('p-zero', { listenPort: 0 }),
        node('p-100', { listenPort: 100 }),
      ],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'listenPort', order: 'ascending' })), [
    ['p-100', 'p-500', 'p-pending', 'p-zero'],
  ])
  assert.deepEqual(orderOf(sortRows(rows, { key: 'listenPort', order: 'descending' })), [
    ['p-500', 'p-100', 'p-pending', 'p-zero'],
  ])
})

test('本地端口：portPending 时不看 listenPort（后端可能留着一个旧值）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [node('x', { portPending: true, listenPort: 1 }), node('y', { listenPort: 99999 })],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'listenPort', order: 'ascending' })), [['y', 'x']])
  assert.deepEqual(orderOf(sortRows(rows, { key: 'listenPort', order: 'descending' })), [['y', 'x']])
})

// ---------------------------------------------------------------------------
// 五、延迟 / 速度：用的是"屏幕上显示的那个值"，没测出一律沉底
// ---------------------------------------------------------------------------

test('延迟：显示的是最近一次测试（latencyKind 说哪次在后），排序用的就是它', () => {
  // real 在后：该用 realMs
  assert.equal(latestLatency({ latencyKind: 'real', realMs: 120, latencyMs: 30 }), 120)
  // tcp 在后：该用 latencyMs
  assert.equal(latestLatency({ latencyKind: 'tcp', realMs: 120, latencyMs: 30 }), 30)
  // 缺字段不炸
  assert.equal(latestLatency(null), 0)
  assert.equal(latestLatency({}), 0)

  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('slow', { latencyKind: 'real', realMs: 300, latencyMs: 10 }),
        node('fast', { latencyKind: 'real', realMs: 80, latencyMs: 999 }),
      ],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'latency', order: 'ascending' })), [['fast', 'slow']])
})

test('延迟：没测出 / 测试失败 / 空值在两个方向都沉底', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('none', { latencyKind: 'tcp', latencyMs: 0 }),
        node('mid', { latencyKind: 'tcp', latencyMs: 200 }),
        node('low', { latencyKind: 'tcp', latencyMs: 50 }),
        node('neg', { latencyKind: 'tcp', latencyMs: -1 }),
      ],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'latency', order: 'ascending' })), [
    ['low', 'mid', 'none', 'neg'],
  ])
  assert.deepEqual(orderOf(sortRows(rows, { key: 'latency', order: 'descending' })), [
    ['mid', 'low', 'none', 'neg'],
  ])
})

test('速度：按 speedMbps 排，没测出/失败的沉底（两个方向）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('zero', { speedMbps: 0 }),
        node('fast', { speedMbps: 12.5 }),
        node('slow', { speedMbps: 1.25 }),
      ],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'speed', order: 'ascending' })), [
    ['slow', 'fast', 'zero'],
  ])
  assert.deepEqual(orderOf(sortRows(rows, { key: 'speed', order: 'descending' })), [
    ['fast', 'slow', 'zero'],
  ])
})

test('同值之间保持原有相对顺序（延迟列，稳定排序）', () => {
  const rows = [
    {
      id: 'g',
      __group: true,
      children: [
        node('a', { latencyKind: 'tcp', latencyMs: 100 }),
        node('b', { latencyKind: 'tcp', latencyMs: 100 }),
        node('c', { latencyKind: 'tcp', latencyMs: 100 }),
        node('d', { latencyKind: 'tcp', latencyMs: 100 }),
      ],
    },
  ]
  assert.deepEqual(orderOf(sortRows(rows, { key: 'latency', order: 'ascending' })), [
    ['a', 'b', 'c', 'd'],
  ])
})

// ---------------------------------------------------------------------------
// 六、只在组内排：分组头不动
// ---------------------------------------------------------------------------

test('只有组内节点重排：分组头的顺序、身份、组头信息都不动', () => {
  const rows = tree([
    { id: 'sub-x', nodes: [node('x2', { latencyKind: 'tcp', latencyMs: 300 }), node('x1', { latencyKind: 'tcp', latencyMs: 10 })] },
    { id: 'sub-y', nodes: [node('y2', { latencyKind: 'tcp', latencyMs: 200 }), node('y1', { latencyKind: 'tcp', latencyMs: 20 })] },
  ])
  const out = sortRows(rows, { key: 'latency', order: 'ascending' })

  assert.deepEqual(
    out.map((r) => r.id),
    ['g:sub-x', 'g:sub-y'],
    '分组头的位置不能跟着排序动',
  )
  assert.equal(out[0].__group, true, '组行的身份要保留')
  assert.equal(out[0].group, rows[0].group, '组头需要的 group 对象要原样带着')
  assert.equal(out[1].hiddenCount, 0)
  assert.deepEqual(orderOf(out), [
    ['x1', 'x2'],
    ['y1', 'y2'],
  ])
})

test('折叠的组（children 为空）不受影响', () => {
  const rows = tree([
    { id: 'open', nodes: [node('o2', { listenPort: 200 }), node('o1', { listenPort: 100 })] },
    { id: 'closed', nodes: [] },
  ])
  const out = sortRows(rows, { key: 'listenPort', order: 'ascending' })
  assert.deepEqual(orderOf(out), [['o1', 'o2'], []])
  assert.deepEqual(out.map((r) => r.id), ['g:open', 'g:closed'])
})

test('组行是**新对象**（children 换了顺序，沿用旧对象 Vue 看不到 props 变化）', () => {
  const rows = tree([{ id: 'g1', nodes: [node('b', { listenPort: 2 }), node('a', { listenPort: 1 })] }])
  const out = sortRows(rows, { key: 'listenPort', order: 'ascending' })
  assert.notEqual(out[0], rows[0], '组行必须换一个新对象')
  assert.deepEqual(out[0].children.map((n) => n.id), ['a', 'b'])
  assert.deepEqual(rows[0].children.map((n) => n.id), ['b', 'a'], '原对象不能被改')
})

// ---------------------------------------------------------------------------
// 七、排序绝不碰底层数组 / 关闭排序时原样返回
// ---------------------------------------------------------------------------

test('排序不改底层数组，也不改节点对象（冻结了照样能排）', () => {
  const n1 = Object.freeze(node('n1', { name: 'B' }))
  const n2 = Object.freeze(node('n2', { name: 'A' }))
  const nodes = Object.freeze([n1, n2])
  const row = Object.freeze({
    id: 'g:g',
    __group: true,
    group: Object.freeze({ id: 'g' }),
    children: nodes,
    hiddenCount: 0,
  })
  const rows = Object.freeze([row])

  const out = sortRows(rows, { key: 'name', order: 'ascending' })
  assert.deepEqual(out[0].children, [n2, n1], '排序结果在副本里')
  assert.deepEqual(nodes, [n1, n2], '底层数组的顺序一点没变')
  assert.deepEqual(rows, [row], '顶层数组也没变')
})

test('关闭排序（order 为 null / key 为空）时原样返回，连数组都不复制', () => {
  const rows = tree([{ id: 'g', nodes: [node('b', { listenPort: 2 }), node('a', { listenPort: 1 })] }])
  assert.equal(sortRows(rows, null), rows, '没有排序状态时必须返回同一个引用')
  assert.equal(sortRows(rows, { key: '', order: null }), rows)
  assert.equal(sortRows(rows, { key: 'listenPort', order: null }), rows, '方向是空的也不算排')
})

test('不可排序的列（类型/备注…）不出现在比较器表里，排序等于没做', () => {
  const rows = tree([{ id: 'g', nodes: [node('b', { listenPort: 2 }), node('a', { listenPort: 1 })] }])
  const out = sortRows(rows, { key: 'remark', order: 'ascending' })
  assert.deepEqual(orderOf(out), [['b', 'a']], '不可排的列不该动顺序')
})

// ---------------------------------------------------------------------------
// 七之二、截断必须发生在排序之后
// ---------------------------------------------------------------------------

test('「显示全部 N 个」的截断发生在排序之后：第 201 名也能排到第一', () => {
  // 前十名故意用大端口占住"前面"的位置，真正端口最小（1）的那个排在第 11 位 ——
  // 截断发生在排序**之前**的话，它永远进不了这一屏。
  const nodes = []
  for (let i = 0; i < 11; i++) nodes.push(node(`p${i}`, { listenPort: i === 10 ? 1 : 1000 + i }))
  const rows = tree([{ id: 'g', nodes }])

  const out = sortRows(rows, { key: 'listenPort', order: 'ascending' }, { limit: 5 })
  assert.deepEqual(
    out[0].children.map((n) => n.id),
    ['p10', 'p0', 'p1', 'p2', 'p3'],
    '先排完整列表、再截断到 limit 个',
  )
  assert.equal(out[0].children.length, 5, 'limit 仍然生效')
  assert.equal(out[0].hiddenCount, rows[0].hiddenCount, '组头的"显示全部 N 个"不该变样')
})

test('点过「显示全部」的组不截断（排完是多少就是多少）', () => {
  const nodes = []
  for (let i = 0; i < 11; i++) nodes.push(node(`p${i}`, { listenPort: i === 10 ? 1 : 1000 + i }))
  const rows = tree([{ id: 'g', nodes }])
  const out = sortRows(rows, { key: 'listenPort', order: 'ascending' }, {
    limit: 5,
    showAllKeys: ['g'],
  })
  assert.equal(out[0].children.length, 11, '显示全部的组不该被 limit 砍')
  assert.equal(out[0].children[0].id, 'p10')
})

test('折叠的组不会被排序塞回节点（否则收起的组会自己张开）', () => {
  const rows = tree([{ id: 'g', nodes: [node('b', { listenPort: 2 }), node('a', { listenPort: 1 })] }])
  rows[0].children = [] // 折叠态：行里没有子行，但组对象上仍有全部节点
  const out = sortRows(rows, { key: 'listenPort', order: 'ascending' }, { limit: 1 })
  assert.deepEqual(out[0].children, [], '折叠的组必须原样放过')
  assert.equal(out[0], rows[0], '这一行连对象都不该换')
})

test('第三次点击（状态清空）等价于"从未排过"：拿到的是原样那一份', () => {
  const rows = tree([
    { id: 'g', nodes: [node('c', { listenPort: 3 }), node('a', { listenPort: 1 }), node('b', { listenPort: 2 })] },
  ])
  const before = orderOf(rows)
  let s = { key: '', order: null }
  s = nextSortState(s, 'listenPort') // 升
  assert.deepEqual(orderOf(sortRows(rows, activeSort(s))), [['a', 'b', 'c']])
  s = nextSortState(s, 'listenPort') // 降
  assert.deepEqual(orderOf(sortRows(rows, activeSort(s))), [['c', 'b', 'a']])
  s = nextSortState(s, 'listenPort') // 关
  assert.equal(activeSort(s), null)
  assert.equal(sortRows(rows, activeSort(s)), rows)
  assert.deepEqual(orderOf(rows), before, '底层顺序从头到尾没被动过')
})

// ---------------------------------------------------------------------------
// 八、契约：组件真的接上了这套东西（没有 DOM，只能钉文本）
// ---------------------------------------------------------------------------

test('NodeTable.vue：数据源是组内重排后的行，且排序状态只放在组件里', () => {
  const vue = src('../src/components/NodeTable.vue')
  assert.match(vue, /:data="rows"/, '表格数据必须走重排后的 rows')
  assert.doesNotMatch(vue, /:data="store\.tableRows"/, '不能直接绑 store 那棵树')
  assert.match(
    vue,
    /import\s*\{[^}]*sortRows[^}]*\}\s*from\s*'\.\.\/nodesort'/,
    '重排必须走可单测的纯函数',
  )
  assert.match(vue, /@sort-change="handleSortChange"/, '没接 sort-change')
  assert.match(vue, /:default-sort="defaultSort"/, '箭头状态没接到 default-sort')
  // sortable 必须是 custom：交给库排它就会把分组头一起排掉
  assert.match(vue, /:sortable="SORTABLE_KEYS\.includes\(c\.key\) \? 'custom' : false"/)
  // 排序状态不能写进 store
  assert.doesNotMatch(vue, /store\.(nodes|tableRows)\s*=/, '不许改 store 的底层顺序')
  // 不排序时必须原样交回 store 那一份（还原是无条件的）
  assert.match(vue, /:\s*store\.tableRows\b/, '没有排序时要直接交回 store 的行')
  // 截断必须发生在排序之后：组件要把 GROUP_LIMIT 与"点过显示全部的组"交给重排
  assert.match(vue, /limit:\s*GROUP_LIMIT/, '组内截断上限没交给 sortRows')
  assert.match(vue, /showAllKeys:\s*store\.groupShowAll/, '「显示全部」的组没交给 sortRows')
})

test('NodeTable.vue：拖完列顺序之后那一下排序必须被吞掉', () => {
  const vue = src('../src/components/NodeTable.vue')
  // 守卫在收拖动时置位、在 sort-change 开头就返回
  assert.match(
    vue,
    /colDrag\.settledDrag = colDrag\.active/,
    '收拖动时必须先判"这次是拖动"再清零',
  )
  assert.match(
    vue,
    /function handleSortChange\(\{ prop, order \}\) \{\s*if \(colDrag\.settledDrag\) return/,
    'sort-change 开头必须吞掉刚拖过的那一下',
  )
  // 清除守卫必须是一条**没有条件**的按下路径：塞进 onHeaderPointerDown 的话，
  // 它那三条提前 return 会让守卫有机会漏清（拖完一次再去点固定列就点不动了）。
  const press = vue.match(/function onHeaderPress\(\)\s*\{([^}]*)\}/)
  assert.ok(press, '缺少"新手势开始清守卫"的 onHeaderPress')
  assert.match(press[1], /colDrag\.settledDrag = false/)
  assert.doesNotMatch(press[1], /\bif\b|return/, '清守卫不许带条件（带条件就会漏清）')
  assert.match(
    vue,
    /addEventListener\('pointerdown', onHeaderPress\)/,
    'onHeaderPress 没有挂到容器上',
  )
  assert.match(
    vue,
    /removeEventListener\('pointerdown', onHeaderPress\)/,
    'onHeaderPress 卸载时没摘掉',
  )
})

test('NodeCell.vue：延迟列显示的那个值与排序共用一份实现', () => {
  const cell = src('../src/components/NodeCell.vue')
  assert.match(cell, /import \{ latestLatency \} from '\.\.\/nodesort'/)
  assert.doesNotMatch(
    cell,
    /function latestLatency\(/,
    '延迟取值不能在组件里再实现一遍（两处迟早会对不上）',
  )
})
