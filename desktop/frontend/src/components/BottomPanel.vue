<script setup>
/**
 * 底部栏目：头部常驻 + 可收起 / 可拖高的身体。
 *
 * 为什么头部常驻（见 docs/BOTTOM_PANEL.md）：
 *   - 列表的横向滚动条被抬到这条栏之上 —— 原先它贴着窗口底边，很难按住；
 *   - 底部不再是一大片空白，端口 / 前置状态 / 流量常驻可见。
 *
 * 文案规则（同一份文档）：只放标签与值，解释一律进 tooltip，不写说明句。
 */
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {ArrowDown, ArrowUp, Search, Delete, CopyDocument, FolderOpened} from '@element-plus/icons-vue'
import { useStore } from '../store'
import { useUi } from '../ui'
import api, { notify } from '../api'
import { formatBytes } from '../columns'
import { useLogAutoScroll, resetLogScroll } from '../logscroll'
import { logIndentWidth, splitLogLine } from '../logfmt'
import { placeMenu, viewportSize } from '../menuplace'
import TrafficView from './bottom/TrafficView.vue'
import SiteTestView from './bottom/SiteTestView.vue'
import ConnectionsView from './bottom/ConnectionsView.vue'
import NetworkView from './bottom/NetworkView.vue'

const store = useStore()
const ui = useUi()

const HEAD_H = 34

const TABS = [
  { key: 'traffic', label: '流量统计' },
  { key: 'network', label: '网络设置' },
  { key: 'logs', label: '日志' },
  { key: 'sites', label: '网站测试' },
  { key: 'connections', label: '连接' },
]

// ---- 布局偏好：跟着配置走（空/0 由这里补默认值）----
const view = ref('logs')
const open = ref(false)
const height = ref(260)

// 【不能在 setup 里直接读 store.settings】
//
// 它是 App.vue 的 onMounted 里 await store.init() 之后才填上的，而本组件在更早的
// 渲染阶段就 setup 了 —— 那时读到的是空对象，于是"上次展开的状态"永远恢复不了。
// 实测踩过：data/config.json 里明明是 bottomPanelOpen=true，重启后却是收起的。
// 这里改成"等设置真的到了再初始化一次"。
//
// 判据必须是 store.settingsLoaded（由 store.init 在 getSettings 成功后置位），
// **不能**是"store.settings 非空"：面板自己的 persist() 也会往 store.settings 里写，
// 于是设置还没加载完时的一次点击就能塞进一个残缺对象，把初始化"骗"过去
// （之后真实配置到了也不会再应用一次，那一整轮面板都停在默认值上）。
let prefReady = false
watch(
  () => (store.settingsLoaded ? store.settings : null),
  (s) => {
    if (prefReady || !s) return
    prefReady = true
    view.value = s.bottomPanelView || 'logs'
    open.value = !!s.bottomPanelOpen
    if (s.bottomPanelHeight > 0) height.value = s.bottomPanelHeight
  },
  { immediate: true },
)

// 只在"动作结束"时写配置：拖拽期间连写会把 SaveSettings 打爆
// （它会重新注册全局快捷键，拖一次能触发上百次）。
function persist() {
  const s = {
    ...store.settings,
    bottomPanelView: view.value,
    bottomPanelHeight: height.value,
    bottomPanelOpen: open.value,
  }
  store.settings = s

  // 【门闩 1：设置没加载完，不许写回】
  //
  // 这一条防的是"自我擦除"：设置是异步加载的，加载完之前 store.settings 是空对象，
  // 这时 persist() 拼出来的"设置"只有面板三项、其余全是零值。
  // 后端 SaveSettings 会因 portStart=0 拒绝它（错误被下面的 catch 吞掉，磁盘侥幸没被改），
  // 但那次 store.settings 的赋值已经让面板再也读不到真实配置了 ——
  // 表现就是"这一轮开机后，上次的展开状态与页签莫名其妙丢了"。
  // 与其依赖后端的校验兜底，不如在源头就不写。
  if (!store.settingsLoaded) return

  // 【门闩 2：自测入口驱动时不写】
  //
  // `-open <面板名>`（见 App.vue 的 handleDevOpen）为了截图会把面板切到某个视图，
  // 而它走的就是 persist() 这条路 —— 也就是说**验证脚手架会改写用户的偏好**，
  // 实测：`-open globaltag` 在"面板本来就停在日志"时会把 bottomPanelOpen 写成 false，
  // 用户下次启动就是收起的；`-open bottompanel` 会把视图改成日志。
  // 这类自测不是用户意图，只改界面、不落盘。
  if (ui.devDriven) return

  api.saveSettings(s).catch(() => {})
}

