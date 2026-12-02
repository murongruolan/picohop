<script setup>
/**
 * 列表的右键菜单。
 *
 * 手写而不是用 el-dropdown：需要"在鼠标位置弹出、贴着屏幕边缘不溢出、
 * 点任意处即关"这套行为，用 dropdown 反而绕。
 *
 * 两种菜单共用同一份坐标与开关状态（ui.contextMenu）：
 * 节点菜单（node）与订阅组头菜单（group）—— 同时只可能有一个开着。
 *
 * 【位置在这里算，不在右键处算】右键处理器只知道"指针在哪"，不知道菜单会渲染多高
 * （随单/多选、测试中、全局节点、组头菜单变化）。原先是在那边拿一个估高常数算 top，
 * 菜单一长就被窗口下边缘切掉（实测 543px 的菜单按 440 估，溢出 89px）。
 * 现在改成：先渲染、再 getBoundingClientRect 量真实尺寸、最后夹进视口
 * （判定本身是纯函数，见 ../menuplace.js 与 tests/menuplace.test.mjs）。
 */
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch, watchEffect } from 'vue'
import {
  Aim,
  Bottom,
  Check,
  CopyDocument,
  Delete,
  Edit,
  FolderOpened,
  Link,
  Odometer,
  Refresh,
  Remove,
  SwitchButton,
  Timer,
  Top,
  VideoPlay,
  Warning,
  Star,
} from '@element-plus/icons-vue'
import { ElMessageBox } from 'element-plus'
import { useStore } from '../store'
import { useUi } from '../ui'
import { useActions } from '../actions'
import api, { notify } from '../api'
import { menuBounds, placeMenu, placeSubmenu, scrollHints, viewportSize } from '../menuplace'
import { groupOptions as buildGroupOptions, groupValueToField, isSubNode } from '../nodegroup'
import { bulkUnassignImpact, unassignConfirmMessage } from '../nodeport.mjs'
import { groupDeleteTargets, groupDeleteConfirmText, GROUP_DELETE_TITLE } from '../groupsub.mjs'

const store = useStore()
const ui = useUi()
const actions = useActions()

const menu = computed(() => ui.contextMenu)
const node = computed(() => menu.value.node)
const count = computed(() => store.selectedIds.length)

/**
 * 子菜单（移到分组）是不是展开着。
 *
 * 【为什么声明在这个位置】下面的定位逻辑要 watch 它（它的展开会改菜单高度）。
 * 放在后面会踩 const 的暂时性死区（watch 的求值发生在 setup 之后，实际能跑，
 * 但"用到才声明"会让读的人以为顺序无所谓 —— 这里按依赖顺序排）。
 */
const moveOpen = ref(false)

// ------------------------------------------------------------------
// 定位：量真实尺寸 → 夹进视口
// ------------------------------------------------------------------
/** 菜单根节点的元素引用（模板末尾那个 ref="menuEl"）。 */
const menuEl = ref(null)
/** 量到的落点。null = 还没量到，此时菜单先不可见（避免"先闪一下错误位置"）。 */
const box = ref(null)

/**
 * 子菜单（移到分组）的元素引用，以及它的**自然高度**（没被 max-height 压过的那份）。
 *
 * 【为什么高度要专门缓存，而不是现场 subEl.offsetHeight】那会形成一个反馈环：
 * 算出的 max-height 把元素压矮 → 下一帧量到的"高度"是矮的 → 又算出另一个
 * top/max-height → 一直抖（严重时 Vue 直接报递归更新）。所以只缓存"变了 >2px"
 * 的那种变化，把被自己压矮的那次更新忽略掉（offsetHeight 本来就是取整的，
 * 1px 的来回也不值得重算）。这两个 ref 必须在 onViewportResize 之前声明：
 * 那个函数会读它们，而它是在 setup 里被注册成监听器的。
 */
const subEl = ref(null)
const subNaturalH = ref(0)

/** 正在右键的那条边上（下沿留白）——判定纯函数用的就是它。 */
function applyPlacement(width, height) {
  const vp = viewportSize(document)
  box.value = placeMenu({
    x: menu.value.x,
    y: menu.value.y,
    width,
    height,
    viewportWidth: vp.width,
    viewportHeight: vp.height,
  })
  // 定位一变，滚动位置就归零（菜单是新渲染的）：提示条要跟着重置，
  // 否则会留着上一次"还有下面"的箭头，但这一份菜单其实一眼能看全。
  refreshHints()
}

/**
 * 菜单里"还有没滚到的内容"（上下渐隐 + 箭头提示条用）。
 *
 * 【为什么要单独一个 state】滚动提示条如果只在"可滚"时静态显示，滚到底也不消失，
 * 用户会以为下面还有内容，一直试着往下滚。所以提示必须跟 scrollTop 联动。
 */
const hints = reactive({ canUp: false, canDown: false, scrollable: false })

function refreshHints() {
  const el = menuEl.value
  if (!el) {
    hints.canUp = false
    hints.canDown = false
    hints.scrollable = false
    return
  }
  const h = scrollHints({ scrollTop: el.scrollTop, clientHeight: el.clientHeight, scrollHeight: el.scrollHeight })
  hints.canUp = h.canUp
  hints.canDown = h.canDown
  hints.scrollable = h.scrollable
}

