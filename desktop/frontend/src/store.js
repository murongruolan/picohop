/**
 * 全局状态（Pinia）。
 *
 * 后端每秒推一次 stats 事件，这里做**去抖合并**：无论多少事件，
 * 最多每 700ms 真正向后端要一次节点列表，避免事件风暴把 IPC 打满。
 */
import { defineStore } from 'pinia'
import api, { notify, subscribeAll } from './api'
import { applyEditorContext } from './floateditor.mjs'
import {
  DEFAULT_VISIBLE,
  DEFAULT_ORDER,
  ALL_COLUMNS,
  MIN_COL_WIDTH,
  MAX_COL_WIDTH,
  normalizeColumnOrder,
} from './columns'
import { fitColumnWidths } from './columnfit'
// 分组判据（手动节点可以让用户自己选分组；订阅节点跟着订阅走）收在 nodegroup.js 里，
// 列表归堆、对话框的下拉、右键菜单的「移到分组」三处共用同一份实现。
//
// 【为什么这里要 import 一个本地别名】下面那行 `export { … as GROUP_MANUAL } from
// './nodegroup'` 只是**再导出**，它不会在本模块里建一个叫 GROUP_MANUAL 的本地绑定 ——
// 在本文件里引用它会直接 ReferenceError（真踩过：确认弹窗那条路上炸了，
// 而纯函数单测全绿）。所以本地一律用这个名字，再导出那行原样留着给别的模块用。
import { nodeGroupKey, MANUAL_GROUP_ID as GROUP_MANUAL } from './nodegroup'
// 拖拽排序 / 拖到别的分组的判定（含"这次要不要弹提取确认"）收在 nodedrag.js 里，
// 与 NodeTable、编辑对话框共用同一份实现（判据写在组件里就只能靠真机点出来）。
import { confirmSubExtraction } from './nodedrag'
// 行级视觉状态（悬停高亮 / Shift 范围选择）一律按**行身份**判定，不按下标：
// 判据与理由收在 rowidentity.js（详见那里的说明）。
import { shiftRangeIds } from './rowidentity'

const editorRequests = new WeakMap()
const LS_COLUMNS = 'cp.visibleColumns'
const LS_COL_ORDER = 'cp.columnOrder'
const LS_COL_WIDTHS = 'cp.columnWidths'
const LS_THEME = 'cp.theme'
const LS_STATUS = 'cp.statusFilter'
// 订阅分组的展开状态与列表滚动位置：属于**界面状态**，不进配置文件
// （配置是"用户意图"，而这些是"这次看到哪儿了"，跟着机器走更合适）。
const LS_OPEN_GROUPS = 'cp.openGroups'
const LS_LIST_SCROLL = 'cp.listScrollTop'

/**
 * "手动节点"那一组的固定 ID。
 *
 * 判据与它的取值都搬到了 nodegroup.js（列表归堆、对话框下拉、右键菜单三处共用），
 * 这里保留这个名字再导出一次，别的模块照旧从 store 引用即可。
 */
export { MANUAL_GROUP_ID as GROUP_MANUAL } from './nodegroup'

/**
 * 展开的组里**默认只渲染**这么多个节点。
 *
 * 【为什么要有这个上限】实测真实机场一份订阅有 1559 个节点；全渲染出来，
 * 打开一组要卡上好几秒。默认先给前 200 个，用户真要看全（或要在里面搜）时
 * 再点组头那句"显示全部 N 个"。
 */
export const GROUP_LIMIT = 200

function loadOpenGroups() {
  try {
    const raw = localStorage.getItem(LS_OPEN_GROUPS)
    const list = raw ? JSON.parse(raw) : []
    return Array.isArray(list) ? list.filter((x) => typeof x === 'string') : []
  } catch {
    return []
  }
}

function loadListScrollTop() {
  const n = Number(localStorage.getItem(LS_LIST_SCROLL) || 0)
  return Number.isFinite(n) && n > 0 ? n : 0
}

function writeOpenGroups(list) {
  try {
    localStorage.setItem(LS_OPEN_GROUPS, JSON.stringify(list))
  } catch {
    /* 隐私模式下写不了，忽略 */
  }
}

function writeListScrollTop(top) {
  try {
    localStorage.setItem(LS_LIST_SCROLL, String(Math.max(0, Math.round(top || 0))))
  } catch {
    /* 同上 */
  }
}

function loadVisibleColumns() {
  try {
    const raw = localStorage.getItem(LS_COLUMNS)
    if (!raw) return [...DEFAULT_VISIBLE]
    const list = JSON.parse(raw)
    const valid = list.filter((k) => ALL_COLUMNS.some((c) => c.key === k))
    return valid.length ? valid : [...DEFAULT_VISIBLE]
  } catch {
    return [...DEFAULT_VISIBLE]
  }
}

