<script setup>
/**
 * 设置。
 *
 * 刻意保持精简：只放主流客户端里**我们真的会用到**的项。
 * 没有订阅、没有开机自启、没有一堆用不上的开关。
 */
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { ArrowDown, ArrowUp, Folder, Rank, Refresh, RefreshRight } from '@element-plus/icons-vue'
import { useStore } from '../../store'
import { useUi } from '../../ui'
import api, { notify } from '../../api'
import {
  SPEED_MAX_MIB_DEFAULT,
  SPEED_SECONDS_DEFAULT,
  normalizeSpeedBudgets,
} from '../../speedlimit'
import {
  RULE_DRAG_TOLERANCE_PX,
  ensureRuleIds,
  isRuleDragStart,
  moveRule,
  resolveRuleDrop,
  ruleDropZone,
  stripRuleIds,
} from '../../ruledrag'
import { settingsTab } from '../../overview.mjs'

const store = useStore()
const ui = useUi()

const visible = computed({
  get: () => ui.settingsDialog,
  set: (v) => {
    ui.settingsDialog = v
  },
})

// 打开时停在哪一页：自测用 ui.settingsInitialTab 指定（-open shortcuts 用）
const tab = ref(settingsTab(ui.settingsInitialTab))
const saving = ref(false)

/**
 * 从设置页"跳到底部栏某个视图"。
 *
 * 必须先关设置弹窗：它是 append-to-body 的模态浮层，留着会把底部栏整块盖住 ——
 * 用户点了"去网络设置"却看不见目标页面，比没这个按钮更糟。
 * 关掉之后走 ui.bottomPanelView 的**幂等**意向（BottomPanel 用 show() 消费），
 * 所以即使底部栏本来就停在那页也不会被收起。
 */
function jumpToPanel(view) {
  ui.settingsDialog = false
  ui.bottomPanelView = view
}
function openNetworkTab() {
  jumpToPanel('network')
}
function openLiveLogs() {
  jumpToPanel('logs')
}
const testingFront = ref(false)
const frontTest = ref(null)

const form = reactive(blankSettings())
const front = reactive(blankFront())

// ---------------------------------------------------------------------------
// 快捷键录制
//
// 自己做而不是拉一个键盘录制组件：需求很简单 —— 点一下开始录，
// 按下组合键就记下来，并且强制"至少两个键"。
// ---------------------------------------------------------------------------
const recording = ref('') // 正在录制哪个字段；空表示没在录
const shortcutRows = [
  { key: 'shortcutToggleWindow', label: '显示 / 隐藏主窗口', hint: '按一下收回托盘，再按一下叫回来' },
  { key: 'shortcutToggleAll', label: '激活全部 / 停止全部', hint: '有节点在跑就全停，否则全开' },
]
const MODIFIER_KEYS = ['Control', 'Alt', 'Shift', 'Meta']

/**
 * 浏览器 e.key → 加速键名。
 *
 * 【为什么必须有这张表】Wails 的加速键解析器**按 "+" 切分**，并且只认它自己那张
 * 键名表（global_shortcut_windows.go 的 winKeyCodes）。而空格键在浏览器里
 * e.key === ' ' —— 直接拼出来就是 "Ctrl+Alt+ "，解析器拿到一个空格当键名，
 * 报 "' ' is not a valid key"，于是"设置看着保存了、按下去毫无反应"（用户实报）。
 * 它认的名字是 "Space"；方向键同理要写成 Up/Down/Left/Right 而不是 ArrowUp 之类。
 */
const KEY_ALIASES = {
  ' ': 'Space',
  Spacebar: 'Space',
  ArrowUp: 'Up',
  ArrowDown: 'Down',
  ArrowLeft: 'Left',
  ArrowRight: 'Right',
  PageUp: 'Page Up',
  PageDown: 'Page Down',
  Enter: 'Enter',
  Tab: 'Tab',
  Backspace: 'Backspace',
  Delete: 'Delete',
  Home: 'Home',
  End: 'End',
  // 加号不能当键名：加速键本身是用 "+" 拼的，写进去会被切碎。
  '+': '',
}

/** 把一次按键换算成加速键名；返回空串表示这个键不能用作快捷键。 */
function keyNameOf(e) {
  if (Object.prototype.hasOwnProperty.call(KEY_ALIASES, e.key)) return KEY_ALIASES[e.key]
  if (/^F\d{1,2}$/.test(e.key)) return e.key // F1–F24
  if (e.key.length === 1 && /[A-Za-z0-9]/.test(e.key)) return e.key.toUpperCase()
  return ''
}

function startRecord(key, ev) {
  recording.value = key
  // 让这个 div 拿到焦点，否则收不到 keydown
  ev?.currentTarget?.focus?.()
}

function clearShortcut(key) {
  // "none" 是后端约定的"显式关闭"（空字符串在配置里表示"没设过、用默认值"）
  form[key] = 'none'
}

function onRecordKey(e) {
  if (!recording.value) return
  // 录制期间把按键吃掉，免得触发对话框自己的快捷键逻辑
  e.preventDefault()
  e.stopPropagation()

  if (e.key === 'Escape') {
    recording.value = ''
    return
  }
  // 只按了修饰键：继续等他按真正的键，不当作结束
  if (MODIFIER_KEYS.includes(e.key)) return

  const mods = []
  if (e.ctrlKey) mods.push('Ctrl')
  if (e.altKey) mods.push('Alt')
  if (e.shiftKey) mods.push('Shift')
  if (mods.length === 0) {
    notify('warning', '需要两个以上组合键', '请按住 Ctrl / Alt / Shift 之后再按一个普通键，例如 Ctrl+Alt+C')
    return
  }
  // 键名统一成后端认识的写法：单字符大写，其余原样（F9 / Space / ArrowUp …）
  const key = keyNameOf(e)
  if (!key) {
    // 明确拒绝，而不是注册一个"看着有、按了没用"的组合
    notify(
      'warning',
      '这个键不能用作快捷键',
      `「${e.key}」不在支持的键名里。请用字母、数字、F1–F24，或空格 / 方向键 / Home / End 这类功能键。`,
    )
    return
  }
  form[recording.value] = [...mods, key].join('+')
  recording.value = ''
}

let originalFront = ''
let originalSettings = ''