function toggle(next) {
  open.value = next === undefined ? !open.value : next
  persist()
}

/**
 * 展开到指定视图（**幂等**）。
 *
 * 【为什么必须有它，而不是复用 pick()】pick() 的语义是"点了一下这个页签"：
 * 点在当前视图上 = 收起（用户手点的约定，见 BOTTOM_PANEL.md）。
 * 而"从别处要求切到底部栏的某个页"（自测入口、设置里的「底部栏 → 网络设置」跳转）
 * 是**外部意图**，必须幂等：否则面板已经停在那一页时，切过去反而把它收起来了。
 * 实测踩过两次（App.vue 里为此写过"先切到别的视图再切回来"的绕法），
 * 绕法每多一个入口就要重写一遍，所以这里从根上分开两种语义。
 */
function show(key) {
  view.value = key
  open.value = true
  persist()
}

function pick(key) {
  if (open.value && view.value === key) {
    toggle(false) // 点当前视图 = 收起
    return
  }
  view.value = key
  open.value = true
  persist()
}

// ---- 拖高 ----
let dragStartY = 0
let dragStartH = 0
function onGripDown(e) {
  dragStartY = e.clientY
  dragStartH = height.value
  window.addEventListener('mousemove', onGripMove)
  window.addEventListener('mouseup', onGripUp)
  e.preventDefault()
}
function onGripMove(e) {
  const next = dragStartH - (e.clientY - dragStartY)
  height.value = Math.max(120, Math.min(640, next))
}
function onGripUp() {
  window.removeEventListener('mousemove', onGripMove)
  window.removeEventListener('mouseup', onGripUp)
  persist()
}

// ---- 头部状态区 ----
// 活动节点的本地端口（升序）
const activePorts = computed(() =>
  (store.nodes || [])
    .filter((n) => n.active && n.listenPort)
    .map((n) => n.listenPort)
    .sort((a, b) => a - b),
)

// 状态区里显示成什么。
//
// 【为什么不能一路排下去】用户问："下面展示两个端口，如果我开四个呢、开八个呢，
// 都要显示吗" —— 8 个节点就是 "10810 / 10811 / … / 10817"，既占满状态区，
// 也看不出重点。规则：
//   ≤2 个        → 全列（"10810 / 10811"，最常用的情况，看着最直观）
//   3 个以上连续 → 区间（"10810–10817"：完整且只占几个字）
//   3 个以上不连续 → 首个 + 剩余个数（"10810 +3"，端口是用户随手改的时候会这样）
// 完整列表始终在 tooltip 里，点一下仍然复制全部。
const localPortsText = computed(() => {
  const ps = activePorts.value
  if (!ps.length) return '—'
  if (ps.length <= 2) return ps.join(' / ')
  const contiguous = ps.every((p, i) => i === 0 || p === ps[i - 1] + 1)
  return contiguous ? `${ps[0]}–${ps[ps.length - 1]}` : `${ps[0]} +${ps.length - 1}`
})

// 当前模式：分端口 / 全局代理
const sysModeLabel = computed(() => (store.settings?.systemProxy ? '全局代理' : '分端口'))
const sysModeTip = computed(() =>
  store.settings?.systemProxy
    ? `全局代理模式：系统代理指向全局节点${globalNodeName.value ? `「${globalNodeName.value}」` : ''}`
    : '分端口模式：每个节点各一个本地端口，自己把程序指到某个端口',
)

// 全局节点名（设过才有）
const globalNodeName = computed(() => {
  const id = store.settings?.globalNodeId
  if (!id) return ''
  return (store.nodes || []).find((n) => n.id === id)?.name || ''
})

// 健康判定：**已激活**的节点没在运行（含全局节点）就算异常。
const problems = computed(() => (store.nodes || []).filter((n) => n.active && n.state !== 'running'))
const healthLabel = computed(() => (problems.value.length ? '异常' : '正常'))

