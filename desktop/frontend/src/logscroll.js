/**
 * 「日志视图滚到最新一行」的公共实现。
 *
 * 【为什么单独抽一个文件】两处都要这个行为，而两处的**触发时机**完全一样：
 *   - BottomPanel.vue 的「日志」页（开关：自动滚动）；
 *   - LogDrawer.vue 的运行日志抽屉（没有开关，语义一直是"总是跟到底"）。
 * 各写一份的话，"怎么判断用户是不是在底部""DOM 还没更新完怎么办"这些坑会分叉，
 * 改一处忘一处。
 *
 * 这里只管滚动位置，不碰日志内容。
 */
import { nextTick, onBeforeUnmount, watch } from 'vue'

/**
 * 「离底部多远之内算还在底部」。
 *
 * 用 24px 而不是 0：绝大多数容器都不是"像素级正好在底部"——行有 margin、
 * 缩放不为 100% 时高度带小数、浏览器算 scrollTop 会取整。判 0 的话，
 * 用户明明没动、只是渲染差了半像素，就会被当成"他往上滚了"而**从此不再跟随**，
 * 表现为"自动滚动开关开着，新日志却不往下走"。
 */
const NEAR_BOTTOM_PX = 24

/**
 * 「容器还没量出来」时的重试节奏（毫秒），逐次重试、累计约 0.5 秒。
 *
 * 【为什么需要重试，而不只等一个 nextTick】
 * 1. BottomPanel 的日志框是 `v-if="open && view === 'logs'"` 渲染的：切到日志页
 *    的那一帧里 ref 还是 null，要等 DOM 真出来才有东西可滚；
 * 2. LogDrawer 是 Element Plus 的抽屉，打开时有高度从 0 展开的过渡动画，
 *    动画头几帧 scrollHeight 基本是 0，那时把 scrollTop 设成 0 等于没滚。
 * 固定等一个确定的毫秒数都是赌博（快机器上白等、慢机器上还是不够），
 * 所以这里改成"看结果"：滚不动就下一帧再试，滚到位或用户接管了就停。
 */
const RETRY_DELAYS_MS = [0, 16, 35, 70, 120, 260]

/**
 * 判据：这个容器现在还有没有「需要滚下去」的内容。
 *
 * 【为什么"没得滚"和"还没布局"要分开判】
 * 两者套同一个式子看起来都像"已经在底部"，但结论完全相反：
 *   - scrollHeight 为 0 → 容器**还没量出来**（ref 刚挂上、抽屉动画刚开始、
 *     列表还没渲染）。这时候"已经在底部"是假象，必须留给重试再试 ——
 *     原来那个实现正是栽在这里：读早了 → 判定"没得滚" → 收工 → 用户看到最上面。
 *   - 内容比视口还矮（scrollHeight <= clientHeight）→ 确实没得滚，可以收工。
 */
function atBottom(el) {
  if (el.scrollHeight <= 0) return false // 未布局，别当成"到底了"
  if (el.scrollHeight <= el.clientHeight) return true // 内容比视口矮，本来就没得滚
  return el.scrollHeight - el.scrollTop - el.clientHeight <= NEAR_BOTTOM_PX
}

/** 容器是否已经被布局过（scrollHeight 有了值）。 */
function laidOut(el) {
  return el.scrollHeight > 0
}

/**
 * 「最新一次排队」的序号。只有序号等于当前值的那个循环才有权继续滚。
 *
 * 【为什么必须有它，而不是"每一轮都重新判断用户在哪"】
 * 一次触发会排出一串**跨越约 0.5 秒**的重试（上面那个延迟表）。这期间用户完全
 * 可能已经往上翻了 —— 那一串重试若继续按"到没到底"去判断，看到的是"没到底"，
 * 于是又把人家拽回去。判断本身没错，错在"这一串重试已经过期了"。
 * 所以新的一次触发**作废**旧的一串：过期的循环一看序号变了就安静退出。
 * （"用户翻上去了"本身由下面的 lastKnownTop 另管，两者缺一不可。）
 */
let scrollSeq = 0

/**
 * 把日志容器滚到底（**含"DOM 还没更新完"的重试**）。
 *
 * 语义（四条都要满足，改之前先想清楚）：
 *   1. 挂载 / 展开 / 切到日志页时，若跟随开着，直接停在最新一行，不用手动滚；
 *   2. 跟随开着时新日志继续跟到底（用户一直在底部）；
 *   3. 用户手动往上滚时**不许**把他拽回去（看循环里的 early return）；
 *   4. 跟随关掉、或这一串重试已经过期（有新的一轮排队了）时，一次都不滚。
 *
 * @param {() => HTMLElement|null|undefined} getEl   取日志容器
 * @param {() => boolean} isEnabled                  此刻还该不该跟随（开关状态）
 */
