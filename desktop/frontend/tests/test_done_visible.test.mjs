/**
 * 「测完一个节点就更新一行」的验证脚本（node --test）。
 *
 * 【要盯住的那条因果链】多选/全选测试时，每测完一个节点，**那一行**当场就该
 * 显示出结果，而不是等整批测完。
 *
 * 后端这一半早就做到了：internal/app/test.go 的 updateTest 每写回一个节点就广播
 * 一条 testDone（文本是 "<节点 id>\0<测试种类>"）。界面这一半原来把那个 id 丢掉了
 * —— testingIds 在 runTest 里是**整批**写进去的，批次不结束它就一直不变，于是
 * 每个"这一行正在测试中"的单元格都显示转圈，**把后端已经写回的数值挡住了**：
 * 使用者看到的就是"要等全部测完页面才更新"。
 *
 * 这里跑的是**真实的 store.js**（不是复制一份逻辑来测）：只把 `./api` 与
 * `@wailsio/runtime` 换成替身（见 tests/loader.mjs），替身再留两个开关
 * （mockApi.handlers / mockApi.nodes），让测试能像真后端那样"推一条事件"。
 * 于是下面验到的就是生产代码里那份 onTestDone 与 isRowTesting。
 *
 * 【为什么连"去抖"也一起验】store.js 对每秒一次的事件有 700ms 去抖合并，
 * 而逐条结果必须绕开它 —— 否则"测完一个更新一个"会退化成一秒一批。这两条
 * 判据相反，很容易在重构里被顺手改成一样，所以各钉一条。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { register } from 'node:module'
import { createPinia, setActivePinia } from 'pinia'

// ---------------------------------------------------------------------------
// 一、把 Node 接到"能 import 真实 src/store.js"的状态
// ---------------------------------------------------------------------------

// store.js 的状态初始化会读 localStorage；Node 里没有，给一个内存版。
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

const fixtures = new URL('./fixtures/', import.meta.url).href
register('./loader.mjs', { parentURL: import.meta.url, data: { fixtures } })

const url = (rel) => new URL(rel, import.meta.url).href

const { mockApi, resetMockApi } = await import(url('./fixtures/api.mjs'))
const { useStore } = await import(url('../src/store.js'))

function freshStore() {
  setActivePinia(createPinia())
  const store = useStore()
  // App.vue 在 onMounted 里做的就是这一句：把后端事件接上。
  store.bindEvents()
  return store
}

/** 表格里一行的最小形状（NodeCell 读的就是这几个字段）。 */
function row(id, latencyMs = 0) {
  return {
    id,
    name: id,
    latencyMs,
    latencyKind: latencyMs ? 'tcp' : '',
    realMs: 0,
    latencyFailed: false,
    speedMbps: 0,
    speedFailed: false,
    exitIp: '',
  }
}

const tick = () => new Promise((r) => setTimeout(r, 0))

/**
 * 等到条件成立（最多等 timeout 毫秒）。
 *
 * 刷新是异步的（一次 await 之后还有 await），所以用例里不能靠"睡一觉"碰运气 ——
 * 睡短了会偶发红、睡长了整条用例白等。
 */
async function waitFor(cond, timeout = 2000) {
  const deadline = Date.now() + timeout
  for (;;) {
    if (cond()) return
    if (Date.now() > deadline) throw new Error('等待条件成立超时')
    await tick()
  }
}

/** 模拟 actions.runTest 起测时写进 store 的那三项（整批 id 一次性进去）。 */
function startBatch(store, kind, ids) {
  store.testing = true
  store.testKind = kind
  store.testingIds = [...ids]
  mockApi.testing = true
}

/**
 * 起测之后界面会立刻拉一次（init/refresh 那条路）。
 *
 * 这里显式 await 它，而不是靠"等一会儿"：用例要验的是**事件到达之后**那一行
 * 什么时候可见，起点的时序不该带上运气。
 */
async function startAndPull(store, kind, ids, nodes) {
  startBatch(store, kind, ids)
  mockApi.nodes = nodes
  await store.refresh()
}

test.beforeEach(() => resetMockApi())

// ---------------------------------------------------------------------------
// 二、逐条可见
// ---------------------------------------------------------------------------