/**
 * 用户拖出来的列顺序（含全部列，不只是当前显示的）。
 *
 * 【为什么不复用 visibleColumns 的顺序】"显示哪些列"和"按什么顺序显示"是两件事。
 * 只显示 5 列的人后来又勾上两列，这两列应该回到它们原本的位置附近，而不是因为
 * "不在这份顺序表里"被当成新列扔到最右边。所以顺序表永远是一份**完整排列**，
 * 显示与否照旧由 visibleColumns 过滤。
 *
 * 存进去的内容必须先过 normalizeColumnOrder：目录增删过列时它会补齐/丢弃，
 * 读回来的东西再脏也只是回落到一份可用顺序（不会崩、不会少列）。
 */
function loadColumnOrder() {
  try {
    const raw = localStorage.getItem(LS_COL_ORDER)
    if (!raw) return [...DEFAULT_ORDER]
    const list = JSON.parse(raw)
    if (!Array.isArray(list) || !list.length) return [...DEFAULT_ORDER]
    return normalizeColumnOrder(list)
  } catch {
    return [...DEFAULT_ORDER]
  }
}

/**
 * 用户拖拽过的列宽。
 *
 * 只记"用户改过的"，没改过的列仍然用列定义里的默认值 ——
 * 这样以后调整默认宽度时，没动过列宽的人能跟着变好。
 */
function loadColumnWidths() {
  try {
    const raw = localStorage.getItem(LS_COL_WIDTHS)
    if (!raw) return {}
    const obj = JSON.parse(raw)
    const out = {}
    for (const [k, v] of Object.entries(obj || {})) {
      const n = Number(v)
      if (k !== 'protocol' && ALL_COLUMNS.some((c) => c.key === k) && Number.isFinite(n)) {
        out[k] = Math.min(MAX_COL_WIDTH, Math.max(MIN_COL_WIDTH, Math.round(n)))
      }
    }
    return out
  } catch {
    return {}
  }
}

