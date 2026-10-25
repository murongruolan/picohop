/**
 * logscroll.js 的验证脚本（node --test）。
 *
 * 【为什么在没有真浏览器的情况下也值得写】要验的东西有两块，都不需要真浏览器：
 *
 *   1. **时机**：滚动必须发生在"DOM 更新之后、容器已经量出高度"的那一刻。
 *      这一块用一个只有 scrollTop / scrollHeight / clientHeight 的假元素就能验 ——
 *      关键是让它在**布局之前**量不出高度（scrollHeight 为 0）。
 *      原来那个实现正是栽在这里：它在 nextTick 里读一次 scrollHeight，读到 0
 *      就设 scrollTop = 0（等于没滚），"开着自动滚动进来却看到最上面那几条"
 *      就是这么来的。第一个用例把这条因果链完整走了一遍。
 *
 *   2. **语义**：开关关掉时不许滚；用户手动往上翻时不许把他拽回底部；
 *      容器还没量出来时要重试而不是放弃；挂载那一刻就要到底（而不是等行数变化）。
 *
 * 【为什么用 @vue/runtime-core 的 createRenderer】第 2 组用例要验的是
 * "组件挂载"这个时机（onMounted / onBeforeUnmount / flush: 'post'）。
 * 直接裸调 composable 拿不到组件实例，两个生命周期钩子会告警；
 * 而 createRenderer 支持传入自定义的节点操作 —— 于是可以给一个几十行的假节点
 * 就把组件真的挂起来，时机与真实组件**完全一致**，不依赖浏览器、也不依赖 jsdom。
 *
 * 跑法：cd desktop/frontend && npm test
 * （scripts/check.ps1 的门禁里没有这一步：它只要求前端能构建。）
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { nextTick, ref } from 'vue'
import { createRenderer, defineComponent, h } from '@vue/runtime-core'
import { scrollLogsToBottom, useLogAutoScroll } from '../src/logscroll.js'

const settle = (ms = 60) => new Promise((r) => setTimeout(r, ms))

// ---------------------------------------------------------------------------
// 一、假的滚动容器
// ---------------------------------------------------------------------------

/**
 * 造一个假日志容器。
 *
 * @param {number} contentHeight 内容高度（= 布局完成后的 scrollHeight）
 * @param {number} clientHeight  视口高度
 *
 * 【"布局之前没有高度"必须建模出来】真实 DOM 里，容器被布局之前
 * scrollHeight 是 0；不把这一点表达出来，就没法复现/验证"读早了"这个 bug。
 */