// 节点出问题 → 弹一次通知（后端已经把原因写进用户日志，这里只负责"让你知道"）。
// 用 Set 记住已经报过的节点，避免每次刷新都弹一次。
const notifiedBad = new Set()
watch(
  () => (store.nodes || []).map((n) => `${n.id}:${n.state}`).join(','),
  () => {
    for (const n of store.nodes || []) {
      if (n.active && n.state === 'error' && !notifiedBad.has(n.id)) {
        notifiedBad.add(n.id)
        notify('error', `节点「${n.name}」异常`, n.detail || '详见日志', 0)
      }
    }
  },
)

// tooltip 里给完整列表
const localPortsFull = computed(() => activePorts.value.join(' / '))
const frontOk = computed(() => !!store.summary?.frontOk)
const frontDesc = computed(() => store.summary?.frontDesc || '未配置')

function openLogs() {
  view.value = 'logs'
  open.value = true
  persist()
}

/**
 * 打开数据目录（日志文件就在里面）。
 *
 * 【为什么复用 openDataDir 而不是新增一个"打开日志目录"】数据目录是同一个目录，
 * 后端也已经有一个同样的方法；再开一个只会多一份要跟着改的东西。
 * 失败时给提示而不是静默：用户点了没反应会以为是程序卡了。
 */
async function openDataDir() {

  try {
    await api.openDataDir()
  } catch (e) {
    notify('error', '打开日志所在目录失败', String(e?.message || e))
  }
}

/**
 * 「日志策略」快捷按钮：直达设置页里那段"日志保留行数 / 日志文件上限"。
 *
 * 它落在「运行与界面」（T2.4 把日志相关配置统一归到那里）。
 */
function openLogPolicy() {
  ui.settingsInitialTab = 'appearance'
  ui.settingsDialog = true
}

function copyPorts() {

  const ps = activePorts.value
  if (!ps.length) return
  // 一行一个可粘贴的地址：本项目其它地方（托盘"复制本地代理地址"）已经是这个格式，
  // 只复制光秃秃的数字没什么用。
  api.copyText(ps.map((p) => `socks5://127.0.0.1:${p}`).join('\n'))
}

// ---- 日志视图 ----
const logTab = ref('user')
const filter = ref('')
const autoScroll = ref(true)
const logBox = ref(null)