/**
 * 菜单滚动时：① 更新提示条 ② 关掉展开中的子菜单。
 *
 * 【为什么要关子菜单】子菜单是**相对父项在视口里的位置**定位的；父菜单一滚，
 * 它锚定的那一项就换了地方，子菜单会悬空挂在别的项旁边（比关掉更让人困惑）。
 * 关掉之后指针一挪动就能重新展开，代价很小。
 */
function onMenuScroll() {
  refreshHints()
  if (moveOpen.value) moveOpen.value = false
}

/**
 * 从菜单元素上读宽度。
 *
 * 【为什么宽度可以直接读、高度不行】夹取只写 left/top/max-height，不写 width ——
 * 所以 offsetWidth 任何时候都是自然宽度。高度则会被我们自己写的 max-height 压矮，
 * 读它就会掉进"越量越矮"的环（真机实测踩过：第二遍量到 404，而真实高度是 536，
 * 于是 maxHeight 被写成 404 却没有 overflow，菜单照样被切）。
 */
function measuredWidth() {
  const el = menuEl.value
  return el ? menuBounds(el).width : 0
}

/**
 * 量一次并按真实尺寸重算落点。
 *
 * 【两遍分别管什么】
 *   第一遍：菜单刚进 DOM，**还没被任何 max-height 压过** —— 这一刻的 offsetHeight
 *          就是它的自然高度，这是整个定位唯一的"真值"来源，也是"不再靠估"的关键。
 *   第二遍：max-height 已经写进去了，宽度/位置若因此变化（例如菜单自己滚起来），
 *          用同一份自然高度再算一次落点，保证写进 style 的 maxHeight 和实际一致。
 */
async function measure() {
  await nextTick()
  if (!menu.value.open || !menuEl.value) return
  const r = menuBounds(menuEl.value)
  applyPlacement(r.width, r.height)
  await nextTick()
  if (!menu.value.open || !menuEl.value) return
  applyPlacement(measuredWidth(), r.height)
  // 第二遍之后布局稳定了，提示条按最终盒子的真实溢出重算
  refreshHints()
}

/**
 * 窗口尺寸变化时重算。
 *
 * 【为什么菜单开着时也要监听】窗口能拖、底部面板能拖高（拖动就改视口高度），
 * 而这期间菜单可能正开着 —— 不重算的话它又会像修之前那样停在旧坐标上越界。
 * 拖动底部面板会触发非常密集的 resize，所以这里同步量（无 await、无隐藏态）。
 * 高度用 box 里已经定下来的那份自然高度（此刻元素多半正被 max-height 压着）。
 * 这两个 ref 必须在 onViewportResize 之前声明：那个函数会读它们，
 * 而它是在 setup 里被注册成监听器的。
 */
function onViewportResize() {
  if (!menuEl.value) return
  const el = menuBounds(menuEl.value)
  // 高度优先用已经量到的自然高度：此刻元素多半正被我们自己写的 max-height 压着，
  // 现场读只会越读越矮。宽度不受影响，随便读。
  const natural = box.value?.naturalHeight || el.height
  applyPlacement(el.width, natural)
  // 子菜单（若正展开）也要跟着重算：它的可用高度直接由视口高度决定。
  const s = subEl.value
  if (s) syncSubNaturalHeight()
}

/**
 * 把子菜单的自然高度重新同步一次。
 *
 * 【为什么只认变化 >2px】max-height 会把它压矮，压矮之后 offsetHeight 就是小的 ——
 * 若不加门槛就会"压矮→再记→再算"地抖起来（offsetHeight 本来就取整，1px 不值得重算）。
 */
function syncSubNaturalHeight() {
  const s = subEl.value
  if (!s) return
  // 读自然高度：subNaturalH 是被 max-height 压过之后会变小的那个值，
  // 这里要的是"内容本来多高"。scrollHeight 不受 max-height 影响，
  // 所以优先用它（offsetHeight 会直接被压矮）。
  const natural = s.scrollHeight || s.offsetHeight || 0
  if (Math.abs(natural - subNaturalH.value) > 2) subNaturalH.value = natural
}

/**
 * 【为什么用 watchEffect(flush: post) 而不是 watch 某几个字段】
 * 会影响菜单尺寸的东西很多而且会继续增加：单/多选（少几项）、是否全局节点、
 * 测试中（多一项）、子菜单展开（多一组）、后来新加的任何一项。逐个列进 watch 的
 * 依赖数组，正是"估高常数"那种会过期的写法 —— 漏一个就又是"菜单变高但位置没重算"。
 * watchEffect 在每次组件更新后重跑，读到的都是刚渲染出来的真实尺寸；
 * 里面同步读 menuEl / box，不需要再手动管依赖。
 */
watchEffect(
  () => {
    // 同步读一遍"现在开没开 + 元素在不在"，让 effect 在这两者变化时重跑。
    if (!menu.value.open || !menuEl.value) return
    measure()
  },
  { flush: 'post' },
)

// 菜单关掉时把量到的尺寸清掉：留着它会让下次右键先闪一下上一份菜单的落点。
watch(
  () => menu.value.open,
  (open) => {
    if (open) window.addEventListener('resize', onViewportResize)
    else {
      box.value = null
      window.removeEventListener('resize', onViewportResize)
    }
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  window.removeEventListener('resize', onViewportResize)
})