export const useStore = defineStore('cp', {
  state: () => ({
    ready: false,
    editorSession: '',
    /**
     * settingsLoaded 表示 store.settings 里装的是**从后端读回来的真实配置**，
     * 而不是"还没加载完时的空对象"。
     *
     * 【为什么需要这个标记】设置是异步加载的（App.vue 的 onMounted 里 await init()），
     * 而界面在加载完之前就能点。凡是"改设置并写回"的地方都必须以它为门闩，
     * 否则会把一份残缺的（其余字段全是零值）设置对象写回配置 —— 那就是"自我擦除"。
     */
    settingsLoaded: false,
    nodes: [],
    summary: {},
    meta: {},
    settings: {},
    front: {},
    logs: [],
    // 网络日志（sing-box 连接流水）与它的拉取游标。
    // 游标只增不减：后端序号单调递增，回退会把清空前的日志又拉回来。
    netLogs: [],
    netSeq: 0,

    // 筛选
    searchText: '',
    searchApplied: '',
    statusFilter: localStorage.getItem(LS_STATUS) || 'all',
    visibleColumns: loadVisibleColumns(),
    columnOrder: loadColumnOrder(),
    columnWidths: loadColumnWidths(),
    /**
     * 自适应算出来的列宽（见 columnfit.js 与 NodeTable 的 columnFit）。
     *
     * 刻意**不落盘**：它是"这台机器这次窗口多宽"的产物，不是用户意图。
     * 落盘会造成两种坏结果 —— 换台电脑打开还是用旧宽度（正是要修的"首次打开"问题），
     * 或者把自动宽度混进 cp.columnWidths 里，于是下次启动被当成"用户自定义"而不再自适应。
     */
    autoColumnWidths: {},

    // 选择
    selectedIds: [],
    /**
     * 范围选择的锚点 —— 存的是**节点 id**，不是下标。
     *
     * 名字沿用 anchorIndex 是为了不改动别处的引用；但取值语义已经变了：
     * 空串 = 还没有锚点。改用下标会随分组展开/收起、筛选变化而失效，
     * 让 Shift 选中另一个分组里的行（见 selectRow 的说明）。
     */
    anchorIndex: '',

    // 测试
    testing: false,
    testKind: '',
    testingIds: [],

    // 界面
    theme: localStorage.getItem(LS_THEME) || 'system',

    // 圈选
    scanning: false,

    // ---- 订阅（分组列表）----
    /** 订阅列表（后端 GetSubscriptions，含节点数/未分配/已下架计数）。 */
    subscriptions: [],
    /** 展开的分组 ID；默认**全折叠**（1559 个节点全展开等于自杀）。 */
    openGroups: loadOpenGroups(),
    /** 点过"显示全部"的组（默认每组只渲染 GROUP_LIMIT 个）。 */
    groupShowAll: [],
    /** 上次的列表滚动位置（下次打开回到原处）。 */
    listScrollTop: loadListScrollTop(),
    /** 正在更新的订阅 ID（组头的更新按钮转圈用）。 */
    refreshingSubs: [],
  }),

  getters: {
    /** 应用搜索 + 状态筛选后的节点。 */
    visibleNodes(state) {
      const kw = (state.searchApplied || '').trim().toLowerCase()
      return state.nodes.filter((n) => {
        if (state.statusFilter === 'active' && n.state !== 'running') return false
        if (state.statusFilter === 'inactive' && n.state === 'running') return false
        if (!kw) return true
        return String(n.name || '').toLowerCase().includes(kw)
      })
    },

    /** 选中的节点对象。 */
    selectedNodes(state) {
      const set = new Set(state.selectedIds)
      return state.nodes.filter((n) => set.has(n.id))
    },

    runningCount(state) {
      return state.nodes.filter((n) => n.state === 'running').length
    },

    /**
     * 按订阅把节点分成组，最后再加上「手动节点」那一组。
     *
     * 【为什么分组在前端算】分组本质只是"按 subId 归堆"+一点显示信息。放在前端，
     * 筛选（搜索/状态）会天然跟着走 —— 用户搜"香港"时组头显示的计数就是命中的个数，
     * 不会出现"组头写着 40 个、点开只有 3 个"的错乱。
     *
     * 顺序（方案 A 的约定）：手动节点在最前（它是用户自己建的、找它最频繁），
     * 然后按后端给的 Sort 排各条订阅。
     */
    nodeGroups(state) {
      const groups = []
      const byId = new Map()

      const manual = {
        id: GROUP_MANUAL,
        name: '手动节点',
        isManual: true,
        sub: null,
        total: 0,
        nodes: [],
      }
      groups.push(manual)
      byId.set(GROUP_MANUAL, manual)

      for (const s of state.subscriptions || []) {
        const sub = s.subscription || {}
        const g = {
          id: sub.id,
          name: sub.name || '订阅',
          isManual: false,
          sub: s,
          total: 0,
          nodes: [],
        }
        groups.push(g)
        byId.set(g.id, g)
      }

      for (const n of state.nodes) {
        const key = nodeGroupKey(n)
        let g = byId.get(key)
        if (!g) {
          // 订阅记录还没拉到（或已被删）：按节点自带的分组名临时建一组，
          // 别让这些节点在界面上凭空消失。
          g = { id: key, name: n.groupName || n.subName || '订阅', isManual: false, sub: null, total: 0, nodes: [] }
          groups.push(g)
          byId.set(key, g)
        }
        g.total++
      }
      for (const n of state.visibleNodes) {
        const g = byId.get(nodeGroupKey(n))
        if (g) g.nodes.push(n)
      }
      return groups
    },

    /**
     * 表格真正渲染的行：组行 +（已展开组里的）节点行。
     *
     * 【折叠的组为什么一个节点行都不渲染】el-table 的树形模式只在行处于"展开"状态时
     * 才把 children 放进 DOM。所以默认全折叠时，1559 个节点也只有十来个组行在页面上 ——
     * 这才是长列表不卡的根本原因，不是靠分页装出来的。
     */
    tableRows(state) {
      const open = new Set(state.openGroups)
      const filtering = !!(state.searchApplied || '').trim() || state.statusFilter !== 'all'
      const rows = []
      for (const g of this.nodeGroups) {
        // 空组别占地方：手动组没节点就整组不显示（那时应该是"还没有任何节点"的空态）；
        // 订阅组在筛选态下没命中就先藏起来，免得用户搜一个词还要滚过一堆空组。
        if (g.isManual && g.nodes.length === 0) continue
        if (!g.isManual && filtering && g.nodes.length === 0) continue
        const isOpen = open.has(g.id)
        const showAll = state.groupShowAll.includes(g.id)
        const children = isOpen ? (showAll ? g.nodes : g.nodes.slice(0, GROUP_LIMIT)) : []
        rows.push({
          id: `g:${g.id}`,
          __group: true,
          group: g,
          children,
          hiddenCount: isOpen && !showAll ? Math.max(0, g.nodes.length - children.length) : 0,
        })
      }
      return rows
    },
  },

  actions: {
    refreshEditorContext() {
      if (!this.editorSession) return Promise.reject(new Error('编辑窗口会话无效'))
      if (editorRequests.has(this)) return editorRequests.get(this)
      const request = api.getFloatContext(this.editorSession)
        .then((context) => applyEditorContext(this, context))
        .finally(() => editorRequests.delete(this))
      editorRequests.set(this, request)
      return request
    },
    // -----------------------------------------------------------------
    // 初始化
    // -----------------------------------------------------------------
    async init() {
      try {
        this.meta = await api.getMeta()
        this.settings = (await api.getSettings()) || {}
        // 【置位必须紧跟赋值】置位之后"写设置"这条路才算打开；
        // 之前写入的都会被认为"这不是完整配置"而拒绝（见 BottomPanel.persist）。
        this.settingsLoaded = true
        this.front = await api.getFront()
        await this.refreshSubscriptions()
        // 主题以**配置文件**为准（localStorage 只是缓存）：
        // 这样直接改 config.json 换主题也能生效，清了浏览器数据也不会丢。
        if (this.settings?.theme) this.theme = this.settings.theme
        await this.refresh()
        this.applyTheme()
        this.ready = true
      } catch (e) {
        console.error(e)
        notify('error', '初始化失败', String(e?.message || e))
      }
    },

    /** 注册后端事件。返回取消函数。 */
    bindEvents() {
      return subscribeAll({
        log: () => this.markLogDirty(),
        nodes: () => this.scheduleRefresh(),
        stats: () => {
          if (!globalThis.document?.hidden) this.scheduleRefresh()
        },
        // testDone 的文本是 "<节点 id>\0<测试种类>"（见 internal/app/test.go 的
        // updateTest）。**必须把那个 id 用起来**，否则多选测试时界面要等整批
        // 测完才更新 —— 原因见 onTestDone。
        testDone: (text) => this.onTestDone(text),
        // 订阅本身变了（增删/改名/更新完成后的元信息）：只重拉订阅表，不重画节点列表。
        subscriptions: () => this.refreshSubscriptions(),
      })
    },

    /**
     * 去抖刷新：把一秒内的多次事件合并成一次真正拉取。
     */
    scheduleRefresh(immediate = false) {
      if (immediate) {
        this.refresh()
        return
      }
      if (this._pending) return
      this._pending = setTimeout(() => {
        this._pending = null
        if (!globalThis.document?.hidden) this.refresh()
      }, 700)
    },

    /**
     * 一个节点的某项测试刚出结果（后端逐条广播，见 internal/app/test.go 的 updateTest）。
     *
     * 【为什么必须在这里把这一行从 testingIds 里摘掉】
     * 单元格显示"转圈"还是"数值"只由两件事决定：整批还在不在测（store.testing）、
     * 这一行还在不在 testingIds 里（见 isRowTesting 与 NodeCell.vue）。而 testingIds
     * 是在 actions.runTest 里把**整批**一次性写进去的，批次不结束它就一直不变 ——
     * 于是先测完的那些行，哪怕后端早就把延迟/速度写回、store.nodes 里已经是新值，
     * 界面上也仍然是一个转圈图标：使用者看到的就是"要等全部测完才更新结果"。
     * 后端在这个事件里本来就说了是**哪个节点**测完了，这里把它用掉：摘掉这一行，
     * 转圈立刻让位给数值。
     *
     * 【为什么不给单行再发一个"轻量事件"，而是继续整表刷新一次】
     * 数值本来就在节点列表那一份数据里（refresh 取回的 NodeView 已含延迟、速度、
     * 失败原因、出口 IP）。真正挡住它的从来不是"数据没拉到"，而是这一行的"测试中"
     * 判定；再引入一条"只带一行"的数据来源，等于让同一份节点状态有两个来源，
     * 反而更容易出现"表格里的值和别处显示的值不一致"。所以这里只修"这一行什么时候
     * 不再算测试中"，数据仍旧走既有的一条路。
     *
     * 【为什么这一次刷新不能进去抖】
     * 去抖（700ms）是给每秒一次的 stats 事件准备的重活合并，用它会让"测完一个更新
     * 一个"退化成一秒一批 —— 那正是要修的现象。逐条结果走立刻刷新，可见延迟因此
     * 只等于一次拉取的往返，与整批还要跑多久无关。
     *
     * 【批次结束时不必再清 testingIds】摘掉的是"已经出结果的行"，剩下没摘的（例如
     * 被"停止"打断、根本没跑的行）不会一直转圈：isRowTesting 还要求 store.testing
     * 为真，而批次一结束 refresh 就会把它置回 false。
     */
    onTestDone(text) {
      const id = String(text ?? '').split('\u0000')[0]
      if (id && this.testingIds.includes(id)) {
        this.testingIds = this.testingIds.filter((x) => x !== id)
      }
      this.scheduleRefresh(true)
    },

    /**
     * 某一行此刻是不是"正在被测试"（决定单元格显示转圈还是数值）。
     *
     * 【为什么抽成一个方法】这个判据以前写在 NodeCell.vue 里，于是"什么时候显示
     * 转圈"只存在于模板中，测试没法直接验它，只能复制一份表达式 —— 而复制出来的
     * 那份一旦与模板走偏，测试就是假绿。现在模板与测试用的是同一处。
     *
     * 测试种类也要对得上：测速中的行不该在「延迟」列转圈。
     */
    isRowTesting(id, kind) {
      return this.testing && this.testKind === kind && this.testingIds.includes(id)
    },

    async refresh() {
      if (this.editorSession) return this.refreshEditorContext()
      if (!this.ready && !this.meta?.version) {
        // init 还没跑完，等它
      }
      try {
        const [nodes, summary, testing, subs] = await Promise.all([
          api.getNodes(),
          api.getSummary(),
          api.isTesting(),
          // 订阅表也要一起刷：组头的「N 个未启用 / 已下架」是由它算的，
          // 只刷节点的话，激活一个节点后组头还显示旧的计数。
          api.getSubscriptions(),
        ])
        this.nodes = nodes || []
        this.summary = summary || {}
        this.subscriptions = subs || []
        this.testing = !!testing
        // 清理已经不存在的选中项
        const ids = new Set(this.nodes.map((n) => n.id))
        this.selectedIds = this.selectedIds.filter((id) => ids.has(id))
      } catch (e) {
        console.error('刷新失败', e)
      }
    },

    async markLogDirty() {
      this._logDirty = true
      // 【这里为什么不再顺手拉一次】以前是"日志抽屉开着就立刻拉"，那个抽屉已经删掉；
      // 现在唯一的日志视图是底部面板的日志页签，它自己在可见时按节拍拉（见 BottomPanel）。
      // 留一个"看得见才拉"的条件在这里，只会多一处不知道该跟谁对齐的分支。
    },

    async refreshLogs() {
      // 【世代号：清空之后，清空之前发出的那次拉取必须作废】
      //
      // 竞态是真实存在的：底部面板的日志页签每 2s 拉一次，用户点的"清空"完全可能正好
      // 落在那次请求的路上。响应回来时带着的是**清之前**的旧行，如果照写不误，
      // 界面就会在"清空"之后又被旧行填满 —— 表现为"点了清空，一秒后日志自己回来了"。
      // 只靠"clearLogs 先 await 后端"挡不住这一条：那解决的是"之后发的请求"，
      // 解决不了"之前发出去、现在才回来"的那一个。
      // 所以拉取前记下世代号，写回之前再核一次：清空会推进它，于是过期的响应被丢弃。
      const gen = this._logGen || 0
      try {
        const lines = (await api.getLogs()) || []
        if ((this._logGen || 0) === gen) this.logs = lines
      } catch {
        /* 忽略 */
      }
    },

    /**
     * 清空用户日志。
     *
     * 【为什么必须先 await 后端、再清前端数组】
     * 后端那份日志是"环 + 序号"的形态：只清前端数组的话，环里的旧行还在，
     * 下一次 GetLogs（底部面板日志页签每 2s 一次）会把它们**原样送回来** ——
     * 用户看到的就是"点了清空，两秒后旧日志全回来了"。
     * 先等后端清完再清前端，两个方向都不会被旧数据回填：
     *   - 清空之前已经发出去、还在路上的那次 GetLogs：由 _logGen 作废（见 refreshLogs）；
     *   - 清空之后发的请求：后端环已空，返回的就是空。
     * refreshLogs 是整体替换（`this.logs = ...`）而不是追加，所以也不存在
     * "旧行和新行合并"的问题。
     */
    async clearLogs() {
      try {
        await api.clearLogs()
      } catch (e) {
        // 后端清不掉（旧版本没有这个方法等）也要把界面清掉：
        // 留着用户点过"清空"却毫无反应，比"这次没清干净"更糟。
        console.error('清空日志失败', e)
      }
      // 推进世代号：让清空之前发出的那次拉取回来时自我作废，而不是把旧行写回来
      this._logGen = (this._logGen || 0) + 1
      this.logs = []
      // 清完把"有新日志"的脏标记收掉，免得刚清空又立刻触发一次拉取
      this._logDirty = false
    },

    // 网络日志：**游标式增量拉取**。日志每秒可能进来十几条，    // 每次都把整段重新传一遍是不可接受的。
    async refreshNetworkLogs() {
      try {
        const [lines, seq] = await api.getNetworkLogs(this.netSeq)
        if (seq) this.netSeq = seq
        if (lines && lines.length) {
          const merged = this.netLogs.concat(lines)
          // 显示上限与后端保留条数一致，避免界面无限增长
          this.netLogs = merged.length > 2000 ? merged.slice(-2000) : merged
        }
      } catch {
        /* 忽略 */
      }
    },

    async clearNetworkLogs() {
      try {
        await api.clearNetworkLogs()
      } catch {
        /* 忽略 */
      }
      this.netLogs = []
      // 注意不改 netSeq：后端序号继续递增，新的条目照样能拉进来
    },

    // -----------------------------------------------------------------
    // 筛选 / 列
    // -----------------------------------------------------------------
    applySearch() {
      this.searchApplied = this.searchText
    },

    setStatusFilter(v) {
      this.statusFilter = v
      localStorage.setItem(LS_STATUS, v)
    },

    setVisibleColumns(keys) {
      // 至少留一列，否则表格会变成白板
      if (!keys.length) return
      this.visibleColumns = keys
      localStorage.setItem(LS_COLUMNS, JSON.stringify(keys))
    },

    /**
     * 换一套列顺序（表头拖拽重排落定后调用）。
     *
     * 落点算出来的顺序也过一遍 normalizeColumnOrder：它是唯一保证
     * "固定三列在最前 + 顺序表永远是一份完整排列"的地方，写进 localStorage 的
     * 必须是这份规范化结果，否则下次读回来还得再兜一次底。
     */
    setColumnOrder(keys) {
      this.columnOrder = normalizeColumnOrder(keys)
      localStorage.setItem(LS_COL_ORDER, JSON.stringify(this.columnOrder))
    },

    resetColumnOrder() {
      this.columnOrder = [...DEFAULT_ORDER]
      localStorage.removeItem(LS_COL_ORDER)
    },

    resetColumns() {
      this.setVisibleColumns([...DEFAULT_VISIBLE])
      this.resetColumnOrder()
      this.resetColumnWidths()
    },

    // -----------------------------------------------------------------
    // 列宽
    // -----------------------------------------------------------------
    /**
     * 记录用户拖出来的列宽（已钳制到 [MIN_COL_WIDTH, MAX_COL_WIDTH]）。
     *
     * 【为什么要清掉 autoColumnWidths】用户一旦亲手动过列宽，自适应就必须让位：
     * 留着一份自动宽度在旁边，会在"换列显示 / 缩放窗口"时被重新算出来用上，
     * 于是用户刚拖好的宽度又被悄悄改掉 —— 那是比"首次打开不好看"严重得多的问题。
     */
    setColumnWidth(key, width) {
      if (key === 'protocol' || !ALL_COLUMNS.some((c) => c.key === key)) return
      const w = Math.min(MAX_COL_WIDTH, Math.max(MIN_COL_WIDTH, Math.round(width)))
      this.columnWidths = { ...this.columnWidths, [key]: w }
      this.autoColumnWidths = {}
      localStorage.setItem(LS_COL_WIDTHS, JSON.stringify(this.columnWidths))
    },

    /** 记下这一次算出来的自适应列宽（不落盘，见 autoColumnWidths 的注释）。 */
    setAutoColumnWidths(widths) {
      this.autoColumnWidths = widths && typeof widths === 'object' ? widths : {}
    },

    /**
     * 把"当前可见列"按可用宽度重新分配一遍（首次打开 / 换列显示 / 缩放窗口都走这里）。
     *
     * @param {string} sortKey 当前正在排序的列 key（没排序就传空串）。
     *   只有这一列的表头多一个排序箭头，所以只有它的下限要多留 SORT_ICON_PX；
     *   其余列不留 —— 未排序的列头上不显示图标，留了就是白占列宽。
     * @returns {object|null} 算出来的宽度（null = 这次算不了，调用方保持现状）
     */
    fitAutoColumnWidths(available, cols, sortKey = '') {
      const widths = fitColumnWidths({
        available,
        cols,
        storedWidths: this.columnWidths,
        minColWidth: MIN_COL_WIDTH,
        sortKey,
      })
      if (widths) this.setAutoColumnWidths(widths)
      return widths
    },

    /** 「重置列宽」：连同自动宽度一起清掉，于是下一帧又回到"按可用宽度自适应"。 */
    resetColumnWidths() {
      this.columnWidths = {}
      this.autoColumnWidths = {}
      localStorage.removeItem(LS_COL_WIDTHS)
    },

    // -----------------------------------------------------------------
    // 主题
    // -----------------------------------------------------------------
    setTheme(t) {
      this.theme = t
      localStorage.setItem(LS_THEME, t)
      this.applyTheme()
    },

    applyTheme() {
      const prefersDark =
        window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches
      const dark = this.theme === 'dark' || (this.theme === 'system' && prefersDark)
      document.documentElement.classList.toggle('dark', dark)
      // 让 Windows 标题栏也跟着变，否则深色界面配白色标题栏很割裂
      try {
        api.setWindowTheme(this.theme)
      } catch {
        /* 后端未就绪时忽略 */
      }
    },

    // -----------------------------------------------------------------
    // 选择
    // -----------------------------------------------------------------
    /**
     * 单击某一行。
     *
     * 支持 Ctrl（切换单个）与 Shift（范围选择），否则单选。
     * 之所以不用表格自带的勾选列：那样每行前面都多一个复选框，
     * 和"简洁"的目标相冲。
     *
     * 【锚点为什么存 id 而不是下标】原来它是 `visibleNodes` 的下标，而那个列表会
     * 随"展开/收起分组、搜索、切状态筛选"整体平移 —— 下标一过期，Shift 选出来的
     * 就是另一个分组里的另一行（与"悬停错行"同一类病：按下标决定行级视觉状态）。
     * 现在存节点 id，每次现算它当前的下标，下标只在当次计算里用一下。
     */
    selectRow(node, ev) {
      const list = this.visibleNodes
      const idx = list.findIndex((n) => n.id === node.id)
      if (ev?.shiftKey && this.anchorIndex && idx >= 0) {
        const range = shiftRangeIds(list, this.anchorIndex, node.id)
        if (range.length) this.selectedIds = Array.from(new Set([...this.selectedIds, ...range]))
        return
      }
      if (ev?.ctrlKey || ev?.metaKey) {
        const set = new Set(this.selectedIds)
        if (set.has(node.id)) set.delete(node.id)
        else set.add(node.id)
        this.selectedIds = [...set]
        this.anchorIndex = node.id
        return
      }
      this.selectedIds = [node.id]
      this.anchorIndex = node.id
    },

    selectAllVisible() {
      this.selectedIds = this.visibleNodes.map((n) => n.id)
    },

    clearSelection() {
      this.selectedIds = []
    },

    /** 右键时：如果点在已选中集合里就保留多选，否则只选它。 */
    selectForContext(node) {
      if (!this.selectedIds.includes(node.id)) {
        this.selectedIds = [node.id]
      }
    },

    // -----------------------------------------------------------------
    // 订阅与分组
    // -----------------------------------------------------------------
    async refreshSubscriptions() {
      try {
        this.subscriptions = (await api.getSubscriptions()) || []
      } catch (e) {
        console.error('拉取订阅列表失败', e)
      }
    },

    isGroupOpen(id) {
      return this.openGroups.includes(id)
    },

    /** 展开/收起一个分组，并把状态记住（下次打开还是这样）。 */
    toggleGroup(id) {
      const set = new Set(this.openGroups)
      if (set.has(id)) set.delete(id)
      else set.add(id)
      this.openGroups = [...set]
      writeOpenGroups(this.openGroups)
    },

    /** 组内「显示全部」（默认每组只渲染前 GROUP_LIMIT 个）。 */
    toggleGroupShowAll(id) {
      const set = new Set(this.groupShowAll)
      if (set.has(id)) set.delete(id)
      else set.add(id)
      this.groupShowAll = [...set]
    },

    /**
     * 列表滚动。
     *
     * 【为什么要节流 + 去抖】滚动事件一秒能来几十上百次，每次都写一遍 localStorage
     * 既没意义、又会卡住主线程。所以：滚动过程中最多每 1 秒写一次（节流），
     * 停手 400ms 后再补写一次收尾（去抖）—— 保证"最后停在哪儿"一定被记住。
     */
    onListScroll(top) {
      this.listScrollTop = Math.max(0, Math.round(top || 0))
      const now = Date.now()
      if (now - (this._scrollWroteAt || 0) >= 1000) {
        this._scrollWroteAt = now
        writeListScrollTop(this.listScrollTop)
      }
      clearTimeout(this._scrollTimer)
      this._scrollTimer = setTimeout(() => {
        this._scrollWroteAt = Date.now()
        writeListScrollTop(this.listScrollTop)
      }, 400)
    },

    /** 上次的滚动位置（表格挂载后恢复用）。 */
    savedScrollTop() {
      return this.listScrollTop || 0
    },

    /**
     * 拖拽排序 / 拖到别的分组（节点行的抓手拖动落定后调用）。
     *
     * 【为什么只把 id 序列发给后端，而不是"在本地把数组改好再整批存回去"】
     * 后端的节点数组是**顺序的唯一真相**（跨机器跟着配置走），而且它还要顺手处理
     * "订阅节点移出原订阅时清 SubID"这类规则。前端在本地拼一份新数组存回去，
     * 等于把顺序语义复制到第二个地方，迟早与后端漂移；整行回传更糟 ——
     * 界面拿到的是 NodeView（没有 SubID 之外的很多配置字段），存回去会擦数据。
     *
     * 【targetGroup 传的是界面上的分组键】'__manual' 由后端归一成空串（手动组）。
     * 这里**不**做转换：判据只留一处（nodegroup.js 的 groupValueToField 是给
     * 编辑对话框用的，两处各转一次反而容易只改一处）。
     *
     * 【编辑对话框的「分组」也走这里】它换组时"写别的字段"与"改归属"要分两步
     * （UpdateNode 那边会把订阅节点的 Group 清掉，见 internal/app 的 normalizeGroupLocked），
     * 而改归属这一步必须与拖动**同一个语义**：清 SubID、置 Group、复位 SubMissing。
     * 所以它调的就是这个函数，只把 opts.skipExtractConfirm 置上 —— 确认它在写任何
     * 东西之前已经问过了（取消则连节点字段都不保存）。
     *
     * @param {object} [opts]
     *   - skipExtractConfirm  调用方**已经问过**提取确认时置 true（编辑对话框那条路：
     *     它在写任何东西之前就先问了一次，见 NodeDialog.vue 的 save）。不传就得在这里问。
     * @returns {Promise<boolean>} 是否真的发起了移动（false = 用户取消了确认）
     */
    async moveNodes(ids, targetGroup, beforeId = '', opts = {}) {
      const list = (ids || []).filter(Boolean)
      if (!list.length) return false

      // 【提取确认】目标分组与订阅节点当前所属的订阅不一致时，后端会清空它的 SubID
      // （= 从订阅里取出来变成手动节点）。这是一次不可逆的意图变更，必须先说清楚：
      // 取出来之后订阅刷新不再管它，而且机场那边同样的节点不会自己再回来。
      //
      // 【拖到「手动节点」那一组同样走这里，不再有"拒绝"分支】使用者拍板放开了
      // 那条规则：订阅节点拖进手动组就是**一次提取**（后端与拖到别的分组走同一条
      // 路径，清 SubID / 清 Group）。上一轮在 store 里把这条路拒掉并弹一条警告，
      // 那是"拖过去没反应"，现在删掉。文案由 nodeMoveConfirmText 按目标自动适配：
      // 拖到订阅分组说"放进分组 X"，拖到手动组说"取出为手动节点"。
      //
      // 【为什么要收成一个共享函数】编辑对话框那条路问的是**同一件事**（同一个判据、
      // 同一套文案）。两处各写一遍的话，拖动与保存的说法会各说各话。
      if (!opts.skipExtractConfirm) {
        const ok = await confirmSubExtraction({
          nodes: this.nodes,
          ids: list,
          targetGroup,
          targetLabel: this.groupLabelOf(targetGroup),
          groupIdOf: nodeGroupKey,
        })
        if (!ok) return false // 用户取消：什么都不改
      }

      await api.moveNodes(list, targetGroup, beforeId)
      // 【为什么这里还要自己拉一次】后端落盘后会广播 EventNodes，但那条路是
      // "事件 → 700ms 去抖 → 重拉"，而拖动是一次**用户刚做完的显式动作**：
      // 让顺序等 700ms 才动，看起来就像"拖了没反应"。所以立刻拉一次，
      // 事件那次刷新随后到达、结果一致（幂等）。
      await this.refresh()
      return true
    },

    /** 分组键 → 可读的分组名（确认文案里用）。 */
    groupLabelOf(groupKey) {
      if (!groupKey || groupKey === GROUP_MANUAL) return '手动节点'
      for (const g of this.nodeGroups) {
        if (g.id === groupKey) return g.name
      }
      return groupKey
    },

    /** 把所选节点的本地端口置于未分配（后端会先停掉激活中的）。 */
    async unassignPorts(ids) {
      const n = await api.unassignNodePorts(ids)
      await this.refresh()
      return n
    },

    /** 启用一个还没分配端口的订阅节点：后端会分配端口并启动它。 */
    async enableSubscriptionNode(row) {
      try {
        await api.enableSubscriptionNode(row.id)
        await this.refresh()
      } catch (e) {
        notify('error', '启用失败', String(e?.message || e))
      }
    },

    /** 更新一条订阅（增量合并：新增/刷新/标记下架）。 */
    async refreshSubscription(id) {
      if (this.refreshingSubs.includes(id)) return null
      this.refreshingSubs = [...this.refreshingSubs, id]
      try {
        const rep = (await api.refreshSubscription(id)) || {}
        await Promise.all([this.refresh(), this.refreshSubscriptions()])
        notify(
          'success',
          '订阅已更新',
          `新增 ${rep.added || 0}、刷新 ${rep.updated || 0}、标记下架 ${rep.missing || 0}`,
        )
        return rep
      } catch (e) {
        notify('error', '更新订阅失败', String(e?.message || e))
        return null
      } finally {
        this.refreshingSubs = this.refreshingSubs.filter((x) => x !== id)
      }
    },

    async previewSubscription(req) {
      return api.previewSubscription(req)
    },

    /** 导入一条订阅：建分组，节点以"未分配端口"的状态进来。 */
    async importSubscription(req) {
      const rep = (await api.importSubscription(req)) || {}
      await Promise.all([this.refresh(), this.refreshSubscriptions()])
      return rep
    },

    async saveSubscriptionMeta(sub) {
      const saved = await api.saveSubscriptionMeta(sub)
      await this.refreshSubscriptions()
      return saved
    },

    async deleteSubscription(id, alsoNodes) {
      await api.deleteSubscription(id, alsoNodes)
      await Promise.all([this.refresh(), this.refreshSubscriptions()])
    },

    async clearMissingNodes(id) {
      const n = await api.clearMissingNodes(id)
      await Promise.all([this.refresh(), this.refreshSubscriptions()])
      return n
    },
  },
})