// 网络日志按流水格式展示：时间 [节点] 内容（主流客户端那种）。
function fmtNetLine(e) {
  const d = new Date(e.at || 0)
  const p = (n) => String(n).padStart(2, '0')
  const t = `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
  return `${t} [${e.node || '—'}] ${e.text || ''}`
}

// 当前页签对应的原始行
const sourceLines = computed(() =>
  logTab.value === 'net' ? (store.netLogs || []).map(fmtNetLine) : store.logs || [],
)

// 过滤开关：照主流客户端的过滤栏的约定（Aa = 区分大小写、.* = 按正则）
const regexMode = ref(true)
const caseSensitive = ref(false)

const filteredLogs = computed(() => {
  const lines = sourceLines.value
  const q = filter.value.trim()
  if (!q) return lines
  if (regexMode.value) {
    try {
      return lines.filter((l) => new RegExp(q, caseSensitive.value ? '' : 'i').test(l))
    } catch {
      // 正则写到一半（比如刚敲了 "["）不该弹错误、也不该把列表清空 ——
      // 退回子串匹配，用户接着敲完就恢复成正则。
    }
  }
  const needle = caseSensitive.value ? q : q.toLowerCase()
  return lines.filter((l) => (caseSensitive.value ? l : l.toLowerCase()).includes(needle))
})

// 匹配计数：过滤时显示 "命中/总数"，让用户知道过滤生效了没
const matchInfo = computed(() => {
  if (!filter.value.trim()) return ''
  return `${filteredLogs.value.length}/${sourceLines.value.length}`
})

// ---- 日志行的显示形态（用户日志与网络日志共用一套对齐规则）----

/**
 * 每一行拆成"时间戳 / 正文"两段再渲染（拆不出来时整行当正文，见 logfmt.js）。
 *
 * 网络日志的 fmtNetLine **没动**：它同样是"时间戳 + 空格 + 正文"的形状，
 * 所以一样吃这套对齐；复制走的仍是原始行（copyShown / copySelected 用
 * filteredLogs 与框选文本，不碰这里的两段）。
 */
const shownRows = computed(() => filteredLogs.value.map(splitLogLine))

/**
 * 对齐宽度按**当前显示的这一批行**算：过滤条件一改、页签一换、新日志一到，
 * 这一列就跟着变（见 logfmt.js 的 logIndentWidth）。
 *
 * 宽度用 ch 下发在容器上由所有行继承（时间戳全是半角字符，与字号 / DPI 无关）。
 */
const logIndent = computed(() => `${logIndentWidth(filteredLogs.value)}ch`)

// 复制**当前显示**的那些行（过滤之后的结果）——
// 用户要的是"把我看到的这段日志发给你"，复制全部反而不是他要的。
function copyShown() {
  const lines = filteredLogs.value
  if (!lines.length) {
    notify('info', '没有可复制的内容', '')
    return
  }
  api.copyText(lines.join('\n'))
  notify('success', '已复制', `${lines.length} 行${filter.value.trim() ? '（当前过滤结果）' : ''}`)
}

// ---- 日志区右键菜单 ----
/**
 * 【T2.6】菜单改成了 Teleport 到 body 的 fixed 浮层，状态里存的是**视口坐标**。
 * show/left/top/maxHeight/scrollable 全部由 placeMenu 算出来（与节点右键菜单同一套
 * "优先上翻 → 两侧都不够再夹 → 整屏装不下才压矮+滚"的规则）。
 */
const logMenu = ref({ show: false, left: 0, top: 0, maxHeight: 0, scrollable: false })
/** 菜单自己的盒子（用来量真实尺寸 —— 别再拿 130 / 78 这类常数去估）。 */
const logMenuEl = ref(null)
/** 菜单的自然高度缓存：第二遍 measurement 时行内 max-height 可能已经生效，得用这个。 */
let logMenuNaturalH = 0

const logMenuStyle = computed(() => ({
  position: 'fixed',
  left: `${logMenu.value.left}px`,
  top: `${logMenu.value.top}px`,
  maxHeight: `${logMenu.value.maxHeight || 0}px`,
  overflowY: logMenu.value.scrollable ? 'auto' : '',
}))

/**
 * 按指针的**视口坐标**放菜单（第一遍用已知尺寸，第二遍用真实尺寸纠偏）。
 *
 * 【为什么不再夹进日志框】日志框高度常见只有 120~200px，菜单三项就 ~100px，
 * 在框里"夹住"的代价是贴着底边右键时整块被截掉一半（用户在矮面板下根本点不到
 * 「清除所有」）。浮到 body 上按视口放，才有空间向上翻。
 */
function layoutLogMenu(px, py, menuW, menuH) {
  const vp = viewportSize(document)
  const p = placeMenu({
    x: px,
    y: py,
    width: menuW,
    height: menuH,
    viewportWidth: vp.width,
    viewportHeight: vp.height,
  })
  logMenu.value = {
    show: true,
    left: p.left,
    top: p.top,
    maxHeight: p.maxHeight,
    scrollable: p.scrollable,
  }
}

function openLogMenu(e) {
  // 先把指针位置存下来再用：事件对象不能被异步持有，而第一次量尺寸前菜单还没渲染。
  const px = e.clientX
  const py = e.clientY
  // 第一遍按上次量到的（或退化的）尺寸放，第二遍拿真实尺寸纠偏。
  layoutLogMenu(px, py, logMenuEl.value?.offsetWidth || 124, logMenuNaturalH || logMenuEl.value?.offsetHeight || 92)
  nextTick(() => {
    if (!logMenu.value.show) return
    const el = logMenuEl.value
    if (el) logMenuNaturalH = el.scrollHeight || el.offsetHeight || logMenuNaturalH
    layoutLogMenu(px, py, el?.offsetWidth || 124, logMenuNaturalH || 92)
  })
}

function closeLogMenu() {
  logMenu.value.show = false
}

/**
 * 【T2.6】菜单 Teleport 到 body 之后就不在 .cp-logs-box 的子树里了，
 * 原来靠"点日志框任意处"关菜单的路径失效 —— 这里补一个全局 pointerdown：
 * 点在菜单外面才关。菜单自己 @click.stop，所以点菜单项不会被这里抢掉。
 */
function onLogMenuDocDown(e) {
  if (!logMenu.value.show) return
  const el = logMenuEl.value
  if (el && el.contains(e.target)) return
  closeLogMenu()
}
window.addEventListener('pointerdown', onLogMenuDocDown, true)
onBeforeUnmount(() => window.removeEventListener('pointerdown', onLogMenuDocDown, true))

// 全选：把日志框的文本整体选上，用户随后 Ctrl+C 即可
function selectAllLogs() {
  const el = logBox.value
  if (el) {
    const range = document.createRange()
    range.selectNodeContents(el)
    const sel = window.getSelection()
    sel.removeAllRanges()
    sel.addRange(range)
  }
  closeLogMenu()
}

// 复制所选：没选中就复制当前显示的（免得点了没反应）
function copySelected() {
  const sel = String(window.getSelection() || '').trim()
  const text = sel || filteredLogs.value.join('\n')
  if (!text) {
    notify('info', '没有可复制的内容', '')
    closeLogMenu()
    return
  }
  api.copyText(text)
  notify('success', '已复制', sel ? '所选内容' : `${filteredLogs.value.length} 行（未选中，按当前显示复制）`)
  closeLogMenu()
}

// 清除所有：用户日志与网络日志一起清（按钮上的"清除本页"只清当前这一页）
async function clearAllLogs() {
  // 先关菜单：它是被这次点击打开的，留着会盖在已经空了的日志框上
  closeLogMenu()
  // 两个都走后端：用户日志清的是后端内存里那环（见 store.clearLogs），
  // 网络日志有自己的清空方法 —— 只清前端数组的话，下一次拉取会把旧行原样带回来。
  await store.clearLogs()
  await store.clearNetworkLogs()
}

function clearCurrent() {
  // 用户日志必须经 store.clearLogs（后端那份也要清）；网络日志走它自己的清空
  if (logTab.value === 'user') store.clearLogs()
  else store.clearNetworkLogs()
}

/**
 * 「清空」：把用户日志从后端内存里清掉（**不删磁盘上的日志文件**）。
 *
 * 【为什么要 await 之后再收尾滚动】清空是异步的：数组清空后 DOM 里的行才消失，
 * 容器里的旧 scrollTop 是"半空"位置。这里等清完、DOM 更新后再把滚动位置连同
 * logscroll 记的台账一起归零，下一次新日志进来就不会被当成"用户自己翻上去了"
 * 而拒绝跟随（表现为"清空后自动滚动就再也不动了"）。
 * 容器在清空后本来就是空的，这一步不会跟用户的滚动意图打架。
 */
async function clearUserLogs() {
  await store.clearLogs()
  await nextTick()
  resetLogScroll(logBox.value)
}

// 「自动滚动」开着时，**进入日志页就直接停在最新一行**。
//
// 【原来的毛病】这里原来只有一个 `watch(sourceLines.length)` 的滚动：只在
// "行数变了"时滚，而用户实际遇到的是"面板一展开就有几百行历史日志、行数根本没变"
// —— 于是进去看到的是最上面那几条，得自己往下拖。所以滚动改由 logscroll.js 统一做，
// 并把"显示时机"（面板展开、切到日志视图、切换用户/网络页签）也接进去。
//
// 【为什么触发条件里没有 autoScroll 本身】开关是在过滤栏里点的，点它的时候
// 日志框本来就已经在眼前了，语义上也**不该**因为"刚打开开关"就把用户
// （可能正在翻历史的）视线拽到末尾；跟随从下一条新日志开始生效。
useLogAutoScroll(
  () => logBox.value,
  () => autoScroll.value,
  // 行数：新日志进来要跟着走；另外三个：显示时机的变化。
  [() => sourceLines.value.length, open, view, logTab],
)

// 日志视图一露出来就拉一次；网络日志在被查看时按秒增量拉取。
//
// 网络日志走**游标式增量**（见 store.refreshNetworkLogs）：内核每秒可能吐十几条，
// 每次重传整段是不可接受的。
let netTimer = null
watch(
  [open, view, logTab],
  () => {
    const viewing = open.value && view.value === 'logs'
    clearInterval(netTimer)
    netTimer = null
    if (!viewing) return
    if (logTab.value === 'net') {
      store.refreshNetworkLogs()
      netTimer = setInterval(() => store.refreshNetworkLogs(), 1000)
    } else {
      store.refreshLogs()
    }
  },
  { immediate: true },
)
onBeforeUnmount(() => clearInterval(netTimer))

watch(
  () => ui.bottomLogTab,
  (v) => {
    if (!v) return
    logTab.value = v
    ui.bottomLogTab = ''
  },
)

watch(
  () => ui.bottomPanelView,
  (v) => {
    // 外部意图 → 幂等的 show()，不是手点语义的 pick()（理由见 show() 的注释）
    if (v) show(v)
    ui.bottomPanelView = ''
  },
)
</script>

<template>
  <div class="cp-bottom" :class="{ 'is-open': open }">
    <!-- 拖高把手：只在展开时出现 -->
    <div v-if="open" class="cp-bottom-grip" @mousedown="onGripDown" />

    <div class="cp-bottom-head" :style="{ height: HEAD_H + 'px' }">
      <button class="cp-bottom-chevron" @click="toggle()">
        <el-icon><component :is="open ? ArrowDown : ArrowUp" /></el-icon>
        <span>{{ open ? '收起' : '展开' }}</span>
      </button>

      <div class="cp-bottom-tabs">
        <button
          v-for="t in TABS"
          :key="t.key"
          class="cp-bottom-tab"
          :class="{ 'is-active': open && view === t.key }"
          @click="pick(t.key)"
        >
          {{ t.label }}
        </button>
      </div>

      <div class="cp-bottom-status">
        <!-- 模式（用户要求：这一格从"端口列表"改成"现在是什么模式"） -->
        <el-tooltip :content="sysModeTip" placement="top" :show-after="400">
          <span class="cp-bottom-chip" :class="{ 'is-mode-global': store.settings?.systemProxy }">
            {{ sysModeLabel }}
          </span>
        </el-tooltip>

        <!-- 健康（用户要求：这一格从"前置"改成"正常/异常"；
             激活的节点或全局节点出问题 → 红色 + 可点进日志） -->
        <el-tooltip
          :content="
            problems.length
              ? `${problems.length} 个已激活的节点没在运行：${problems.map((n) => n.name).join('、')}（点击看日志）`
              : '所有已激活的节点都在运行'
          "
          placement="top"
          :show-after="400"
        >
          <span
            class="cp-bottom-chip"
            :class="{ 'is-bad': problems.length }"
            @click="problems.length && openLogs()"
          >
            <i class="cp-bottom-dot" />{{ healthLabel }}
          </span>
        </el-tooltip>

        <el-tooltip
          :content="`实时速率 · 今日共 ${store.summary?.todayText || '0 KB'}`"
          placement="top"
          :show-after="400"
        >
          <span class="cp-bottom-chip cp-num">
            <span class="cp-up">↑ {{ formatBytes(store.summary?.upRate || 0) }}</span>
            <span class="cp-down">↓ {{ formatBytes(store.summary?.downRate || 0) }}</span>
          </span>
        </el-tooltip>

        <el-tooltip content="活动连接" placement="top" :show-after="400">
          <span class="cp-bottom-chip cp-num">{{ store.summary?.activeConn || 0 }}</span>
        </el-tooltip>

      </div>
    </div>

    <div v-if="open" class="cp-bottom-body" :style="{ height: height + 'px' }">
      <!-- 日志 -->
      <div v-if="view === 'logs'" class="cp-logs">
        <div class="cp-logs-side">
          <button class="cp-logs-tab" :class="{ 'is-active': logTab === 'user' }" @click="logTab = 'user'">
            用户日志
          </button>
          <button class="cp-logs-tab" :class="{ 'is-active': logTab === 'net' }" @click="logTab = 'net'">
            网络日志
          </button>
        </div>

        <div class="cp-logs-main">
          <div class="cp-logs-bar">
            <el-input v-model="filter" size="small" placeholder="过滤器（支持正则）">
            </el-input>
            <el-button size="small" :icon="CopyDocument" @click="copyShown">复制</el-button>
            <!-- 两个开关照主流客户端的过滤栏的写法：Aa = 区分大小写、.* = 按正则。
                 原来这里只有一个搜索图标，而它的点击只做了"滚到底" —— 等于没有功能。 -->
            <el-tooltip content="区分大小写" placement="top" :show-after="400">
              <button class="cp-log-flag" :class="{ 'is-on': caseSensitive }" @click="caseSensitive = !caseSensitive">Aa</button>
            </el-tooltip>
            <el-tooltip content="按正则匹配（关闭则按子串）" placement="top" :show-after="400">
              <button class="cp-log-flag" :class="{ 'is-on': regexMode }" @click="regexMode = !regexMode">.*</button>
            </el-tooltip>
            <span v-if="matchInfo" class="cp-log-match cp-num">{{ matchInfo }}</span>
            <el-button size="small" :icon="Delete" @click="clearCurrent">清除本页</el-button>
            <!-- 「清空」与「清除本页」并排：两个都是"清"，差别只在清的是哪一份
                 —— 本页 = 当前页签的前端数组，清空 = 连后端内存里那份一起清
                 （所以清除本页之后旧行还会被下一次拉取带回来，清空不会）。
                 并排放才能让这个差别有地方可讲。 -->
            <el-tooltip
              content="清空用户日志：连后端内存里那份一起清，之后的拉取不会再带回旧行。磁盘上的日志文件不动，可在数据目录里看"
              placement="top"
              :show-after="400"
            >
              <el-button size="small" :icon="Delete" @click="clearUserLogs">清空</el-button>
            </el-tooltip>
            <!-- 日志文件就在数据目录里，直接复用 openDataDir（不为这一件事新开后端方法） -->
            <el-tooltip content="打开日志所在目录" placement="top" :show-after="400">
              <el-button size="small" :icon="FolderOpened" @click="openDataDir" />
            </el-tooltip>
            <!-- 「日志策略」：保留行数/文件上限在设置页，原先要用户自己翻两层面板（T2.4） -->
            <el-tooltip content="日志保留行数与文件总量上限" placement="top" :show-after="400">
              <el-button size="small" @click="openLogPolicy">日志策略</el-button>
            </el-tooltip>
            <el-tooltip content="自动滚动到末尾" placement="top" :show-after="400">
              <el-switch v-model="autoScroll" size="small" active-text="自动滚动" />
            </el-tooltip>
          </div>

          <div
            ref="logBox"
            class="cp-logs-box"
            :style="{ '--cp-log-indent': logIndent }"
            @contextmenu.prevent="openLogMenu"
            @click="closeLogMenu"
          >
            <div v-if="!filteredLogs.length" class="cp-logs-empty">—</div>
            <!-- 两个 span 之间不能有换行/空格：这层是 white-space: pre-wrap，
                 多一个空白字符正文就整体右移一列。时间戳段含那 1 个分隔空格
                 且占满整段对齐宽度（.cp-log-ts），正文因此固定从同一列开始。 -->
            <div
              v-for="(row, i) in shownRows"
              :key="i"
              class="cp-logs-line"
            ><span v-if="row.ts" class="cp-log-ts">{{ row.ts + ' ' }}</span><span class="cp-log-body">{{ row.body }}</span></div>

            <!-- 右键菜单：全选 / 复制所选 / 清除所有。
                 【T2.6】改成 Teleport 到 body + position:fixed，用 placeMenu 的
                 视口坐标放置：日志框本身只有一百多像素高，夹在框里必然被截断
                 （框是 overflow:auto 的滚动容器，菜单既是子元素又会被它的高度限制）。 -->
            <Teleport to="body">
              <div
                v-if="logMenu.show"
                ref="logMenuEl"
                class="cp-logs-menu is-floating"
                :style="logMenuStyle"
                @click.stop
                @contextmenu.prevent
              >
                <div class="cp-logs-menu-item" @click="selectAllLogs">全选</div>
                <div class="cp-logs-menu-item" @click="copySelected">复制所选</div>
                <div class="cp-logs-menu-item" @click="clearAllLogs">清除所有</div>
              </div>
            </Teleport>
          </div>
        </div>
      </div>

      <!-- 流量统计 -->
      <TrafficView v-else-if="view === 'traffic'" />

      <!-- 网站测试 -->
      <SiteTestView v-else-if="view === 'sites'" />

      <!-- 连接 -->
      <ConnectionsView v-else-if="view === 'connections'" />

      <!-- 网络设置 -->
      <NetworkView v-else-if="view === 'network'" />

      <!-- 其余视图：骨架先占位，按施工顺序逐个补 -->
      <div v-else class="cp-bottom-placeholder">{{ TABS.find((t) => t.key === view)?.label }}</div>
    </div>
  </div>
</template>