/**
 * 写进 style 的那一份（T2.6：它挂在**外层 wrap**上，内层 .cp-menu 才是滚动层）。
 *
 * 【为什么要分两层】滚动提示条必须固定在菜单可见区的上/下沿，不能跟着内容滚走。
 * 若把提示条放进滚动容器里，它会随 scrollTop 一起滚（贴不到边）。所以外层负责
 * 定位 + 高度上限，内层负责滚动，提示条做外层的绝对定位子元素。
 *
 * 【box 为 null 时为什么不给 left/top】给了就会先按旧坐标（或 0,0）画一帧，
 * 用户看到的是"菜单在角落闪一下再跳到鼠标处"。所以没量到之前只给 visibility:hidden。
 */
const wrapStyle = computed(() => {
  if (!box.value) return { visibility: 'hidden' }
  return {
    left: `${box.value.left}px`,
    top: `${box.value.top}px`,
    maxHeight: `${box.value.maxHeight}px`,
    // 可滚时外层裁掉溢出；内层自己滚。不可滚时外层也保持 overflow 隐藏，
    // 避免"菜单比视口高却没设 maxHeight"那类溢出。
    overflow: 'hidden',
  }
})

/** 定位算完之前先藏起来（模板上用它加 is-measuring 类，便于自测/排障时一眼看出）。 */
const boxed = computed(() => !!box.value)

/** 菜单比视口高：此时才真的会出现滚动条（只是给模板一个可观察的钩子）。 */
const scrollable = computed(() => !!box.value?.scrollable || hints.scrollable)

/**
 * 菜单里滚轮不该把底下的表格一起滚走（菜单盖在列表上面）。
 * `overscroll-behavior: contain` 已经挡住了"滚到底继续传给下层"，
 * 这里再 stopPropagation 一道：菜单**不能滚**时也要吞掉，否则滚一下菜单就没了。
 */
function onWheel(e) {
  e.stopPropagation()
}

// ------------------------------------------------------------------
// 子菜单（移到分组）：T2.6 起是**独立 fixed 浮层**
//
// 与主菜单一起 Teleport 到 body 之后，它可以按"父项在视口里的实时矩形"定位，
// 不再受父菜单的 overflow / 层叠上下文影响。三条规则：
//   1. 先贴父项右侧，右侧放不下翻到左侧，两侧都不够才夹；
//   2. 纵向与父项顶部对齐，底部放不下向上翻（底边贴父项底部）；
//   3. 整屏都装不下时钉住 + 自己滚（并给同样的滚动提示）。
// 判定全在 placeSubmenu（纯函数、有单测）。
// ------------------------------------------------------------------
/** 展开子菜单那一刻，父项在视口里的矩形（滚动/重排后由 placeSubNow 重算或直接关掉）。 */
const anchorRect = ref(null)
const subBox = ref(null)

/** 父项 hover 时展开子菜单：现场取父项矩形，避免用"上次的位置"。 */
function openMoveSub(ev) {
  if (!movableNodes.value.length || !moveTargets.value.length) return
  const r = ev?.currentTarget?.getBoundingClientRect?.()
  if (r) anchorRect.value = { left: r.left, right: r.right, top: r.top, bottom: r.bottom }
  moveOpen.value = true
}

/** 子菜单的滚动提示（父菜单高度受限时子菜单自己也可能超视口）。 */
const subHints = reactive({ canUp: false, canDown: false, scrollable: false })

function refreshSubHints() {
  const s = subEl.value
  if (!s) {
    subHints.canUp = false
    subHints.canDown = false
    subHints.scrollable = false
    return
  }
  const h = scrollHints({ scrollTop: s.scrollTop, clientHeight: s.clientHeight, scrollHeight: s.scrollHeight })
  subHints.canUp = h.canUp
  subHints.canDown = h.canDown
  subHints.scrollable = h.scrollable
}

function onSubScroll() {
  refreshSubHints()
}

function placeSubNow() {
  const s = subEl.value
  if (!s || !anchorRect.value) return
  const vp = viewportSize(document)
  subBox.value = placeSubmenu({
    itemRect: anchorRect.value,
    width: s.offsetWidth || 0,
    height: subNaturalH.value || s.offsetHeight || 0,
    viewportWidth: vp.width,
    viewportHeight: vp.height,
  })
}

/**
 * 子菜单自然高度同步（>2px 才更新）。
 *
 * 【为什么只认变化 >2px】max-height 会把它压矮，压矮之后 offsetHeight 就是小的 ——
 * 若不加门槛就会"压矮→再记→再算"地抖起来（offsetHeight 本来就取整，1px 不值得重算）。
 */
watchEffect(
  () => {
    const s = subEl.value
    if (!s) {
      subNaturalH.value = 0
      subBox.value = null
      return
    }
    syncSubNaturalHeight()
    refreshSubHints()
  },
  { flush: 'post' },
)

/** 子菜单显示/高度变化 → 重算位置（读 anchorRect 与 subNaturalH 都在这里被追踪）。 */
watchEffect(
  () => {
    if (!moveOpen.value) return
    placeSubNow()
  },
  { flush: 'post' },
)