/**
 * 日志文件总量上限的默认值（MiB），与 Go 侧默认值一致。
 *
 * 【为什么读回时要兜底成它】这个字段可能缺失（旧配置、后端还没写入），
 * 也可能是空的 —— 直接落进 el-select 会显示成空白，用户会以为"没设"然后
 * 保存出一个非法值。空/非法一律当默认值处理。
 */
const LOG_MAX_DEFAULT_MIB = 20

/** 日志上限下拉的选项：0 在界面上写「不清理」。 */
const logMaxOptions = [
  { value: 20, label: '20 MiB' },
  { value: 50, label: '50 MiB' },
  { value: 200, label: '200 MiB' },
  { value: 0, label: '不清理' },
]

/**
 * 把读回来的日志上限收拾成一个合法值。
 *
 * 【为什么负数也要挡】负数在 el-select 里挑不到任何选项（选项里没有它），
 * 界面会空着；而留一个空值和留一个非法值，对后端是同一件事。所以统一回落默认值。
 */
function normalizeLogMaxMiB(v) {
  const n = Number(v)
  if (!Number.isFinite(n) || n < 0) return LOG_MAX_DEFAULT_MIB
  return Math.round(n)
}

function blankSettings() {
  return {
    defaultListenHost: '127.0.0.1',
    allowLan: false,
    // 「前置与网络」页的本地监听摘要要读这几项，缺省补上（不补会显示成空白）
    allowLanAnonymous: false,
    lanAuthExemptLoopback: false,
    portStart: 10810,
    globalNodePort: 0,
    idleTimeoutSec: 300,
    autoActivateOnLaunch: true,
    tcpTestTimeoutMs: 5000,
    testConcurrency: 8,
    realTestUrl: '',
    realTestAttempts: 2,
    speedTestUrl: '',
    // 测速的两道闸门（与 Go 侧默认值一致，见 src/speedlimit.js）：
    // 时长 10 秒 = 参考实现的同款默认值；字节上限 20 MiB = 省流量的那一道。
    speedTestSeconds: SPEED_SECONDS_DEFAULT,
    speedTestMaxMiB: SPEED_MAX_MIB_DEFAULT,
    theme: 'system',
    notificationDurationMs: 4000,
    logLines: 500,
    // 日志文件总量上限（MiB）：0 表示不清理（只增不减）。默认与 Go 侧一致。
    logMaxMiB: LOG_MAX_DEFAULT_MIB,
    shortcutToggleWindow: 'Ctrl+Alt+C',
    shortcutToggleAll: 'Ctrl+Alt+Shift+A',
    // 订阅下载用的 UA。默认值与后端 config.DefaultSubscriptionUA 保持一致。
    subscriptionUserAgent: 'clash.meta/mihomo-1.19.32',
    // ---- 域名分流 ----
    // 分流端口：0 = 关闭（默认）。它**只**影响从这个口进来的连接，
    // 每节点端口与「全局节点端口」的语义一个字都不变。
    rulePort: 0,
    // 分流端口的本地监听鉴权（两者都非空才算配齐）。留空 = 免密。
    ruleListenUsername: '',
    ruleListenPassword: '',
    // 仅本机监听：勾上后无论「允许局域网」开不开，分流端口恒定绑 127.0.0.1。
    rulePortLocalOnly: false,
    // 全不命中的动作：空串 = 直连。界面上写清楚它是什么（见那一行的 tooltip）。
    ruleDefaultAction: '',
    rules: [],
  }
}

/* ---------------------------------------------------------------------------
 * 域名分流
 * ------------------------------------------------------------------------ */

/** 规则类型下拉。值与 Go 侧的 config.RuleType* 常量一一对应。 */
const ruleTypeOptions = [
  { value: 'domain', label: '全等域名', hint: '只匹配 example.com 本身' },
  { value: 'domain-suffix', label: '域名后缀', hint: '匹配 example.com 与它的所有子域名' },
  { value: 'domain-keyword', label: '域名关键字', hint: '域名里含这几个字就匹配' },
]

/** 分流端口的区间与全局节点端口一致（1-65535，0 = 关闭）。 */
const RULE_PORT_MAX = 65535

/**
 * 把读回来的分流端口收拾成一个合法整数。
 *
 * 【为什么必须有这一层】el-input type=number 交回来的是**字符串**，而配置里
 * 那个字段是 int；空串/非法值直接发回去会让后端反序列化失败（"设置保存不了"
 * 却看不出为什么）。非法一律回落 0（关闭）—— 与后端 normalize() 对负数/坏值
 * 的处理同向：坏值当"关闭"，绝不让它把启动路径拖崩。
 */
function normalizeRulePort(v) {
  const n = Math.round(Number(v))
  if (!Number.isFinite(n) || n < 0 || n > RULE_PORT_MAX) return 0
  return n
}

/** 节点下拉的选项：直连 + 全部节点（与后端用同一套表示法：动作就是节点 id）。 */
const ruleActionOptions = computed(() => [
  { value: 'direct', label: '直连（不经任何节点与前置）' },
  ...(store.nodes || []).map((n) => ({
    value: n.id,
    label: n.listenPort ? `${n.name} · :${n.listenPort}` : n.name,
  })),
])

/** 规则动作的可读名（列表里显示用；节点被删掉时如实说明）。 */
function ruleActionLabel(action) {
  if (!action || action === 'direct') return '直连'
  const n = (store.nodes || []).find((x) => x.id === action)
  return n ? `节点「${n.name}」` : `节点已不存在（${action}）`
}

/** 规则类型的中文名。 */
function ruleTypeLabel(type) {
  return ruleTypeOptions.find((o) => o.value === type)?.label || type || '（未选类型）'
}

const rulesPortStatus = ref(null)

async function refreshRulesPortStatus() {
  try {
    rulesPortStatus.value = await api.getRulesPortStatus()
  } catch {
    // 状态只是"锦上添花"的提示；拿不到就不显示，绝不因此打断设置面板。
    rulesPortStatus.value = null
  }
}

let ruleSeq = 0

function addRule() {
  form.rules = ensureRuleIds(
    [...(form.rules || []), { type: 'domain-suffix', value: '', action: 'direct', enabled: true }],
    ++ruleSeq,
  )
  if (!form.rulePort) form.rulePort = 10820
  nextTick(() => {
    const box = ruleListRef.value
    if (box) box.scrollTop = box.scrollHeight
  })
}