export async function scrollLogsToBottom(getEl, isEnabled) {
  const mySeq = ++scrollSeq
  const stale = () => mySeq !== scrollSeq
  // 这一轮排出去、还没触发的定时器；收工时全部撤掉，免得之后又动一次。
  const pending = new Set()

  const sleep = (ms) =>
    new Promise((resolve) => {
      const t = setTimeout(() => {
        pending.delete(t)
        resolve()
      }, ms)
      pending.add(t)
    })

  try {
    for (const delay of RETRY_DELAYS_MS) {
      // 【每一轮重试都重新看一眼"我是不是过期了"】不能只在循环开头查一次：
      // 这一串要跨约 0.5 秒，用户在这中间翻页/关面板都会让剩下的重试失去资格。
      if (delay) await sleep(delay)
      await nextTick()
      if (stale() || !isEnabled()) return
      const el = getEl()
      if (!el) continue
      // 容器还没量出来：这一轮不滚，留给下一轮重试。
      if (!laidOut(el)) continue
      if (atBottom(el)) {
        rememberTop(el)
        return
      }
      // 位置比"我们上次停下的地方"还小 = 用户自己往上翻了 → 收手。
      // 内容长高只会让位置**不小于**它，所以这一条不会误伤"新日志继续跟随"。
      if (userMovedUp(el)) return
      el.scrollTop = el.scrollHeight
      rememberTop(el)
      // 滚完看看到底了没：真到不了底（滚动条还没出来）说明还早，继续重试。
      if (atBottom(el)) return
    }
  } finally {
    pending.forEach((t) => clearTimeout(t))
    pending.clear()
  }
}

/**
 * 每个容器"我们上次把它停在哪"的台账。
 *
 * 【为什么放在模块级、用 WeakMap 按元素记】"用户是不是自己往上翻了"这件事
 * 跨调用才能看出来：一次触发（挂载/新日志）只排出一串几百毫秒的重试，
 * 而用户完全可能在两次触发之间翻上去。只在单次调用里记，第二次调用就失忆了，
 * 于是又按"没到底"把他拽回底部 —— 那正是要修掉的毛病。
 * 用 WeakMap 是为了不给容器加属性、也不阻止它被回收（面板开关会反复重建它）。
 */
const lastKnownTop = new WeakMap()

/** 记下"我们把这条容器停在了哪"，作为下次判断"用户有没有动过"的基准。 */
function rememberTop(el) {
  lastKnownTop.set(el, el.scrollTop)
}

/** 用户是不是相对"我们上次停下的地方"往上翻了。 */
function userMovedUp(el) {
  const prev = lastKnownTop.get(el)
  return prev !== undefined && el.scrollTop < prev - NEAR_BOTTOM_PX
}

/**
 * 忘掉"我们上次把这条容器停在哪"，并把它的滚动位置归零。
 *
 * 【为什么清空日志后必须调它】lastKnownTop 是按元素记的，且**跨调用**有效。
 * 用户先往上翻（记为 3000），再点清空：内容没了、scrollTop 被浏览器夹回 0，
 * 但台账里还是 3000。下一条日志进来时 userMovedUp() 会算出 "0 < 3000 - 24"，
 * 判定成"用户自己翻上去了"→ 拒绝跟随 → 表现为"清空之后自动滚动就再也不动了"。
 * 清空是"从零开始"，台账也必须从零开始。
 *
 * 这里不改日志内容、也不做重试：清空后容器本来就是空的，把位置归零就够了。
 */
export function resetLogScroll(el) {
  if (!el) return
  lastKnownTop.delete(el)
  el.scrollTop = 0
}

/**
 * 把"日志视图（要不要滚）"接成自动跟随。
 *
 * @param {() => HTMLElement|null|undefined} getEl
 * @param {() => boolean} isEnabled
 * @param {Array<() => any>} triggers 这些值一变就重新考虑一次滚动
 *        （行数变化、面板展开、视图/页签切换……都算）
 * @returns {() => void} 停止跟随（组件卸载时自动调用；测试里可以手动停）
 */
export function useLogAutoScroll(getEl, isEnabled, triggers) {
  let disposed = false
  // 组件卸载后就不能再滚了：重试是异步排队的，卸载后容器已经没了。
  onBeforeUnmount(() => stop())

  const schedule = () => {
    if (disposed) return
    // 不 await：这里只负责"排一次队"，阻塞 watcher 回调没有任何好处。
    //
    // 【为什么把 disposed 也并进 isEnabled】排出去的那串重试活在回调之外，
    // 只在入口检查一次是不够的：用户在第一批重试还没走完时就关掉面板/卸载组件，
    // 剩下的重试仍会去写 scrollTop。交给滚动循环每一轮自己检查，
    // 是唯一能覆盖"排队期间被卸载"的位置。
    // 另外，新的一次 schedule 会通过序号作废上一串（见 scrollSeq）。
    scrollLogsToBottom(getEl, () => !disposed && isEnabled())
  }

  // flush: 'post' 让回调在**本次 DOM 更新之后**跑 —— 这正是"行数刚变完、
  // 容器要么已经量好、要么即将被量好"的时刻，也是这里最容易写错的地方：
  // 默认的 pre 时机里 scrollHeight 还是旧值，滚了等于没滚。
  const unwatch = watch(triggers, schedule, { flush: 'post' })

  // 【为什么还要立即排一次队】triggers 全是"变化量"，而用户反馈的场景恰恰是
  // "挂载/展开那一刻就已经有几百行历史日志、之后一行都没变"——等不到任何变化，
  // 于是永远停在最上面（这就是原来那个 bug）。所以初始化时也排一次队。
  schedule()

  function stop() {
    disposed = true
    if (unwatch) unwatch()
  }
  return stop
}
