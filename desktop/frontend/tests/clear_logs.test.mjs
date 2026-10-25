/**
 * 「清空日志」的验证脚本（node --test）。
 *
 * 【要盯住的那条因果链】用户在日志面板点「清空」，界面必须真的空，
 * **并且下一次轮询不能把旧行拉回来**。
 *
 * 这里跑的是**真实的 store.js**（不是复制一份逻辑来测）：只把 `./api` 和
 * `@wailsio/runtime` 换成替身（见 tests/loader.mjs），所以下面验到的
 * "先 await 后端、再清前端数组"就是生产代码里的那一份顺序。
 *
 * 为什么顺序值得单独立一个用例：反过来的写法（先清数组再 await）看起来也能让
 * 界面立刻变空，但用户点了清空、后端还在清的那一瞬间，**上一次已经发出去的
 * GetLogs 会带着旧行回来并写进 store** —— 界面又满了。这个竞态在真机上表现为
 * "偶尔点了清空没反应"，靠手点很难稳定复现，这里用可控的假 api 把它钉死。
 *
 * 【怎么控制假 api】测试**不能**去改 `api.getLogs` 本身：`import` 出来的东西
 * 是只读绑定，改了也不会传给 store（写出一个静默失效的用例，比不写更糟）。
 * 假 api 为此留了两个显式开关：`getLogsImpl` / `clearLogsImpl`，并且
 * `getLogs` 每次都调 `mockApi.getLogsImpl()` —— 不是缓存的旧值。
 *
 * 【为什么用 module.register + file:// 动态导入】store.js 是给浏览器写的
 * （`./api` 无扩展名、`@wailsio/runtime` 导入即碰 window），Node 直接 import
 * 会在解析阶段就失败。导入必须写成**文件 URL**：loader 的替身分支按解析后的
 * 绝对路径匹配，换成裸说明符就绕过了钩子。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { register } from 'node:module'
import { spawnSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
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

/** 可控的假后端（装饰版 wails 替身 + 假 api）。 */
const { mockApi, resetMockApi } = await import(url('./fixtures/api.mjs'))
const { useStore } = await import(url('../src/store.js'))
const { resetLogScroll, scrollLogsToBottom } = await import(url('../src/logscroll.js'))

const OLD_LINES = ['旧行 1', '旧行 2', '旧行 3']

function freshStore() {
  setActivePinia(createPinia())
  return useStore()
}

/** 一个可以手动决定何时兑现的 Promise。 */
function deferred() {
  let resolve
  const promise = new Promise((r) => {
    resolve = r
  })
  return { promise, resolve }
}

const tick = () => new Promise((r) => setTimeout(r, 0))

test.beforeEach(() => {
  resetMockApi()
})

// ---------------------------------------------------------------------------
// 二、clearLogs 的顺序与收尾
// ---------------------------------------------------------------------------

test('清空：等后端清完（ClearLogs 已返回）才清前端数组', async () => {
  const store = freshStore()
  store.logs = [...OLD_LINES]
  // 后端这次清得很慢，用来观察"清的过程中界面是什么样"
  const gate = deferred()
  mockApi.clearLogsImpl = () => gate.promise

  const p = store.clearLogs()
  await tick()
  assert.deepEqual(mockApi.calls, ['ClearLogs'], '第一件事就是请后端清环')
  assert.deepEqual(store.logs, OLD_LINES, '后端还没清完，界面先别动')

  gate.resolve()
  await p
  assert.deepEqual(store.logs, [], '后端清完 → 前端数组清空')
})

test('清空：清空前发出、还在路上的那次 GetLogs 不会把旧行写回来', async () => {
  const store = freshStore()
  store.logs = [...OLD_LINES]

  // 模拟"轮询正好在清空之前发出"：这次请求拿到的是清之前的旧行，
  // 但要等一会儿才回来。
  const inFlight = deferred()
  mockApi.getLogsImpl = () => inFlight.promise
  const poll = store.refreshLogs()

  // 用户此刻点了清空；后端环立刻清完
  await store.clearLogs()
  assert.deepEqual(store.logs, [])

  // 那个"过期"的请求这才回来，带着清之前的旧行
  inFlight.resolve([...OLD_LINES])
  await poll

  assert.deepEqual(
    store.logs,
    [],
    '过期的响应会把旧行放回来吗？clearLogs 先 await 后端、后清数组，' +
      '最后一笔写入永远是这里的空数组，所以不会',
  )
})

test('清空：之后的轮询拿到的是空（后端环已清），不靠前端"记住"', async () => {
  const store = freshStore()
  store.logs = [...OLD_LINES]

  await store.clearLogs()
  assert.deepEqual(store.logs, [])

  // 界面的定时拉取（LogDrawer 每 2s 一次、面板展开时一次）走的就是这条
  mockApi.getLogsImpl = () => Promise.resolve([])
  await store.refreshLogs()
  assert.deepEqual(store.logs, [], '下一次轮询必须是空的')
})