function removeRule(id) {
  form.rules = (form.rules || []).filter((r) => r.id !== id)
}

function moveRuleBy(id, delta) {
  const list = form.rules || []
  const from = list.findIndex((r) => r.id === id)
  if (from < 0) return
  const to = from + delta
  if (to < 0 || to >= list.length) return
  // 上移/下移是拖拽的**键盘可达替代**：与拖拽写的是同一个数组、同一套落点语义。
  const beforeId = delta < 0 ? list[to].id : list[to + 1]?.id || null
  form.rules = moveRule(list, id, beforeId)
}

/* ---------------------------------------------------------------------------
 * 规则行拖拽（3px 门槛 / 悬停抓手 / 插入指示线 / 拖完吞 click）
 *
 * 与 NodeTable.vue 的节点行拖拽是同一套交互，判定全部在 src/ruledrag.js（纯函数、
 * 有单测）。这里只负责：拿坐标 → 问纯函数 → 写数组 / 画线 / 改类名。
 *
 * 【为什么用指针事件，不用 HTML5 拖放】原生 dragstart 会抢走文本框里的选择与
 * 点击，而且门槛不可控（移动几像素就开始拖）。指针事件 + 自己的 3px 判定才与
 * 表格那边的手感一致。
 * ------------------------------------------------------------------------ */
const ruleListRef = ref(null)
const dragState = reactive({
  id: '',
  pointerId: -1,
  startX: 0,
  startY: 0,
  x: 0,
  y: 0,
  active: false,
  settledDrag: false,
})
const draggingRuleId = ref('')
let ruleDropLine = null

function ruleRows() {
  const box = ruleListRef.value
  if (!box) return []
  return Array.from(box.querySelectorAll('[data-rule-id]'))
}

/** 指针命中的行与它的矩形（每次移动现算，不缓存）。 */
function ruleHitAt(clientY) {
  for (const el of ruleRows()) {
    const rect = el.getBoundingClientRect()
    if (rect.height <= 0) continue
    if (clientY >= rect.top && clientY <= rect.bottom) {
      return { id: el.getAttribute('data-rule-id'), rect }
    }
  }
  return null
}

/** 当前落点（问纯函数）。 */
function currentRuleDrop() {
  const hit = ruleHitAt(dragState.y)
  return resolveRuleDrop({
    rows: (form.rules || []).map((r) => ({ id: r.id })),
    draggedId: dragState.id,
    hit,
    zone: hit ? ruleDropZone(dragState.y, hit.rect) : 'after',
  })
}

function showRuleLine(y) {
  const box = ruleListRef.value
  if (!box) return
  const rect = box.getBoundingClientRect()
  if (!ruleDropLine) {
    ruleDropLine = document.createElement('div')
    ruleDropLine.className = 'cp-rule-dropline'
    document.body.appendChild(ruleDropLine)
  }
  ruleDropLine.style.left = `${rect.left}px`
  ruleDropLine.style.top = `${y}px`
  ruleDropLine.style.width = `${rect.width}px`
  ruleDropLine.style.display = 'block'
}

function hideRuleLine() {
  if (ruleDropLine) ruleDropLine.style.display = 'none'
}

function updateRuleMarker() {
  hideRuleLine()
  if (!dragState.active) return
  const drop = currentRuleDrop()
  if (!drop || drop.noop) return
  const anchorId = drop.beforeId
  const els = ruleRows()
  // "插到某条之前" → 在那一行**上边缘**画线；末尾 → 在最后一行下边缘画线。
  if (anchorId) {
    const el = els.find((e) => e.getAttribute('data-rule-id') === anchorId)
    if (el) showRuleLine(el.getBoundingClientRect().top)
    return
  }
  const last = els[els.length - 1]
  if (last) showRuleLine(last.getBoundingClientRect().bottom)
}

function startRuleDrag(id, ev) {
  if (ev.button !== 0) return
  dragState.id = id
  dragState.pointerId = ev.pointerId
  dragState.startX = ev.clientX
  dragState.startY = ev.clientY
  dragState.x = ev.clientX
  dragState.y = ev.clientY
  dragState.active = false
  dragState.settledDrag = false
  window.addEventListener('pointermove', onRulePointerMove, true)
  window.addEventListener('pointerup', onRulePointerUp, true)
  window.addEventListener('pointercancel', onRulePointerUp, true)
  window.addEventListener('blur', onRuleDragCancel)
}

function onRulePointerMove(ev) {
  if (ev.pointerId !== dragState.pointerId) return
  dragState.x = ev.clientX
  dragState.y = ev.clientY
  if (!dragState.active) {
    if (!isRuleDragStart({ x: dragState.startX, y: dragState.startY }, { x: ev.clientX, y: ev.clientY })) {
      return
    }
    dragState.active = true
    draggingRuleId.value = dragState.id
    document.body.classList.add('cp-row-reordering')
    document.body.style.cursor = 'grabbing'
  }
  // 拖动途中禁掉浏览器默认行为（否则按住抓手拖动会把行里的文字选成一片蓝）
  ev.preventDefault()
  updateRuleMarker()
}

function onRulePointerUp(ev) {
  if (dragState.pointerId !== -1 && ev.pointerId !== dragState.pointerId) return
  const wasActive = dragState.active
  const id = dragState.id
  // 【落点必须在收痕迹之前算】收痕迹会清掉坐标，之后再问就晚了。
  const drop = wasActive ? currentRuleDrop() : null
  endRuleDrag()
  if (!wasActive || !drop || drop.noop) return
  form.rules = moveRule(form.rules || [], id, drop.beforeId)
}

function onRuleDragCancel() {
  endRuleDrag()
}

/** 收掉拖动的全部痕迹与监听（pointerup / pointercancel / blur / 卸载都到这里）。 */
function endRuleDrag() {
  // 【守卫必须在清零之前置位】下面几行会把 active 复位。为真时说明这一下已经被
  // "拖动"消费掉，紧随其后由 click 触发的事件必须吞掉（见 onRuleHandleClick）。
  dragState.settledDrag = dragState.active
  window.removeEventListener('pointermove', onRulePointerMove, true)
  window.removeEventListener('pointerup', onRulePointerUp, true)
  window.removeEventListener('pointercancel', onRulePointerUp, true)
  window.removeEventListener('blur', onRuleDragCancel)
  document.body.classList.remove('cp-row-reordering')
  document.body.style.cursor = ''
  hideRuleLine()
  dragState.id = ''
  dragState.pointerId = -1
  dragState.active = false
  draggingRuleId.value = ''
}