/**
 * 子菜单的落点。
 *
 * 【为什么坐标是"视口绝对坐标"】它现在是 position:fixed 的独立浮层，
 * 若还按"相对父菜单"算（老的 right: calc(100% - 4px)），父菜单一被夹到视口边缘
 * 子菜单就会跑到窗口外面。这里统一用 client 坐标系。
 */
const subStyle = computed(() => {
  const p = subBox.value
  if (!p) return { position: 'fixed', visibility: 'hidden' }
  return {
    position: 'fixed',
    left: `${p.left}px`,
    top: `${p.top}px`,
    maxHeight: `${p.maxHeight}px`,
    overflowY: p.scrollable ? 'auto' : '',
    // 显式收掉老 CSS 里的 right / top:-6px，避免行内与样式表打架
    right: 'auto',
    visibility: 'visible',
  }
})

// ------------------------------------------------------------------
// 主菜单的"量真实尺寸 → 两段式定位（翻/夹/滚）"由上方的 watchEffect(measure)
// 驱动（见 measure / onViewportResize 附近），此处不再重复挂第二个 effect ——
// 两个同样的 effect 会让每次渲染量两遍，白跑一次布局。
// ------------------------------------------------------------------

const isRunning = computed(() => node.value?.state === 'running')
const activateLabel = computed(() => {
  if (count.value > 1) return isRunning.value ? `停止所选 ${count.value} 个` : `激活所选 ${count.value} 个`
  return isRunning.value ? '停止节点' : '激活节点'
})

const subtitle = computed(() => {
  if (!node.value) return ''
  if (count.value > 1) return `已选 ${count.value} 个节点`
  return `${node.value.protocolLabel} · 127.0.0.1:${node.value.listenPort}`
})

function close() {
  ui.closeContextMenu()
}

/** 统一的"执行并关闭菜单"包装。 */
function run(fn) {
  return async (...args) => {
    close()
    await fn(...args)
  }
}

const doToggle = run(async () => {
  if (isRunning.value || store.selectedNodes.some((n) => n.state === 'running')) {
    await actions.deactivate(store.selectedIds, node.value)
  } else {
    await actions.activate(store.selectedIds, node.value)
  }
})

// 当前这个节点是不是"全局节点"（用来切换菜单文案）
const isGlobal = computed(() => !!node.value && store.settings?.globalNodeId === node.value.id)
const doSetGlobal = run(() => actions.setGlobalNode(node.value))

const doEdit = run(() => actions.editNode(node.value))
const doBatchEdit = run(() => ui.openBatchNodeDialog(store.selectedIds))
const doClone = run(() => actions.cloneNode(node.value))
const doRemove = run(() => actions.removeNodes(store.selectedIds, node.value))
const doRemoveInvalid = run(() => actions.removeInvalid())
const doShare = run(() => actions.share(node.value))
const doTestTCP = run(() => actions.runTest('tcp', store.selectedIds, node.value))
const doTestReal = run(() => actions.runTest('real', store.selectedIds, node.value))
const doTestSpeed = run(() => actions.runTest('speed', store.selectedIds, node.value))
const doTestExit = run(() => actions.runTest('exit', store.selectedIds, node.value))
const doCancelTest = run(() => actions.cancelTest())