test('清空：拉取是整体替换而不是追加（不存在"旧行和新行合并"）', async () => {
  const store = freshStore()
  mockApi.getLogsImpl = () => Promise.resolve(['旧行'])
  await store.refreshLogs()
  assert.deepEqual(store.logs, ['旧行'], '先确认拉取本身是通的')

  await store.clearLogs()
  assert.deepEqual(store.logs, [])

  // 清空之后后端又来了新行：只该看到新的，不该混着旧的
  mockApi.getLogsImpl = () => Promise.resolve(['新行'])
  await store.refreshLogs()
  assert.deepEqual(store.logs, ['新行'])

  mockApi.getLogsImpl = () => Promise.resolve([])
  await store.refreshLogs()
  assert.deepEqual(store.logs, [], '替换语义：新数据是空的就真的空，没有残留')
})

test('清空：后端这一步失败也要把界面清掉（不能点了没反应）', async () => {
  const store = freshStore()
  store.logs = [...OLD_LINES]
  mockApi.clearLogsImpl = () => Promise.reject(new Error('旧版后端没有这个方法'))

  await store.clearLogs()
  assert.deepEqual(store.logs, [], '清不干净也比"点了毫无反应"强')
})

test('清空：脏标记一起收掉，刚清完不会立刻又拉一次', async () => {
  const store = freshStore()
  store._logDirty = true
  await store.clearLogs()
  assert.equal(store._logDirty, false)
})

// ---------------------------------------------------------------------------
// 三、清空后自动滚动还能不能跟到底
// ---------------------------------------------------------------------------

/**
 * 假滚动容器：只需要 scrollTop / scrollHeight / clientHeight（与 logscroll 的接口一致）。
 *
 * `lastKnownTop` 是 logscroll 内部按元素记的"我们上次停在哪"，所以这里必须
 * 用**同一条容器对象**走完"用户往上翻 → 清空 → 新日志到达"。
 */
function makeEl({ contentHeight, clientHeight = 200 }) {
  let top = 0
  const el = { clientHeight, contentHeight }
  Object.defineProperty(el, 'scrollHeight', {
    get: () => el.contentHeight,
    configurable: true,
  })
  Object.defineProperty(el, 'scrollTop', {
    get: () => top,
    set: (v) => {
      const max = Math.max(0, el.scrollHeight - el.clientHeight)
      top = Math.min(Math.max(0, v), max)
    },
    configurable: true,
  })
  return el
}

test('清空：resetLogScroll 之后新日志能重新跟到底（台账不复位就会"清空后不跟随"）', async () => {
  const el = makeEl({ contentHeight: 5000 })
  // 用户先在底部（这一步会在 logscroll 里记下"我们停在 4800"）
  el.scrollTop = el.scrollHeight
  await scrollLogsToBottom(
    () => el,
    () => true,
  )
  assert.equal(el.scrollTop, 4800)

  // 用户往上翻 → 记为"他自己动的"
  el.scrollTop = 0
  await scrollLogsToBottom(
    () => el,
    () => true,
  )
  assert.equal(el.scrollTop, 0, '用户的位置必须保留')

  // 现在点清空：内容没了、位置归零、台账也复位
  el.contentHeight = 0
  resetLogScroll(el)
  assert.equal(el.scrollTop, 0)

  // 新日志到达：必须继续跟到底，而不是判成"用户翻上去了"就不跟
  el.contentHeight = 800
  await scrollLogsToBottom(
    () => el,
    () => true,
  )
  assert.equal(el.scrollTop, 600, '清空是"从零开始"，之后要照旧跟随')
})

test('清空：resetLogScroll 对 null 容器是安全的（面板没打开时日志框是 null）', () => {
  assert.doesNotThrow(() => resetLogScroll(null))
  assert.doesNotThrow(() => resetLogScroll(undefined))
})

// ---------------------------------------------------------------------------
// 四、api.js 的绑定名（与 Go 侧冻结的接口逐字对齐）
// ---------------------------------------------------------------------------

test('api.clearLogs 打到的是冻结的那个后端方法名，且不接受参数', async () => {
  // 【怎么才能验到真东西】api.js 里那行是 `call('ClearLogs')`，call() 再拼成
  // `main.API.<名字>`。而本文件为了 store 用例已经把 src/api.js 换成了假 api
  // （一个 loader 配置只能有一套替换规则），所以这一条**另起一个干净进程**：
  // 那里只替换 @wailsio/runtime、src/api.js 是真的（见 tests/probe/api_binding.mjs）。
  // 名字写错、或给它加参数，子进程的输出就对不上，这一条立刻红。
  const loaderUrl = `${new URL('./loader.mjs', import.meta.url).href}?stub=wails-recorder.mjs`
  const probe = new URL('./probe/api_binding.mjs', import.meta.url)
  const out = spawnSync(process.execPath, [fileURLToPath(probe), loaderUrl, 'clearLogs'], {
    encoding: 'utf8',
  })
  const line = out.stdout.trim().split('\n').pop() || ''
  const report = JSON.parse(line || '{}')
  assert.deepEqual(
    report.callNames,
    ['main.API.ClearLogs'],
    `名字必须与 Go 侧冻结的接口逐字一致（子进程输出：${out.stdout.trim()} ${out.stderr.trim()}）`,
  )
})