/**
 * 吞掉拖动之后紧随其后的那次 click。
 *
 * 【为什么不是"清掉 active 就够了"】click 是**单独**派发的（pointerup 之后），
 * 而那时 active 已经被 endRuleDrag 复位。所以用一个单独的布尔位记"这一下被拖动
 * 吃掉了"，并且留到**下一次 pointerdown** 才清（与表格那边同款）。
 */
function onRuleHandleClick(ev) {
  if (dragState.settledDrag) {
    ev.preventDefault()
    ev.stopPropagation()
  }
}

function onRuleAnyPointerDown() {
  dragState.settledDrag = false
}

onBeforeUnmount(() => {
  endRuleDrag()
  ruleDropLine?.remove()
  ruleDropLine = null
})

function blankFront() {
  return { type: 'socks5', host: '127.0.0.1', port: 10808, username: '', password: '', timeoutMs: 10000 }
}

watch(visible, async (v) => {
  if (!v) return
  // 每次打开都从第一页开始（或自测指定的那一页）。
  // 不能只在 setup 里初始化：组件在应用启动时就创建了，那时自测入口还没跑，
  // 设置不进去 —— 踩过一次，截图里看到的仍然是第一页。
  tab.value = settingsTab(ui.settingsInitialTab)
  ui.settingsInitialTab = ''
  frontTest.value = null
  // 【每次打开都回到默认位置 —— 靠 destroy-on-close，不要自己清 transform】
  //
  // 走过的弯路：一开始我在打开时把 .el-dialog 的 inline transform 清成空。
  // 位置确实回去了，但**第一次拖动会"跳"一下**：Element Plus 把拖动位移存在
  // 自己的闭包里（useDraggable 的 transform.offsetX/offsetY），我只清了 DOM，
  // 没清它内部的值 —— 下次按住移动时它算的是"内部旧值 + 位移"，于是弹窗先弹回
  // 上次的位置、之后才跟手（用户实报："稍微动一下就往拖动方向大动作一下"）。
  //
  // destroy-on-close 让内容在关闭时真的销毁、下次打开重新挂载，拖动组件的闭包
  // 跟着重建 → DOM 位移和内部值一起归零：既回默认位置，也不会跳。
  try {
    const [s, f] = await Promise.all([api.getSettings(), api.getFront()])
    Object.assign(form, blankSettings(), s || {})
    // 【兜底必须在算 originalSettings 之前】originalSettings 是下面那个
    // settingsDirty 的基准：先把非法值收拾干净再快照，"没动过却显示有改动"就不会出现。
    form.logMaxMiB = normalizeLogMaxMiB(form.logMaxMiB)
    normalizeSpeedBudgets(form)
    form.rulePort = normalizeRulePort(form.rulePort)
    // 规则行的界面坐标（id）读回来时统一补一遍：它不落盘，老配置里没有；
    // 不补的话拖拽与"上移/下移"就没有稳定落点可用。
    ruleSeq = 0
    form.rules = ensureRuleIds(s?.rules || [], ++ruleSeq)
    ruleSeq = form.rules.length
    form.ruleDefaultAction = form.ruleDefaultAction || ''
    Object.assign(front, blankFront(), f || {})
    originalFront = JSON.stringify(front)
    originalSettings = JSON.stringify(form)
    // 「分流端口现在到底有没有在监听、为什么没在监听」只有后端知道，
    // 打开面板时问一次，显示在端口输入框下面。
    await refreshRulesPortStatus()
  } catch (e) {
    notify('error', '读取设置失败', String(e?.message || e))
  }
})

const frontDirty = computed(() => JSON.stringify(front) !== originalFront)
const settingsDirty = computed(() => JSON.stringify(form) !== originalSettings)

const frontTypeOptions = [
  { value: 'socks5', label: 'SOCKS5' },
  { value: 'http', label: 'HTTP' },
  { value: 'direct', label: '直连（不使用前置）' },
]

const themeOptions = [
  { value: 'system', label: '跟随系统' },
  { value: 'dark', label: '深色' },
  { value: 'light', label: '浅色' },
]

async function save() {
  saving.value = true
  try {
    // 保存前再兜一次：读回来时的兜底只管"打开弹窗"这条路，
    // 用户手改、恢复默认、以后新增的入口都要落在同一个地方收口。
    form.logMaxMiB = normalizeLogMaxMiB(form.logMaxMiB)
    normalizeSpeedBudgets(form)
    // 分流端口同理；规则行的界面 id（不落盘）在提交前剥掉。
    form.rulePort = normalizeRulePort(form.rulePort)
    if (frontDirty.value) await api.saveFront({ ...front })
    if (settingsDirty.value) {
      await api.saveSettings({
        ...form,
        rules: stripRuleIds(form.rules),
        ruleDefaultAction: form.ruleDefaultAction || '',
      })
    }
    if (!frontDirty.value && !settingsDirty.value) notify('info', '没有改动', '')
    else notify('success', '设置已保存', '')
    // 主题即时生效，不用等重启
    store.setTheme(form.theme)
    ui.settingsDialog = false
  } catch (e) {
    notify('error', '保存失败', String(e?.message || e))
  } finally {
    saving.value = false
  }
}

async function testFront() {
  testingFront.value = true
  frontTest.value = null
  try {
    // 先保存前置，否则测的还是旧的
    if (frontDirty.value) {
      await api.saveFront({ ...front })
      originalFront = JSON.stringify(front)
    }
    const r = await api.testFront()
    frontTest.value = r
  } catch (e) {
    frontTest.value = { ok: false, error: String(e?.message || e) }
  } finally {
    testingFront.value = false
  }
}

async function resetAll() {
  const { ElMessageBox } = await import('element-plus')
  try {
    await ElMessageBox.confirm('把「设置」恢复为默认值？节点与前置不会被删除。', '恢复默认设置', {
      type: 'warning',
    })
  } catch {
    return
  }
  try {
    const s = await api.resetSettings()
    Object.assign(form, blankSettings(), s || {})
    form.logMaxMiB = normalizeLogMaxMiB(form.logMaxMiB)
    normalizeSpeedBudgets(form)
    form.rulePort = normalizeRulePort(form.rulePort)
    // 「恢复默认」会把规则表清空（Default().Settings 里没有规则），
    // 所以界面这边的行 id 也要跟着重置。
    ruleSeq = 0
    form.rules = ensureRuleIds(s?.rules || [], ++ruleSeq)
    ruleSeq = form.rules.length
    form.ruleDefaultAction = form.ruleDefaultAction || ''
    originalSettings = JSON.stringify(form)
    store.setTheme(form.theme)
    await refreshRulesPortStatus()
  } catch (e) {
    notify('error', '恢复失败', String(e?.message || e))
  }
}