const doCopyAddress = run(async () => {
  const list = store.selectedNodes.length ? store.selectedNodes : [node.value]
  const text = list.map((n) => `127.0.0.1:${n.listenPort}`).join('\n')
  try {
    await api.copyText(text)
    notify('success', '已复制本地代理地址', text)
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
})

/** 端口置于未分配：多选时对所选全部生效。 */
const doUnassignPorts = run(async () => {
  const ids = store.selectedIds.length ? store.selectedIds : [node.value.id]
  // 【运行态不再静默杀掉】选中的里面有正在跑的节点时，先把"会连带停掉哪些下游"
  // 讲清楚再动手；全是未运行节点则保持原来的无打扰路径（那本来就是日常操作）。
  const impact = bulkUnassignImpact({ ids, nodes: store.nodes || [] })
  if (impact.needsConfirm) {
    try {
      await ElMessageBox.confirm(
        unassignConfirmMessage({
          subject: `选中的 ${impact.running.length} 个节点`,
          running: impact.running,
          dependents: impact.dependents,
        }),
        '有节点正在运行',
        {
          type: 'warning',
          confirmButtonText: '停用并置为未分配',
          cancelButtonText: '取消',
          appendTo: 'body',
        },
      )
    } catch {
      return // 取消：端口与运行状态都保持原样
    }
  }
  try {
    const n = await store.unassignPorts(ids)
    notify('success', '已置于未分配', n > 0 ? `${n} 个节点` : '所选节点本来就是未分配')
  } catch (e) {
    notify('error', '操作失败', String(e?.message || e))
  }
})

const doResetStats = run(async () => {
  try {
    await api.resetTodayStats(store.selectedIds)
  } catch (e) {
    notify('error', '清零失败', String(e?.message || e))
  }
})

// ------------------------------------------------------------------
// 移到分组
// ------------------------------------------------------------------

/**
 * 右键的都是哪些节点（右键时 store.selectForContext 已经把选区/右键行定好了）。
 */
const menuNodes = computed(() => {
  const sel = store.selectedNodes
  if (sel.length) return sel
  return node.value ? [node.value] : []
})

/**
 * 选中的节点里，有哪些是"分组可以由用户决定"的（手动添加、未被订阅接管）。
 *
 * 【为什么只对这类节点开口】订阅节点的归属由它自己的订阅决定：把它移到别处，
 * 后端在下次订阅刷新时会把归属覆盖回推导值，界面上的分组于是自己跳回原处。
 * 与其提供一个"看起来能用、过一会儿自己变回去"的入口，不如说清楚为什么不能。
 */
const movableNodes = computed(() => menuNodes.value.filter((n) => !isSubNode(n)))
const hasSubNode = computed(() => menuNodes.value.some((n) => isSubNode(n)))

const moving = ref(false)

// 菜单一关就把子菜单收掉：它是个"就地展开"的面板，留着展开态会在下次右键
// 时先闪一下展开的样子。
watch(
  () => menu.value.open,
  (open) => {
    if (!open) moveOpen.value = false
  },
)

/**
 * 这些节点当前共同处在哪一组（不一致时返回空串 = "多种"）。
 *
 * 【为什么按 groupKey 比，而不是按 Group 字段】界面上的当前分组有两个来源
 * （后端算好的 groupKey；手动节点上那个 Group 字段），两处分别比对容易得出
 * "看起来在两个组"的错结论。groupKey 是后端给的权威显示归属，这里只认它。
 */
const commonGroupName = computed(() => {
  const vals = new Set(movableNodes.value.map((n) => String(n.groupKey || '').trim()))
  if (vals.size !== 1) return ''
  const key = [...vals][0]
  if (!key) return '手动节点'
  return String(node.value?.groupName || movableNodes.value[0]?.groupName || '').trim()
})

/**
 * 能移进的目标分组。
 *
 * 【为什么把"当前这一组"也列出来】它能让用户看清"现在在哪一组" —— 一个只有
 * 其它分组的菜单，反而看不出当前位置；这一项标成不可点并带一个 ✓。
 */
const moveTargets = computed(() => {
  const cur = commonGroupName.value
  return buildGroupOptions(store.subscriptions, node.value).map((o) => {
    // 以"名字"为判据而不是取值：groupOptions 里手动组的取值是前端哨兵
    // （__manual），而后端给的 groupKey 是空串，两者永远比不相等。
    const isCurrent = !!cur && o.label === cur
    return { ...o, disabled: isCurrent, current: isCurrent }
  })
})

/**
 * 把所选节点移到一个分组。
 *
 * 【为什么逐个 UpdateNode 而不是新造一个后端接口】写入路径只有一条（App.UpdateNode）：
 * 新开一个"批量改分组"的口子，就意味着端口校验、运行中重启、落盘、emit 这些
 * 必须再实现一遍，迟早与主路径分叉。这里代价只是 N 次 IPC，而 N 是用户手选的几个。
 *
 * 【为什么每次都用 api.getNode 取最新配置】store.nodes 是**视图**（NodeView），
 * 拿它去 UpdateNode 会把没带上的字段清掉；配置只能整份写回，所以先取整份。
 */
async function moveNodesToGroup(target) {
  if (moving.value || !target) return
  const list = movableNodes.value
  if (!list.length) {
    notify('warning', '这些节点不能改分组', '它们的归属由各自的订阅决定，请改订阅本身')
    return
  }
  moving.value = true
  let done = 0
  const failures = []
  for (const n of list) {
    try {
      const full = await api.getNode(n.id)
      // 界面上的"手动节点"那一组用哨兵值表示，落盘要写回空串（见 nodegroup.js）。
      full.group = groupValueToField(target)
      full.targetGroup = full.group
      await api.updateNode(full)
      done++
    } catch (e) {
      failures.push(`「${n.name}」：${String(e?.message || e)}`)
    }
  }
  moving.value = false
  // 【为什么失败要逐条报出来】分组不存在（例如那条订阅刚被删掉）是这条链路上
  // 最可能的失败原因，而后端会明确说明。全量成功才提示"已移动"，否则用户会
  // 以为都成功了。
  if (failures.length) {
    notify('error', '部分节点没能移动', failures.join('\n'))
  } else if (done > 0) {
    notify('success', '已移到分组', done > 1 ? `${done} 个节点` : node.value?.name || '')
  }
  if (done > 0) await store.refresh()
}

/**
 * 「移到分组」：模板传的是"目标项"，需要"先接收参数、再执行"。
 *
 * 【T2.8 顺手修掉的同源 bug】原写法 `const doMoveToGroup = (target) => run(async () => …)`
 * 与两个删除项一模一样：模板 `@click="doMoveToGroup(o)"` 拿到的是工厂造出来的包装函数，
 * 没有执行 → 点了没有任何反应。这里直接 close() 后调用真实动作。
 */
function doMoveToGroup(target) {
  if (!target || target.disabled) return
  close()
  return moveNodesToGroup(target.value)
}

// ------------------------------------------------------------------
// 组头（订阅）菜单
// ------------------------------------------------------------------
const group = computed(() => menu.value.group)
const groupSub = computed(() => group.value?.sub?.subscription || null)
const groupOpen = computed(() => (group.value ? store.isGroupOpen(group.value.id) : false))
const groupCount = computed(() => group.value?.nodes?.length || 0)

/** 确认框：取消不当作错误。 */
async function confirmTo(message, title) {
  try {
    await ElMessageBox.confirm(message, title, {
      type: 'warning',
      confirmButtonText: '确定',
      cancelButtonText: '取消',
    })
    return true
  } catch {
    return false
  }
}

const doGroupToggle = run(() => {
  store.toggleGroup(group.value.id)
})

const doGroupShowAll = run(() => {
  store.toggleGroupShowAll(group.value.id)
})

const doGroupRefresh = run(async () => {
  await store.refreshSubscription(group.value.id)
})

const doGroupRename = run(async () => {
  let name
  try {
    const r = await ElMessageBox.prompt('给这个分组起个名字', '重命名订阅', {
      inputValue: groupSub.value?.name || '',
      confirmButtonText: '保存',
      cancelButtonText: '取消',
      inputValidator: (v) => (String(v || '').trim() ? true : '名字不能为空'),
    })
    name = String(r.value || '').trim()
  } catch {
    return
  }
  try {
    await store.saveSubscriptionMeta({ ...groupSub.value, name })
    notify('success', '已重命名', name)
  } catch (e) {
    notify('error', '重命名失败', String(e?.message || e))
  }
})

const doGroupInterval = run(async () => {
  let v
  try {
    const r = await ElMessageBox.prompt('多久自动更新一次（分钟）。填 0 表示不自动更新。', '自动更新间隔', {
      inputValue: String(groupSub.value?.updateMinutes || 0),
      confirmButtonText: '保存',
      cancelButtonText: '取消',
      inputValidator: (x) => (/^\d+$/.test(String(x ?? '').trim()) ? true : '请填 0 或正整数'),
    })
    v = Number(String(r.value || '').trim())
  } catch {
    return
  }
  try {
    await store.saveSubscriptionMeta({ ...groupSub.value, updateMinutes: v })
    notify('success', '已保存更新间隔', v > 0 ? `每 ${v} 分钟` : '不自动更新')
  } catch (e) {
    notify('error', '保存失败', String(e?.message || e))
  }
})

const doGroupClearMissing = run(async () => {
  const n = groupSub.value?.missing || 0
  if (!(await confirmTo(`这条订阅里有 ${n} 个节点已被机场移除，确定清理掉？`, '清理已下架的节点'))) return
  try {
    const removed = await store.clearMissingNodes(group.value.id)
    notify('success', '已清理', `${removed} 个已下架的节点`)
  } catch (e) {
    notify('error', '清理失败', String(e?.message || e))
  }
})

const doGroupOpenPanel = run(async () => {
  const u = groupSub.value?.webPageUrl
  if (!u) return
  try {
    await api.openPath(u)
  } catch (e) {
    notify('error', '打开失败', String(e?.message || e))
  }
})

const doGroupCopyURL = run(async () => {
  const u = groupSub.value?.url
  if (!u) return
  try {
    await api.copySensitiveText(u)
    notify('success', '已复制订阅链接', '链接含你的账号信息，别发给别人')
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
})

/**
 * 删除订阅的真正实现（两种模式共用）。
 *
 * 【T2.8 的 bug 就在这：原先写成了工厂】
 * `const doGroupDelete = (alsoNodes) => run(async () => …)` ——
 * run(fn) 返回的是"包装函数"（先 close() 再 await fn()），而模板里
 * `@click="doGroupDelete(false)"` 只是**造**了一个包装函数然后丢掉，
 * 从头到尾没有一行被执行 → 点下去连确认框都不弹（主人实测的"毫无动静"）。
 *
 * 现在把"做什么"收敛到一个普通函数，"什么时候执行"由下面两个真正的包装函数负责：
 * 模板必须直接绑 `doGroupDeleteKeepNodes` / `doGroupDeleteWithNodes`（不带括号）。
 */
async function deleteGroup(alsoNodes) {
  const g = group.value
  if (!g) return
  const t = groupDeleteTargets(g, store.nodes)
  const msg = groupDeleteConfirmText({
    name: g.name,
    total: t.total,
    running: t.running,
    dependents: t.dependents,
    alsoNodes,
  })
  const title = alsoNodes ? GROUP_DELETE_TITLE.alsoNodes : GROUP_DELETE_TITLE.keepNodes
  if (!(await confirmTo(msg, title))) return
  try {
    await store.deleteSubscription(g.id, alsoNodes)
    notify(
      'success',
      '已删除订阅',
      alsoNodes ? `${g.name}（含 ${t.total} 个节点）` : `${g.name}（${t.total} 个节点已移至手动节点）`,
    )
  } catch (e) {
    notify('error', '删除失败', String(e?.message || e))
  }
}

const doGroupDeleteKeepNodes = run(() => deleteGroup(false))
const doGroupDeleteWithNodes = run(() => deleteGroup(true))
</script>

<template>
  <!-- T2.6：整个菜单 Teleport 到 body —— 它不再是任何祖先的后代，因此
       transform / filter / will-change / contain:paint / overflow 都不再能
       "劫持"它的固定定位或把它裁掉（主窗口与底部面板切换、拖高时最明显）。 -->
  <Teleport to="body">
    <div v-if="menu.open && (node || group)" class="cp-menu-layer">
      <!-- 节点菜单 -->
      <div
        v-if="node"
        class="cp-menu-wrap"
        :class="{ 'is-measuring': !boxed }"
        :style="wrapStyle"
      >
        <div
          ref="menuEl"
          class="cp-menu"
          :class="{ 'is-scrollable': scrollable, 'is-measuring': !boxed }"
          @scroll.passive="onMenuScroll"
          @click.stop
          @contextmenu.prevent
          @wheel="onWheel"
        >
    <div class="cp-menu-title">
      <span class="cp-ellipsis">{{ node.name }}</span>
      <span class="cp-dim" style="font-size: 11px">{{ subtitle }}</span>
    </div>

    <div class="cp-menu-item" @click="doToggle">
      <el-icon><component :is="isRunning ? SwitchButton : VideoPlay" /></el-icon>
      <span>{{ activateLabel }}</span>
      <span class="cp-menu-key">回车</span>
    </div>
    <!-- 全局节点只能有一个：多选时这一项没意义，隐掉 -->
    <div v-if="count <= 1" class="cp-menu-item" @click="doSetGlobal">
      <el-icon><Star /></el-icon>
      <span>{{ isGlobal ? '取消全局节点' : '设为全局节点' }}</span>
    </div>

    <!-- 编辑 / 克隆 / 分享都是"针对一个节点"的操作，多选时隐掉 -->
    <div v-if="count <= 1" class="cp-menu-item" @click="doEdit">
      <el-icon><Edit /></el-icon>
      <span>编辑</span>
      <span class="cp-menu-key">双击</span>
    </div>
    <div v-if="count <= 1" class="cp-menu-item" @click="doClone">
      <el-icon><CopyDocument /></el-icon>
      <span>克隆此项</span>
    </div>
    <div class="cp-menu-item" @click="doCopyAddress">
      <el-icon><Link /></el-icon>
      <span>复制本地代理地址</span>
    </div>
    <div class="cp-menu-item" @click="doUnassignPorts">
      <el-icon><Remove /></el-icon>
      <span>端口置于未分配</span>
    </div>
    <button v-if="count > 1" type="button" class="cp-menu-item cp-batch-menu-item" @click="doBatchEdit">
      <el-icon><Edit /></el-icon>
      <span>批量编辑</span>
    </button>

    <!-- 移到分组：只有"手动添加的节点"能进来 —— 订阅节点的归属由订阅决定，
         移了也会在下次订阅刷新时被覆盖回去。用一个就地展开的子菜单，而不是
         再弹一个对话框：这里的动作就是"挑一个目标"，多一层确认只会更慢。
         订阅节点那一侧不加悬浮说明：.is-disabled 会把指针事件整个关掉
         （见 styles.css），挂在它里面的 tooltip 永远弹不出来。 -->
    <div
      class="cp-menu-item has-sub"
      :class="{ 'is-disabled': !movableNodes.length }"
      @mouseenter="openMoveSub($event)"
      @mouseleave="moveOpen = false"
    >
      <el-icon><FolderOpened /></el-icon>
      <span>移到分组</span>
      <span class="cp-menu-key">›</span>

      <!-- 子菜单同样是"wrap 定位 + 内层滚动"的两层结构：max-height 由 placeSubmenu
           按视口算（超视口才压矮），滚动提示条才能钉在可见区的下沿。 -->
      <div v-if="moveOpen" class="cp-menu-wrap is-sub-wrap" :style="subStyle">
        <div
          ref="subEl"
          class="cp-menu is-sub"
          :class="{ 'is-scrollable': subHints.scrollable }"
          @scroll.passive="onSubScroll"
          @click.stop
        >
          <div v-if="hasSubNode" class="cp-menu-note">订阅带进来的节点不跟着移动</div>
          <div
            v-for="o in moveTargets"
            :key="o.value"
            class="cp-menu-item"
            :class="{ 'is-disabled': o.disabled }"
            @click="o.disabled ? null : doMoveToGroup(o)"
          >
            <el-icon v-if="o.current"><Check /></el-icon>
            <span v-else class="cp-menu-icon-gap" />
            <span class="cp-ellipsis">{{ o.label }}</span>
          </div>
        </div>
        <div v-if="subHints.canUp" class="cp-menu-hint is-top">▲ 上面还有</div>
        <div v-if="subHints.canDown" class="cp-menu-hint is-bottom">▼ 下面还有</div>
      </div>
    </div>

    <div class="cp-menu-sep" />

    <div class="cp-menu-item" @click="doTestTCP">
      <el-icon><Timer /></el-icon>
      <span>测试所选 TCP 延迟</span>
    </div>
    <div class="cp-menu-item" @click="doTestReal">
      <el-icon><Timer /></el-icon>
      <span>测试所选真连接延迟</span>
    </div>
    <div class="cp-menu-item" @click="doTestSpeed">
      <el-icon><Odometer /></el-icon>
      <span>测试所选速度</span>
    </div>
    <div class="cp-menu-item" @click="doTestExit">
      <el-icon><Aim /></el-icon>
      <span>检测所选出口 IP</span>
    </div>
    <div v-if="store.testing" class="cp-menu-item" @click="doCancelTest">
      <el-icon><Warning /></el-icon>
      <span>停止当前测试</span>
    </div>

    <div class="cp-menu-sep" />

    <div v-if="count <= 1" class="cp-menu-item" @click="doShare">
      <el-icon><Link /></el-icon>
      <span>分享</span>
    </div>
    <div class="cp-menu-item" @click="doResetStats">
      <el-icon><Refresh /></el-icon>
      <span>清零今日统计</span>
    </div>

    <div class="cp-menu-sep" />

    <div class="cp-menu-item is-danger" @click="doRemove">
      <el-icon><Delete /></el-icon>
      <span>移除所选{{ count > 1 ? `（${count} 个）` : '' }}</span>
      <span class="cp-menu-key">Del</span>
    </div>
    <div class="cp-menu-item is-danger" @click="doRemoveInvalid">
      <el-icon><Warning /></el-icon>
      <span>移除测试无效项</span>
    </div>
        </div>
        <!-- 滚动提示：滚不到的部分用渐隐 + 箭头点出来（滚到底自动消失）。
             它们在外层 wrap 上绝对定位，所以不会跟着内容滚走。 -->
        <div v-if="hints.canUp" class="cp-menu-hint is-top">▲ 上面还有</div>
        <div v-if="hints.canDown" class="cp-menu-hint is-bottom">▼ 下面还有</div>
      </div>

  <!-- 组头（订阅）菜单：与节点菜单共用同一套"量真实尺寸 → 两段式定位" -->
      <div v-else class="cp-menu-wrap" :class="{ 'is-measuring': !boxed }" :style="wrapStyle">
        <div
          ref="menuEl"
          class="cp-menu"
          :class="{ 'is-scrollable': scrollable, 'is-measuring': !boxed }"
          @scroll.passive="onMenuScroll"
          @click.stop
          @contextmenu.prevent
          @wheel="onWheel"
        >
    <div class="cp-menu-title">
      <span class="cp-ellipsis">{{ group.name }}</span>
      <span class="cp-dim" style="font-size: 11px">
        {{ group.isManual ? '手工添加的节点' : `${groupCount} 个节点` }}
      </span>
    </div>

    <div class="cp-menu-item" @click="doGroupToggle">
      <el-icon><component :is="groupOpen ? Bottom : Top" /></el-icon>
      <span>{{ groupOpen ? '收起这一组' : '展开这一组' }}</span>
    </div>
    <div v-if="groupCount > 200" class="cp-menu-item" @click="doGroupShowAll">
      <el-icon><Bottom /></el-icon>
      <span>{{ store.groupShowAll.includes(group.id) ? '只看前 200 个' : `显示全部 ${groupCount} 个` }}</span>
    </div>

    <template v-if="!group.isManual">
      <div class="cp-menu-sep" />

      <div class="cp-menu-item" @click="doGroupRefresh">
        <el-icon><Refresh /></el-icon>
        <span>更新订阅</span>
      </div>
      <div class="cp-menu-item" @click="doGroupRename">
        <el-icon><Edit /></el-icon>
        <span>重命名…</span>
      </div>
      <div class="cp-menu-item" @click="doGroupInterval">
        <el-icon><Timer /></el-icon>
        <span>自动更新间隔…</span>
      </div>
      <div v-if="groupSub?.webPageUrl" class="cp-menu-item" @click="doGroupOpenPanel">
        <el-icon><Link /></el-icon>
        <span>打开机场面板</span>
      </div>
      <div class="cp-menu-item" @click="doGroupCopyURL">
        <el-icon><CopyDocument /></el-icon>
        <span>复制订阅链接</span>
      </div>

      <template v-if="groupSub?.missing">
        <div class="cp-menu-sep" />
        <div class="cp-menu-item" @click="doGroupClearMissing">
          <el-icon><Warning /></el-icon>
          <span>清理已下架的 {{ groupSub.missing }} 个</span>
        </div>
      </template>

      <div class="cp-menu-sep" />

      <div class="cp-menu-item is-danger" @click="doGroupDeleteKeepNodes">
        <el-icon><Delete /></el-icon>
        <span>删除订阅（保留节点）</span>
      </div>
      <div class="cp-menu-item is-danger" @click="doGroupDeleteWithNodes">
        <el-icon><Delete /></el-icon>
        <span>删除订阅并移除节点</span>
      </div>
    </template>
        </div>
        <div v-if="hints.canUp" class="cp-menu-hint is-top">▲ 上面还有</div>
        <div v-if="hints.canDown" class="cp-menu-hint is-bottom">▼ 下面还有</div>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.cp-batch-menu-item {
  width: 100%;
  border: 0;
  background: transparent;
  color: inherit;
  text-align: left;
}
.cp-batch-menu-item:focus-visible {
  outline: 2px solid var(--cp-brand);
  outline-offset: -2px;
}
.cp-menu-title {
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 5px 9px 7px;
  margin-bottom: 4px;
  border-bottom: 1px solid var(--cp-border);
  font-size: 12.5px;
  font-weight: 600;
  color: var(--cp-text);
  max-width: 100%;
}
</style>