function makeEl(contentHeight, clientHeight) {
  let top = 0
  const el = {
    clientHeight,
    contentHeight,
    measured: false,
    /** 模拟"布局完成"：从这一刻起 scrollHeight 才有值。 */
    layout() {
      el.measured = true
    },
  }
  Object.defineProperty(el, 'scrollHeight', {
    get: () => (el.measured ? el.contentHeight : 0),
    configurable: true,
  })
  // 浏览器里给 scrollTop 赋超界值会被夹到 [0, scrollHeight - clientHeight]。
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

/**
 * 复现"修复前"的写法，用来证明这个 bug 是真的、而修复确实掐住了它。
 *
 * 它就是被删掉的那段：`await nextTick(); el.scrollTop = el.scrollHeight`。
 */
async function legacyScrollOnce(el) {
  await nextTick()
  el.scrollTop = el.scrollHeight
  return el.scrollTop
}

test('修复前：DOM 更新后容器还没量出高度，滚了等于没滚（bug 现场）', async () => {
  const el = makeEl(800, 200)
  // 旧写法在 nextTick 里读 scrollHeight —— 布局还没完成，读到的是 0。
  await legacyScrollOnce(el)
  assert.equal(el.scrollTop, 0, '复现失败：这个用例的前提就是"读早了"')

  // 布局随后完成，但旧写法已经跑完、没有任何重试，于是停在最上面。
  el.layout()
  assert.equal(el.scrollTop, 0, '旧写法不会自己回来补一次')

  // 只有用户手动滚这一下才能看到最新一行 —— 这就是被反馈的现象。
  el.scrollTop = el.scrollHeight
  assert.equal(el.scrollTop, 600)
})

// ---------------------------------------------------------------------------
// 二、纯函数：直接调 scrollLogsToBottom
// ---------------------------------------------------------------------------

test('修复后：容器晚一步才量出高度，也会重试到位', async () => {
  const el = makeEl(0, 200)
  const p = scrollLogsToBottom(
    () => el,
    () => true,
  )
  // 真实节奏：调用发生在 DOM 更新前（量不出高度），布局稍后才完成。
  setTimeout(() => {
    el.contentHeight = 800
    el.layout()
  }, 30)
  await p
  assert.equal(el.scrollTop, 600, '必须停在最新一行（scrollHeight - clientHeight）')
})

test('容器还不存在（ref 是 null）时不抛异常，等它出现再滚', async () => {
  const el = makeEl(800, 200)
  let current = null
  const p = scrollLogsToBottom(
    () => current,
    () => true,
  )
  setTimeout(() => {
    el.layout()
    current = el
  }, 30)
  await p
  assert.equal(el.scrollTop, 600)
})

test('开关关掉时一次都不滚', async () => {
  const el = makeEl(800, 200)
  el.layout()
  await scrollLogsToBottom(
    () => el,
    () => false,
  )
  assert.equal(el.scrollTop, 0)
})

test('底部被用户占住之后：不再往下拉（重试期间翻上去也不会被拽回）', async () => {
  const el = makeEl(5000, 200)
  el.layout()
  // 先在底部（等价于"挂载时滚到底"那一下）：这一步会记下"我们停在哪"。
  el.scrollTop = el.scrollHeight
  await scrollLogsToBottom(
    () => el,
    () => true,
  )
  assert.equal(el.scrollTop, 4800)

  // 用户往上翻。**关键**：这一串重试会跨几百毫秒，所以真实场景里
  // "用户翻上去"与"下一条日志到达"之间必然隔着若干次重试 —— 那些重试
  // 必须认账，不能因为"没到底"就再把他拽回去。
  el.scrollTop = 0
  await scrollLogsToBottom(
    () => el,
    () => true,
  )
  assert.equal(el.scrollTop, 0, '用户的位置必须原样保留')
})

test('已经在底部时不重复写 scrollTop', async () => {
  const el = makeEl(800, 200)
  el.layout()
  el.scrollTop = 600 // 正好在底部
  let writes = 0
  Object.defineProperty(el, 'scrollTop', {
    get: () => 600,
    set: () => {
      writes++
    },
    configurable: true,
  })
  await scrollLogsToBottom(
    () => el,
    () => true,
  )
  assert.equal(writes, 0)
})

test('容器还没量出来（scrollHeight 为 0）时不硬滚', async () => {
  const el = makeEl(800, 200)
  let writes = 0
  Object.defineProperty(el, 'scrollTop', {
    get: () => 0,
    set: () => {
      writes++
    },
    configurable: true,
  })
  await scrollLogsToBottom(
    () => el,
    () => true,
  )
  assert.equal(writes, 0, '没量出高度就写 scrollTop 只会把位置弄乱')
})

// ---------------------------------------------------------------------------
// 三、组件级：真的把组件挂起来，验"挂载即到底"等时机
// ---------------------------------------------------------------------------

/**
 * 造一个最小渲染器：节点操作全部落到普通对象上。
 *
 * 只需要"能建出一个 div、能挂到容器上、能卸载"这三件事，
 * 因为 logscroll 只碰元素的 scrollTop / scrollHeight / clientHeight。
 */
function makeRenderer() {
  let uid = 0
  function node(tag) {
    return {
      id: ++uid,
      tag,
      children: [],
      parent: null,
      props: {},
      text: undefined,
    }
  }
  const ops = {
    createElement: (tag) => node(tag),
    createText: (text) => ({ ...node('#text'), text }),
    createComment: (text) => ({ ...node('#comment'), text }),
    setText: (n, text) => {
      n.text = text
    },
    setElementText: (n, text) => {
      n.text = text
    },
    insert: (child, parent, anchor) => {
      child.parent = parent
      const i = anchor ? parent.children.indexOf(anchor) : -1
      if (i >= 0) parent.children.splice(i, 0, child)
      else parent.children.push(child)
    },
    remove: (child) => {
      const p = child.parent
      if (p) {
        const i = p.children.indexOf(child)
        if (i >= 0) p.children.splice(i, 1)
      }
      child.parent = null
    },
    parentNode: (n) => n.parent,
    nextSibling: (n) => {
      const p = n.parent
      if (!p) return null
      const i = p.children.indexOf(n)
      return i >= 0 ? p.children[i + 1] || null : null
    },
    querySelector: () => null,
    setScopeId: () => {},
    cloneNode: (n) => ({ ...n, children: [...n.children], props: { ...n.props } }),
    insertStaticContent: () => [node('div'), node('div')],
  }
  return createRenderer(ops, { patchProp: () => {} })
}

const fakeRenderer = makeRenderer()

/**
 * 造一个"日志页"：
 *
 *   - 落下的是一个空 div（= 日志容器），挂载后通过 ref 取到；
 *   - contentRef 模拟"日志行数"：它一变，容器高度就跟着变；
 *   - triggers 就是传给 useLogAutoScroll 的触发条件。
 *
 * @returns {{logBox: object, root: object, mount: Function}}
 */
function makeLogBox({ contentRef, clientHeight = 200, initiallyMeasured = false }) {
  let top = 0
  const logBox = {
    clientHeight,
    measured: initiallyMeasured,
  }
  Object.defineProperty(logBox, 'scrollHeight', {
    get: () => (logBox.measured ? contentRef.value : 0),
    configurable: true,
  })
  // 与浏览器一致：赋值会被夹到 [0, scrollHeight - clientHeight]。
  // 注意必须存在一个真实的 `top` 变量（不能 get 自己）—— 否则就是无限递归。
  Object.defineProperty(logBox, 'scrollTop', {
    get: () => top,
    set: (v) => {
      const max = Math.max(0, logBox.scrollHeight - logBox.clientHeight)
      top = Math.min(Math.max(0, v), max)
    },
    configurable: true,
  })

  const elRef = ref(null)
  let root = null
  /**
   * @param {Array<() => any>} triggers 传给 useLogAutoScroll 的触发条件
   * @param {() => boolean} isEnabled  自动滚动开关
   * @param {() => object|null} [getEl] 取容器；默认取挂载时落下的那个，
   *        需要模拟"视图没切过来时 ref 是 null"的用例可以自己给一个。
   */
  const mount = (triggers, isEnabled, getEl) => {
    const Comp = defineComponent({
      setup() {
        useLogAutoScroll(
          getEl || (() => elRef.value),
          isEnabled,
          triggers,
        )
        // 用 render 函数而不是模板：少一个编译器依赖，挂载路径也更短。
        return () => h('div')
      },
      mounted() {
        // 真实的 ref="logBox" 就是在这一步被赋值的。
        elRef.value = logBox
      },
    })
    root = fakeRenderer.createApp(Comp)
    root.mount(node0())
    return root
  }
  return { logBox, mount }
}

/** 挂载用的根容器（渲染器要求能 insert）。 */
function node0() {
  return {
    tag: 'root',
    children: [],
    parent: null,
    props: {},
    text: undefined,
  }
}

test('挂载那一刻就有历史日志 → 直接停在最新一行（行数一次都没变）', async () => {
  const content = ref(2000)
  const { logBox, mount } = makeLogBox({ contentRef: content })
  const root = mount([() => content.value], () => true)
  // 挂载刚开始：容器还没被布局。
  assert.equal(logBox.scrollTop, 0)
  logBox.measured = true
  await settle()
  assert.equal(logBox.scrollTop, 1800, '挂载就该到底：2000 - 200 = 1800')
  root.unmount()
})

test('之后每次追加日志都继续跟随到底', async () => {
  const content = ref(2000)
  const { logBox, mount } = makeLogBox({ contentRef: content })
  const root = mount([() => content.value], () => true)
  logBox.measured = true
  await settle()
  assert.equal(logBox.scrollTop, 1800)

  content.value = 3000
  await settle()
  assert.equal(logBox.scrollTop, 2800, '新日志继续跟随：3000 - 200 = 2800')

  content.value = 4000
  await settle()
  assert.equal(logBox.scrollTop, 3800)
  root.unmount()
})

test('挂载即到底之后用户往上翻 → 再来新日志也不把他拽回去', async () => {
  const content = ref(2000)
  const { logBox, mount } = makeLogBox({ contentRef: content })
  const root = mount([() => content.value], () => true)
  logBox.measured = true
  await settle()
  assert.equal(logBox.scrollTop, 1800)

  // 用户往上翻，并**让重试循环看见这件事**：这一串重试会跨好几百毫秒，
  // 所以真实场景里"用户翻上去"与"下一条日志到达"之间必然隔着若干次重试。
  logBox.scrollTop = 200
  await settle(150)

  content.value = 3000 // 新日志到达
  await settle()
  assert.equal(logBox.scrollTop, 200, '用户的位置必须原样保留')
  root.unmount()
})

test('开关关掉：挂载不滚，新日志来了也不滚', async () => {
  const content = ref(2000)
  const enabled = ref(false)
  const { logBox, mount } = makeLogBox({ contentRef: content })
  const root = mount([() => content.value], () => enabled.value)
  logBox.measured = true
  await settle()
  assert.equal(logBox.scrollTop, 0, '开关关着不许动滚动位置')

  content.value = 3000
  await settle()
  assert.equal(logBox.scrollTop, 0)
  root.unmount()
})

test('防退化：行数全程不变，只靠"日志视图露出来了"也必须到底', async () => {
  // 这条盯的是修复的关键 —— 触发条件里必须有"显示时机"。
  // 若有人把 triggers 改回只有行数，这个用例就会红。
  const content = ref(2000)
  const shown = ref(false)
  // 【现场还原】BottomPanel 的日志框是 `v-if="open && view === 'logs'"` 渲染的：
  // 视图没切过来时 ref 是 null，没有容器可滚。
  const flushed = ref(false)
  const { logBox, mount } = makeLogBox({ contentRef: content })
  const root = mount(
    [() => shown.value],
    () => true,
    () => (flushed.value ? logBox : null),
  )
  logBox.measured = true
  await settle()
  assert.equal(logBox.scrollTop, 0, '日志页还没露出来，没有容器可滚')

  shown.value = true // 日志页露出来：行数一次都没变
  flushed.value = true
  await settle()
  assert.equal(logBox.scrollTop, 1800, '显示时机的变化也要能触发一次滚到底')
  root.unmount()
})

test('组件卸载后不再继续滚（排队中的重试会被停掉）', async () => {
  const content = ref(2000)
  const { logBox, mount } = makeLogBox({ contentRef: content })
  const root = mount([() => content.value], () => true)
  root.unmount() // 容器还没量出来就卸载（等价于用户秒关面板）
  logBox.measured = true
  content.value = 5000
  await settle(120)
  assert.equal(logBox.scrollTop, 0, '卸载后不该再动滚动位置')
})