async function openPath(fn, label) {
  try {
    await fn()
  } catch (e) {
    notify('error', `打开${label}失败`, String(e?.message || e))
  }
}

const meta = computed(() => store.meta || {})
</script>

<template>
  <el-dialog
    v-model="visible"
    class="cp-dialog cp-dlg-settings"
    title="设置"
    width="680px"
    top="4vh"
    draggable
    align-center
    destroy-on-close
    :close-on-click-modal="false"
    append-to-body
  >
    <el-tabs v-model="tab">
      <!-- ------------------------------------------------------------ -->
      <el-tab-pane label="前置与网络" name="front">
        <div class="cp-section">
          全局前置代理
          <el-tooltip
            content="节点在「前置节点」里选「全局前置代理」时走这里；常见填法：本机已有代理客户端，如 127.0.0.1:10808"
            placement="top"
            :show-after="400"
          >
            <span class="cp-tip-icon">?</span>
          </el-tooltip>
        </div>
                <el-form class="cp-form" label-width="96px">
          <el-row :gutter="14">
            <el-col :span="9">
              <el-form-item label="类型">
                <el-select v-model="front.type" style="width: 100%">
                  <el-option v-for="o in frontTypeOptions" :key="o.value" :label="o.label" :value="o.value" />
                </el-select>
              </el-form-item>
            </el-col>
            <el-col :span="10">
              <el-form-item label="地址">
                <el-input v-model="front.host" :disabled="front.type === 'direct'" placeholder="127.0.0.1" />
              </el-form-item>
            </el-col>
            <el-col :span="5">
              <el-form-item label="端口" label-width="52px">
                <el-input v-model="front.port" type="number" :disabled="front.type === 'direct'" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-row :gutter="14" v-if="front.type !== 'direct'">
            <el-col :span="12">
              <el-form-item label="用户名">
                <el-input v-model="front.username" placeholder="可选" />
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="密码">
                <el-input v-model="front.password" type="password" show-password placeholder="可选" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-form-item label=" ">
            <div style="display: flex; align-items: center; gap: 10px">
              <el-button :icon="Refresh" :loading="testingFront" @click="testFront">
                测试前置代理连通性
              </el-button>
              <span v-if="frontTest?.ok" class="cp-ok-text">
                可用 · 出口 IP {{ frontTest.ip }}（{{ frontTest.ms }} ms）
              </span>
              <span v-else-if="frontTest && !frontTest.ok" class="cp-error-text">
                {{ frontTest.error }}
              </span>
            </div>
          </el-form-item>
        </el-form>

        <div class="cp-section">本地监听</div>
        <div class="cp-moved cp-moved-status">
          <div class="cp-moved-line">
            局域网：<b>{{ form.allowLan ? '已开启' : '仅本机' }}</b>
            <span class="cp-moved-sep">·</span>
            起始端口：<b>{{ form.portStart }}</b>
            <span class="cp-moved-sep">·</span>
            全局节点端口：<b>{{ form.globalNodePort || '未启用' }}</b>
            <span class="cp-moved-sep">·</span>
            本机回环免密：<b>{{ form.lanAuthExemptLoopback ? '已开' : '关' }}</b>
          </div>
          <el-button size="small" type="primary" plain @click="openNetworkTab">去网络设置改这几项</el-button>
        </div>
      </el-tab-pane>

      <!-- ------------------------------------------------------------ -->
      <el-tab-pane label="测试" name="test">
        <div class="cp-section">测试参数</div>
        <el-form class="cp-form" label-width="120px">
          <el-row :gutter="14">
            <el-col :span="12">
              <el-form-item label="TCP 超时">
                <el-input v-model="form.tcpTestTimeoutMs" type="number" style="width: 120px">
                  <template #append>ms</template>
                </el-input>
              </el-form-item>
            </el-col>
            <el-col :span="12">
              <el-form-item label="并发数">
                <el-input v-model="form.testConcurrency" type="number" style="width: 120px" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-form-item label="真连接地址">
            <el-input v-model="form.realTestUrl" placeholder="http://cp.cloudflare.com/generate_204" />
          </el-form-item>
          <el-form-item label="取样次数">
            <el-input v-model="form.realTestAttempts" type="number" style="width: 120px" />
            <el-tooltip content="取多次里的最小值：第 2 次起复用连接，量到的是隧道建好之后的往返；设为 1 只测冷连接" placement="top" :show-after="400"><span class="cp-tip-icon">?</span></el-tooltip>
          </el-form-item>
          <el-form-item label="测速地址">
            <el-input v-model="form.speedTestUrl" placeholder="https://cachefly.cachefly.net/100mb.test" />
          </el-form-item>
          <el-form-item label="测速时长">
            <el-input v-model="form.speedTestSeconds" type="number" style="width: 120px">
              <template #append>秒</template>
            </el-input>
            <el-tooltip content="每个节点最多测几秒：到点就主动断开，慢链路不会无限等下去" placement="top" :show-after="400"><span class="cp-tip-icon">?</span></el-tooltip>
          </el-form-item>
          <el-form-item label="测速流量上限">
            <el-input v-model="form.speedTestMaxMiB" type="number" style="width: 120px">
              <template #append>MiB</template>
            </el-input>
            <el-tooltip content="每个节点最多下载多少 MB：到量就提前停（用 Range 请求，对端只发这么多）。按流量计费的订阅靠它控成本，调到很大就等于不限量" placement="top" :show-after="400"><span class="cp-tip-icon">?</span></el-tooltip>
          </el-form-item>
          <div class="cp-hint" style="margin-top: 6px">
            测速同时受这两道闸门约束，谁先到谁先停：时长兜住慢链路，流量上限兜住快链路
            （默认 20 MiB ≈ 参考客户端一份 50 MB 测速文件的四成）。
          </div>
        </el-form>
        <el-tooltip content="真连接延迟：走完整链路请求一个极小的 204 页面，最接近实际体验。TCP 延迟：只做一次 TCP 握手、不经代理，用来快速筛掉不可达节点" placement="top" :show-after="400"><span class="cp-tip-icon">?</span></el-tooltip>
      </el-tab-pane>

      <!-- ------------------------------------------------------------ -->
      <!-- 「订阅」页签在 T2.4 并进了「运行与界面」：那里原本只有一项下载 UA，
           单独占一个页签等于让"改个 UA"要翻两次。旧名 'subscribe' 仍走
           overview.settingsTab() 映射到 appearance，自测入口与旧调用点不会落空。 -->

      <!-- ------------------------------------------------------------ -->
      <el-tab-pane label="域名分流" name="rules">
        <div class="cp-section">
          分流端口
          <el-tooltip
            content="给「域名分流」单独开的一个本地端口（SOCKS5 + HTTP）。从它进来的连接按下面的规则表决定直连还是走某个节点。填 0 表示关闭。它只影响这个口：每节点端口与「全局节点端口」仍然是「连哪个口就走哪个节点」，规则不会改写它们。"
            placement="top"
            :show-after="400"
          >
            <span class="cp-tip-icon">?</span>
          </el-tooltip>
        </div>
        <el-form class="cp-form" label-width="96px">
          <el-row :gutter="14">
            <el-col :span="9">
              <el-form-item label="端口">
                <el-input v-model="form.rulePort" type="number" placeholder="0 = 关闭" />
              </el-form-item>
            </el-col>
            <el-col :span="15">
              <el-form-item label="默认动作" label-width="82px">
                <el-select v-model="form.ruleDefaultAction" style="width: 100%">
                  <el-option label="直连" value="" />
                  <el-option
                    v-for="o in ruleActionOptions.filter((x) => x.value !== 'direct')"
                    :key="o.value"
                    :label="o.label"
                    :value="o.value"
                  />
                </el-select>
                <el-tooltip
                  content="所有规则都没命中时走哪儿。默认是直连（与主流实现一致）：还没配规则时，分流端口的表现应该和「直接连」一样。改成某个节点之后，**所有不命中的流量**都会从那里出去。"
                  placement="top"
                  :show-after="400"
                >
                  <span class="cp-tip-icon">?</span>
                </el-tooltip>
              </el-form-item>
            </el-col>
          </el-row>
          <el-row :gutter="14">
            <el-col :span="9">
              <el-form-item label="仅本机监听">
                <el-switch v-model="form.rulePortLocalOnly" :disabled="!form.rulePort" />
                <el-tooltip
                  content="勾上后分流端口只绑 127.0.0.1：不管「允许局域网」开不开，局域网设备都连不上它，也就永远不需要给它配账密。适合「只在本机给浏览器/命令行用分流」的场景。"
                  placement="top"
                  :show-after="400"
                >
                  <span class="cp-tip-icon">?</span>
                </el-tooltip>
              </el-form-item>
            </el-col>
            <el-col :span="15">
              <div class="cp-hint" style="padding-top: 4px">
                开启「允许局域网」且未开免密、又想让别的设备用分流口时，才需要下面两项。
              </div>
            </el-col>
          </el-row>
          <el-row :gutter="14">
            <el-col :span="9">
              <el-form-item label="用户名">
                <el-input
                  v-model="form.ruleListenUsername"
                  :disabled="!form.rulePort || form.rulePortLocalOnly"
                  placeholder="留空 = 免密"
                />
              </el-form-item>
            </el-col>
            <el-col :span="15">
              <el-form-item label="密码" label-width="82px">
                <el-input
                  v-model="form.ruleListenPassword"
                  type="password"
                  show-password
                  :disabled="!form.rulePort || form.rulePortLocalOnly"
                  placeholder="两项都填才算配齐"
                />
              </el-form-item>
            </el-col>
          </el-row>
          <div class="cp-hint">
            <template v-if="!form.rulePort">分流端口为 0：规则不生效，没有任何监听。</template>
            <template v-else-if="rulesPortStatus?.running">
              正在监听 {{ rulesPortStatus.addr }} · 已启用 {{ rulesPortStatus.ruleCount }} 条规则 ·
              用到 {{ rulesPortStatus.exitCount }} 个出口 · 默认走
              {{ rulesPortStatus.defaultAction === 'direct' ? '直连' : ruleActionLabel(rulesPortStatus.defaultAction) }}
            </template>
            <template v-else>未在监听：{{ rulesPortStatus?.error || '保存后开始监听' }}</template>
          </div>
        </el-form>

        <div class="cp-section">
          规则（自上而下，首个命中）
          <el-tooltip
            content="域名匹配不区分大小写。顺序敏感：先从第一条开始试，命中即停 —— 所以把更具体的规则放在更靠前的行。拖动左侧抓手可以调整顺序；也可以键盘操作行尾的上移 / 下移按钮。"
            placement="top"
            :show-after="400"
          >
            <span class="cp-tip-icon">?</span>
          </el-tooltip>
          <el-button size="small" type="primary" plain @click="addRule">添加规则</el-button>
        </div>

        <div ref="ruleListRef" class="cp-rule-list" @pointerdown.capture="onRuleAnyPointerDown">
          <div
            v-for="(r, i) in form.rules"
            :key="r.id"
            class="cp-rule-row"
            :class="{ 'is-dragging': draggingRuleId === r.id, 'is-off': r.enabled === false }"
            :data-rule-id="r.id"
          >
            <span
              class="cp-rule-grip"
              :title="`按住拖动可调整顺序（第 ${i + 1} 条）`"
              @pointerdown.stop="startRuleDrag(r.id, $event)"
              @click="onRuleHandleClick"
            >
              <el-icon><Rank /></el-icon>
            </span>
            <span class="cp-rule-seq">{{ i + 1 }}</span>
            <el-select v-model="r.type" size="small" style="width: 118px">
              <el-option v-for="o in ruleTypeOptions" :key="o.value" :label="o.label" :value="o.value" />
            </el-select>
            <el-input
              v-model="r.value"
              size="small"
              style="flex: 1"
              :placeholder="r.type === 'domain-keyword' ? '例如 google' : '例如 example.com'"
            />
            <span class="cp-rule-arrow">→</span>
            <el-select v-model="r.action" size="small" style="width: 176px">
              <el-option v-for="o in ruleActionOptions" :key="o.value" :label="o.label" :value="o.value" />
            </el-select>
            <el-tooltip :content="r.enabled === false ? '已停用（保留在配置里，但不参与匹配）' : '启用中'" placement="top" :show-after="400">
              <el-switch v-model="r.enabled" size="small" />
            </el-tooltip>
            <el-button
              link
              size="small"
              :icon="ArrowUp"
              :disabled="i === 0"
              title="上移"
              @click="moveRuleBy(r.id, -1)"
            />
            <el-button
              link
              size="small"
              :icon="ArrowDown"
              :disabled="i === form.rules.length - 1"
              title="下移"
              @click="moveRuleBy(r.id, 1)"
            />
            <el-button link size="small" type="danger" @click="removeRule(r.id)">删除</el-button>
          </div>
          <div v-if="!form.rules.length" class="cp-rule-empty">
            还没有规则。分流端口上的所有连接都会走「默认动作」（现在是
            {{ form.ruleDefaultAction ? ruleActionLabel(form.ruleDefaultAction) : '直连' }}）。
          </div>
        </div>

        <div class="cp-hint" style="margin-top: 10px">
          规则只在「分流端口」上生效：节点自己的端口、「全局节点端口」的出口完全不受影响。
          动作选「直连」时流量从本机 IP 出去，日志与连接里都能看到「直连」两个字 —— 本程序绝不静默直连。
        </div>
        <div class="cp-hint" style="margin-top: 6px">
          本期只按域名分流；DNS 分流（国内域名用国内 DNS）与进程 / 应用分流不在本期。
        </div>
      </el-tab-pane>

      <!-- ------------------------------------------------------------ -->
      <el-tab-pane label="运行与界面" name="appearance">
        <div class="cp-section">运行</div>
        <el-form class="cp-form" label-width="140px">
          <el-form-item label="启动时自动激活">
            <el-switch v-model="form.autoActivateOnLaunch" />
            
          </el-form-item>
          <!-- 「代理内核」开关已删除：sing-box 摘除后只剩 mihomo 一个内核，
               没有第二个可选，留着只会让人以为还能切（理由见
               docs/MIHOMO_MIGRATION.md 的结项报告）。 -->
        </el-form>

        <!-- 订阅下载 UA：从被合并掉的「订阅」页签搬过来，跟"怎么下载订阅"放在一起 -->
        <div class="cp-section">订阅下载</div>
        <el-form class="cp-form" label-width="140px">
          <el-form-item label="下载 User-Agent">
            <el-input v-model="form.subscriptionUserAgent" placeholder="clash.meta/mihomo-1.19.32" />
            <el-tooltip
              content="机场按它决定给你什么格式、甚至给哪些节点：同一家机场，clash 系 UA 拿到的是含 hysteria2 的超集，v2ray 系 UA 只给一部分；UA 里含 clash 还是拿到流量/到期响应头的前提。导入后发现节点明显偏少时，换成别家客户端在用的 UA（例如 clash-verge/v1.6.0）通常就正常了"
              placement="top"
              :show-after="400"
            ><span class="cp-tip-icon">?</span></el-tooltip>
          </el-form-item>
        </el-form>
        <div class="cp-hint">
          这是全局默认值；每条订阅还可以在「订阅管理」里单独覆盖。
        </div>

        <div class="cp-section">界面</div>
        <el-form class="cp-form" label-width="140px">
          <el-form-item label="主题">
            <el-radio-group v-model="form.theme">
              <el-radio-button v-for="t in themeOptions" :key="t.value" :value="t.value">
                {{ t.label }}
              </el-radio-button>
            </el-radio-group>
          </el-form-item>
          <el-form-item label="通知停留时长">
            <el-input v-model="form.notificationDurationMs" type="number" style="width: 120px">
              <template #append>ms</template>
            </el-input>
          </el-form-item>
          <el-form-item label="日志保留行数">
            <el-input v-model="form.logLines" type="number" style="width: 120px" />
          </el-form-item>
          <!-- 日志文件上限：与上面那条（内存里保留多少行）是两件事，
               所以紧跟在一起放，都在「界面」这组的日志相关字段里。 -->
          <el-form-item label="日志文件上限">
            <el-select v-model="form.logMaxMiB" style="width: 120px">
              <el-option v-for="o in logMaxOptions" :key="o.value" :label="o.label" :value="o.value" />
            </el-select>
            <el-tooltip
              content="磁盘上的日志文件超过这个总量就轮转并删掉最旧的；选「不清理」则只增不减"
              placement="top"
              :show-after="400"
            ><span class="cp-tip-icon">?</span></el-tooltip>
          </el-form-item>
          <!-- 日志文件就在数据目录里，所以复用 openDataDir，不为这一件事新开一个后端方法 -->
          <el-form-item label=" ">
            <div style="display: flex; gap: 8px; flex-wrap: wrap">
              <el-button :icon="Folder" @click="openPath(api.openDataDir, '日志所在目录')">
                打开日志所在目录
              </el-button>
              <!-- 改完行数/上限想马上看效果，不该再让用户去底部栏找一遍 -->
              <el-button :icon="RefreshRight" @click="openLiveLogs">查看实时日志</el-button>
            </div>
          </el-form-item>
        </el-form>
      </el-tab-pane>

      <!-- ------------------------------------------------------------ -->
      <el-tab-pane label="快捷键" name="shortcut">
        <div class="cp-section">全局快捷键</div>
        <div class="cp-hint" style="margin-bottom: 12px">在任何程序里都有效，不用先切回本程序</div>

        <div class="cp-shortcut-row" v-for="sc in shortcutRows" :key="sc.key">
          <el-tooltip :content="sc.hint" placement="top" :show-after="400">
            <span class="cp-shortcut-label">{{ sc.label }}</span>
          </el-tooltip>
          <div
            class="cp-shortcut-input"
            :class="{ recording: recording === sc.key }"
            tabindex="0"
            @click="startRecord(sc.key, $event)"
            @keydown="onRecordKey"
          >
            <template v-if="recording === sc.key">请点击键盘两个以上组合键进行记录…</template>
            <template v-else-if="form[sc.key] === 'none'">未启用（点击可重新设置）</template>
            <template v-else>{{ form[sc.key] || '（未设置）' }}</template>
          </div>
          <el-button
            v-if="form[sc.key] && form[sc.key] !== 'none'"
            link
            size="small"
            @click="clearShortcut(sc.key)"
          >
            清除
          </el-button>
        </div>

        <div class="cp-hint" style="margin-top: 12px">
          <code>Ctrl+Alt+A</code> 被微信 / QQ 截图占用，故默认用 <code>Ctrl+Alt+Shift+A</code>
        </div>
      </el-tab-pane>

      <!-- ------------------------------------------------------------ -->
      <el-tab-pane label="关于" name="about">
        <div class="cp-section">PicoHop</div>
        <el-descriptions :column="1" border size="small">
          <el-descriptions-item label="版本">{{ meta.version || 'dev' }}</el-descriptions-item>
          <el-descriptions-item label="内嵌引擎">
            <span class="cp-ok-text">
              mihomo（唯一内核），支持 VMess、VLESS+Reality、Shadowsocks、Trojan、Hysteria2
            </span>
          </el-descriptions-item>
          <el-descriptions-item label="开机自启动">
            <span>不注册（本程序不会开机自启）</span>
          </el-descriptions-item>
          <el-descriptions-item label="配置文件">
            <span class="cp-mono cp-selectable">{{ meta.configPath }}</span>
          </el-descriptions-item>
          <el-descriptions-item label="数据目录">
            <span class="cp-mono cp-selectable">{{ meta.dataDir }}</span>
          </el-descriptions-item>
        </el-descriptions>

        <div style="display: flex; gap: 8px; margin-top: 14px">
          <el-button :icon="Folder" @click="openPath(api.openDataDir, '数据目录')">打开数据目录</el-button>
          <el-button :icon="Folder" @click="openPath(api.openConfigFile, '配置文件')">定位配置文件</el-button>
          <el-button :icon="Folder" @click="openPath(api.openLogFile, '日志文件')">定位日志文件</el-button>
        </div>

        <div class="cp-hint" style="margin-top: 14px">
          本程序是纯用户态实现：不改系统路由表、不装驱动、不需要管理员权限，
          也因此不会注册任何开机自启动项。
        </div>
      </el-tab-pane>
    </el-tabs>

    <template #footer>
      <el-button :icon="RefreshRight" @click="resetAll">恢复默认设置</el-button>
      <div class="cp-spacer" />
      <el-button type="warning" @click="ui.settingsDialog = false">取消</el-button>
      <el-button type="primary" :loading="saving" @click="save">保存</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