test('多选：第一个节点测完，那一行当场就能显示数值（不必等整批测完）', async () => {
  const store = freshStore()
  await startAndPull(store, 'tcp', ['a', 'b', 'c'], [row('a'), row('b'), row('c')])
  assert.equal(store.nodes.length, 3, '起测后应当已经拉到整批节点')

  // 后端第一个节点出结果：updateTest 先写回节点配置，紧接着广播 testDone。
  mockApi.nodes = [row('a', 23), row('b'), row('c')]
  mockApi.handlers.testDone('a\u0000tcp')
  await waitFor(() => store.nodes.find((n) => n.id === 'a')?.latencyMs === 23)

  assert.equal(
    store.isRowTesting('a', 'tcp'),
    false,
    '测完的那一行必须当场不再算"测试中"：单元格是按它决定"转圈还是显示数值"的，' +
      '不清掉的话后端写回的数值被转圈挡住，看起来就是"要等全部测完"',
  )
  assert.equal(store.isRowTesting('b', 'tcp'), true, '还没轮到的行照旧显示"测试中"')
  assert.equal(store.testing, true, '整批仍在跑 —— 这才是有效的对照：行更新了，批次没结束')
  // 顺带钉住"值真的进来了"，而不只是"转圈没了"
  assert.equal(store.nodes.find((n) => n.id === 'a').latencyMs, 23)
})

test('多选：测速列同理（速度结果到达即那一行可见）', async () => {
  const store = freshStore()
  await startAndPull(store, 'speed', ['a', 'b'], [row('a'), row('b')])

  mockApi.nodes = [{ ...row('a'), speedMbps: 12.5 }, row('b')]
  mockApi.handlers.testDone('a\u0000speed')
  await waitFor(() => store.nodes.find((n) => n.id === 'a')?.speedMbps === 12.5)

  assert.equal(store.isRowTesting('a', 'speed'), false, '测速完的那一行不再转圈')
  assert.equal(store.isRowTesting('b', 'speed'), true, '另一个还在测')
  assert.equal(store.isRowTesting('a', 'tcp'), false, '测试种类对不上就不该转圈（列之间互不干扰）')
})

test('批次结束（或被"停止"）后，没收到逐条事件的行也不会一直转圈', async () => {
  const store = freshStore()
  await startAndPull(store, 'tcp', ['a', 'b'], [row('a', 11), row('b')])

  // a 出了结果，b 没有（例如用户这时点了"停止"，b 的结论按审查 #14 是不写的）
  mockApi.handlers.testDone('a\u0000tcp')
  await waitFor(() => !store.isRowTesting('a', 'tcp'))
  assert.equal(store.isRowTesting('b', 'tcp'), true)

  // 整批结束：后端 Testing() 变 false，随 nodes 事件（去抖 700ms）刷新回来
  mockApi.testing = false
  mockApi.handlers.nodes('')
  await waitFor(() => store.testing === false, 3000)
  assert.equal(store.isRowTesting('b', 'tcp'), false, '整批都不在跑了，任何行都不该继续转圈')
})

// ---------------------------------------------------------------------------
// 三、逐条事件绕开去抖
// ---------------------------------------------------------------------------

test('去抖仍留给每秒一次的事件，但逐条结果立刻刷新（可见延迟与整批时长无关）', async () => {
  const store = freshStore()
  await startAndPull(store, 'tcp', ['a'], [row('a', 7)])

  const before = mockApi.getNodesCount
  // nodes / stats 这类高频事件：700ms 合并，立刻（一轮 tick 内）不该发出请求
  mockApi.handlers.nodes('')
  await tick()
  await tick()
  assert.equal(mockApi.getNodesCount, before, 'nodes 事件仍按 700ms 去抖（每秒一次的统计靠它扛）')

  // 逐条结果：不等去抖，当场刷新 —— 否则"测完一个更新一个"退化成一秒一批。
  // 【为什么卡在 300ms】700ms 去抖一旦套在逐条结果上，可见延迟就变成"一秒一批"。
  // 300ms 这个上界远小于它、又远大于一次本地拉取的往返，既钉死"没走去抖"，
  // 也不会因为机器忙而假红。
  mockApi.nodes = [row('a', 9)]
  const t0 = Date.now()
  mockApi.handlers.testDone('a\u0000tcp')
  await waitFor(() => store.nodes.find((n) => n.id === 'a')?.latencyMs === 9)
  const visibleMs = Date.now() - t0
  assert.ok(
    mockApi.getNodesCount > before,
    '逐条结果必须触发刷新（那一行的新值就是这次刷新拉回来的）',
  )
  assert.ok(visibleMs < 300, `逐条结果的可见延迟应当远小于批次时长（实测 ${visibleMs}ms）`)

  // 收尾：等那次去抖的定时器落地，免得它飘到下一条用例里去
  await waitFor(() => store._pending == null, 3000)
  assert.equal(store.isRowTesting('a', 'tcp'), false)
})