/* 快捷键录制行：标签 / 录制框 / 清除 / 说明 */
.cp-shortcut-row {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 10px;
}
.cp-shortcut-label {
  width: 168px;
  flex: 0 0 auto;
  color: var(--cp-text-2);
  font-size: 13px;
}
.cp-shortcut-input {
  width: 220px;
  flex: 0 0 auto;
  height: 32px;
  line-height: 30px;
  padding: 0 10px;
  border: 1px solid var(--cp-border-strong);
  border-radius: var(--cp-radius-sm);
  background: var(--cp-panel-2);
  font-family: Consolas, monospace;
  font-size: 12.5px;
  color: var(--cp-text);
  cursor: pointer;
  outline: none;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
}
.cp-shortcut-input:hover {
  border-color: var(--cp-brand);
}
.cp-shortcut-input:focus,
.cp-shortcut-input.recording {
  border-color: var(--cp-brand);
  box-shadow: 0 0 0 2px var(--cp-brand-soft);
  color: var(--cp-brand);
}

/* ---------------------------------------------------------------------------
 * 域名分流：规则列表
 *
 * 交互与表格里的节点行拖拽是同一套（3px 门槛 / 悬停抓手 / 插入指示线 /
 * 拖完吞 click，判定在 src/ruledrag.js）。这里只写它需要的样式。
 * ------------------------------------------------------------------------ */
.cp-rule-list {
  max-height: 300px;
  overflow-y: auto;
  padding: 2px 2px 4px;
}
.cp-rule-row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 5px 6px;
  border: 1px solid transparent;
  border-radius: var(--cp-radius-sm);
}
.cp-rule-row:hover {
  background: var(--cp-panel-2);
}
/* 停用的规则整行压暗：一眼看得出"它还在配置里，但不参与匹配" */
.cp-rule-row.is-off {
  opacity: 0.55;
}
.cp-rule-row.is-dragging {
  background: var(--cp-brand-soft);
  border-color: var(--cp-brand);
}
.cp-rule-grip {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 22px;
  color: var(--cp-text-3);
  cursor: grab;
  /* 抓手不该能被选中：按住拖动时选中文字会让整行变蓝 */
  user-select: none;
}
.cp-rule-grip:hover {
  color: var(--cp-brand);
}
.cp-rule-row.is-dragging .cp-rule-grip {
  cursor: grabbing;
}
.cp-rule-seq {
  flex: 0 0 auto;
  width: 16px;
  text-align: right;
  color: var(--cp-text-3);
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
}
.cp-rule-arrow {
  flex: 0 0 auto;
  color: var(--cp-text-3);
}
.cp-rule-empty {
  padding: 14px 8px;
  color: var(--cp-text-3);
  font-size: 11.5px;
  line-height: 1.6;
}
/* 「本地监听已搬家」那条：不再是冷冰冰一句跳转，而是"当前是什么状态 + 一键过去"。
   b 用等宽数字与正文同色，避免看起来像可点链接（可点的是右边那颗按钮）。 */
.cp-moved-status {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}
.cp-moved-line {
  font-size: 12px;
  color: var(--cp-text-2);
  line-height: 1.7;
}
.cp-moved-line b {
  color: var(--cp-text-1, var(--cp-text-2));
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}
.cp-moved-sep {
  color: var(--cp-text-3);
  margin: 0 4px;
}
</style>

<!--
  拖动时的插入指示线是**挂在 document.body 上**的（与表格那边一样）：
  它必须能画到列表容器之外（拖到列表边缘时那一条线要横贯整个列表宽度），
  而 scoped 样式管不到动态创建的节点，所以这一段必须是全局的。
-->
<style>
.cp-rule-dropline {
  position: fixed;
  display: none;
  height: 2px;
  background: var(--cp-brand);
  box-shadow: 0 0 6px var(--cp-brand-soft);
  pointer-events: none; /* 别抢拖动中的指针事件 */
  z-index: 4000;
}
</style>