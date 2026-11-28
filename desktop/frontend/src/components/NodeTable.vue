<script setup>
/**
 * 节点列表。
 *
 * 交互约定（与产品要求一致）：
 *   - 单击选中；Ctrl 加选、Shift 范围选
 *   - 回车激活选中项（快捷键在 App.vue 里统一处理）
 *   - 右键弹出菜单，操作对象是"当前选中集合"
 *   - 双击进入编辑
 *
 * 没使用表格自带的勾选列：每行前面多一个复选框，和"简洁"的目标冲突。
 * 选中态改用行底色表示，多选一样支持。
 *
 * ------------------------------------------------------------------
 * 分组（方案 A）
 * ------------------------------------------------------------------
 * 列表里插入"组行"：手动节点一组、每条订阅各一组，节点行紧跟在所属组行下面。
 *
 * 【为什么用 el-table 的树形行，而不是另搭一个列表】
 *   1. 列拖拽、填充列、每列渲染这些都已经被这张表吃透了，换列表等于全部重写；
 *   2. **关键**：树形模式只在"展开"时把子行放进 DOM。所以默认全折叠时，
 *      哪怕一份订阅有 1559 个节点，页面上也只有十来个组行 —— 长列表不卡靠的是它，
 *      不是靠分页装出来的。
 *
 * 组行整行横跨所有列（span-method），所以组头长什么样与用户怎么排列表格列无关。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { GROUP_LIMIT, useStore } from '../store'
import { useUi } from '../ui'
import { useActions } from '../actions'
import {
  FIXED_LEADING,
  MIN_COL_WIDTH,
  MAX_COL_WIDTH,
  columnByKey,
  moveColumn,
  formatBytes,
  formatWhen,
} from '../columns'
import { isColumnDragStart } from '../columndrag'
import { headerMinWidth, fillSurplusWidths } from '../columnfit'
import { SORTABLE_KEYS, activeSort, nextSortState, sortRows } from '../nodesort'
import {
  canDragRows,
  isNodeDragStart,
  resolveNodeDrop,
  rowDropZone,
} from '../nodedrag'
import { nodeGroupKey } from '../nodegroup'
import { groupSpan } from '../groupspan'
import {
  hoverKeyFromEventTarget,
  nextHighlightKey,
  rowIdentity,
  rowIsHighlighted,
} from '../rowidentity'
import { notify } from '../api'
import { Refresh, Top } from '@element-plus/icons-vue'
import NodeCell from './NodeCell.vue'

const store = useStore()
const ui = useUi()
const actions = useActions()

const tableRef = ref(null)
const wrapRef = ref(null)
/** 滚动时"组头已经滑出视野"的那个组：侧边浮动按钮针对它操作。 */
const stickyGroup = ref(null)

/**
 * 当前应该渲染的列。
 *
 * 顺序取自 store.columnOrder（用户拖过表头就是那份自定义顺序），显示与否仍由
 * store.visibleColumns 过滤。columnOrder 是一份**包含全部列**的规范化排列
 * （见 columns.js 的 normalizeColumnOrder），所以这里不会漏列，也不会因为
 * 某个 key 不在顺序表里而整列消失。
 */
const cols = computed(() =>
  store.columnOrder
    .filter((key) => store.visibleColumns.includes(key))
    .map((key) => columnByKey(key))
    .filter(Boolean),
)

// ------------------------------------------------------------------
// 列名点击排序（别名 / 本地端口 / 延迟 / 速度）
// ------------------------------------------------------------------
/**
 * 【这一节为什么声明在"自适应列宽"之前，而不是按阅读顺序放后面】
 * 下面的 applyFit 有一条 `immediate: true` 的 watch，它的依赖里有
 * `active.value?.key`。实测：那条 watch 的**依赖求值会在 setup 期间就跑**，
 * 读到尚未声明的 `active` 会抛
 * `ReferenceError: Cannot access '…' before initialization`
 * （真机控制台实测，基线版本同样有）。把 sortState / active 提到 watch 之前，
 * 声明顺序与"谁依赖谁"一致，这个错就消失了（改后真机控制台核对过：0 条）。
 * 三者的语义与其后的用法一个字节都没改，只是位置前移。
 */

/**
 * 【为什么排序状态只放这里，不进 store】
 *   store.nodes 的顺序是"数据"，而"按哪列排、往哪边排"是"这次看到哪儿了"。
 *   混在一起的话，第三次点击要"还原"就得再存一份原始顺序，而那份备份会在
 *   刷新、导入、订阅更新之后立刻过期 —— 还原出来的就成了另一份东西。
 *   只放一个 ref：关掉排序时行直接从 store 拿原样的那份，还原是无条件的。
 */
const sortState = ref({ key: '', order: null })

/**
 * 真正生效的排序。
 *
 * 点过排序的那一列可能被用户隐藏了（列显示是多选），那时必须当作没排序：
 * 箭头跟着列一起消失，行交回原样。
 */
const active = computed(() => activeSort(sortState.value, store.visibleColumns))

/**
 * 表头排序生效时**一律不许拖**（使用者的第 4 条）。
 *
 * 【为什么】表头排序是纯视图（nodesort.js 每次从基准顺序重排、不落盘），
 * 而拖拽改的是基准顺序。两者同时生效时，用户看着一份排过序的列表去拖，
 * 改的却是另一份顺序 —— "我明明把它放在第一个，怎么还在第八个"。
 * 所以排序生效时抓手根本不渲染（连"拖了没反应"都不会发生）。
 *
 * 【它为什么也必须在这里】它读 `active`，声明顺序必须在 `active` 之后
 * （同一个 TDZ 理由）。它只被 startNodeDrag 与模板读，放在这一节没有副作用。
 */
const canDrag = computed(() => canDragRows(active.value))

/**
 * 自适应列宽：**只在"用户没自定义过列宽"时**生效。
 *
 * 两种模式互斥，界限只有一条：`store.columnWidths` 里有没有东西（用户拖过任何一列
 * 就会被写进那里，见 onHeaderDragEnd）。有 → 完全按用户的值来，一次都不重算；
 * 没有 → 按窗口可用宽度分配（columnfit.js），让每列表头都放得下、不换行。
 *
 * 【为什么不做成"逐列记住用户改过哪一列"】那样会出现混合状态：用户拖窄了「别名」，
 * 别的列还在自适应 —— 于是挂起列宽拖拽的那一列两边都在动，看起来就是"拖了又弹回去"。
 * 一刀切更好解释，也更好测。
 */
const isUserSet = () => Object.keys(store.columnWidths || {}).length > 0
/**
 * autoMode 是**粘性**的：它只在"用户真的拖过列宽"时被关掉。
 *
 * 【它为什么是组件本地状态，而不是由 store 反推】"当前有没有用户自定义宽度"这件事，
 * 看 store.columnWidths 只能得到**本次启动那一刻**的答案；启动之后用户拖了一下、
 * 又把「重置列宽」点掉，答案要在两次 store 变更之间来回翻。
 * 用本地 ref 表达"这一屏现在归谁管"只有一处会被改写（onHeaderDragEnd 里那一行），
 * 读起来不需要在 store 里再维护一个反向标记。
 *
 * 【为什么不能只看 autoColumnWidths 是否为空】清空一份自动宽度并不代表用户想放弃
 * 自己的自定义 —— 比如"隐藏一列"会让列集合变化、又恰好赶上某次重算把表清空，
 * 那就等于把用户拖好的宽度弄丢了。所以凭据只有 store.columnWidths。
 *
 * 【怎么重新打开】「重置列宽」（store.resetColumnWidths）会清掉用户那份记录；
 * 下面那条 watch 监听到"用户记录变空"就把自适应交还回来。
 */
const autoMode = ref(!isUserSet())
const wrapWidth = ref(0)
/** 表格可用宽度 = 容器宽度 − 竖向滚动条。滚动条浮在内容之上，不扣就会多算一点，
 *  于是最后一列刚好被挤出一条缝。 */
const SCROLLBAR_PX = 6

const tailKey = computed(() => cols.value[cols.value.length - 1]?.key)

let layoutRAF = 0

function applyFit() {
  if (!autoMode.value) return
  // 第三个参数是"现在排的是哪一列"：只有它表头多一个排序箭头，宽度下限才多留图标位。
  // 没在排序时传 undefined → 空串，于是**任何列都不留图标位**（未排序的列头上不显示图标）。
  const w = store.fitAutoColumnWidths(
    Math.max(0, wrapWidth.value - SCROLLBAR_PX),
    cols.value,
    active.value?.key || '',
  )
  if (!w) return
  // 宽度是写进 el-table-column 的 prop 的，列头/列宽要等下一次重排才跟上。
  // 放在 rAF 里做：一帧内多次触发（缩放窗口时 ResizeObserver 会连续来）只排一次队。
  if (layoutRAF) cancelAnimationFrame(layoutRAF)
  layoutRAF = requestAnimationFrame(() => {
    layoutRAF = 0
    tableRef.value?.doLayout?.()
  })
}

// 容器尺寸（首帧、缩放窗口、明暗主题切换造成的滚动条出现/消失）、列集合
// （勾选列、隐藏再显示）与 autoMode（点了「重置列宽」）任一变化都重算一次。
// 用 ResizeObserver 而不是 window 的 resize 事件：它量的是**表格容器**本身，
// 缩放、DPI 变化、以及"标题栏/底部栏高度变化把表格压窄"这些情况都能覆盖到，
// 而 window.resize 在"界面内部占位变化"时根本不触发。
//
// 【为什么排序状态也要在依赖里】图标位只算给正在排序的那一列，所以"排的是哪一列"
// 是这份布局的一个输入：换一列排序 = 另一列要多 16px。不监听它的话，排序切换后
// 宽度还是按旧的那一列算的，新排序列的图标就会把那列表头挤窄（回到这次要修的病）。
watch(
  [
    wrapWidth,
    () => cols.value.map((c) => c.key).join(','),
    autoMode,
    () => active.value?.key || '',
  ],
  applyFit,
  { immediate: true },
)

// 「重置列宽」之后重新交还给自适应。
// 【为什么单独一条 watch】applyFit 只在"容器宽度 / 列集合"变化时才跑，
// 而点「重置列宽」这两样都没变 —— 没有这条的话，界面上用户记录已经清空了，
// 却还按着刚才那份用户宽度画，要等下一次缩放窗口才恢复（看起来像"点了没反应"）。
watch(
  () => Object.keys(store.columnWidths || {}).length,
  (n) => {
    if (n === 0) autoMode.value = true
  },
)

/**
 * 宽屏"把剩余空间按权重铺满"（T2.9-A）。
 *
 * 【为什么要有这一层】`fitColumnWidths` 只在"用户从没拖过列宽"时生效；一旦拖过
 * 任意一列，`store.columnWidths` 就长期接管，而那份记录的总宽多半小于窗口宽度
 * —— 宽屏/全屏下右侧就是主人截图里那块白板。这里只处理这一种情形：
 * 总宽 < 可用宽度时按各列现有宽度做权重同比例放大，最后一列吃掉零头；
 * 总宽 >= 可用宽度时返回 null，一个像素都不动（窄窗照旧出横向滚动条）。
 *
 * 【为什么自适应模式下直接跳过】`fitColumnWidths` 已经把总宽算得精确等于
 * 可用宽度，再叠一层放大只会引入 1px 的取整抖动（而抖动会被 doLayout 放大成闪烁）。
 */
const fillWidths = computed(() => {
  if (autoMode.value) return null
  if (!cols.value.length) return null
  const items = cols.value.map((c) => ({
    key: c.key,
    // 权重取"这一列现在实际会用的宽度"：用户拖过的优先，其次目录默认
    width: store.columnWidths[c.key] ?? store.autoColumnWidths[c.key] ?? c.width ?? 120,
    min: headerMinWidth(c, { minColWidth: MIN_COL_WIDTH, sortKey: active.value?.key || '' }),
  }))
  return fillSurplusWidths({
    available: Math.max(0, wrapWidth.value - SCROLLBAR_PX),
    items,
    tailKey: tailKey.value,
  })
})

/** 铺满结果变化就重排一次（宽度是写进 el-table-column 的 prop，要等下次布局才生效）。 */
watch(fillWidths, () => {
  if (layoutRAF) cancelAnimationFrame(layoutRAF)
  layoutRAF = requestAnimationFrame(() => {
    layoutRAF = 0
    tableRef.value?.doLayout?.()
  })
})

/**
 * 某一列当前该用多宽。
 *
 * 返回 undefined 表示"这一列不写死宽度"：
 * Element Plus 判断一列是否弹性，依据正是 `!isNumber(column.width)`
 * （见 table-layout.mjs 的 updateColumnsWidth）。
 *
 * 【顺序很重要】用户的自定义永远优先（`store.columnWidths` 有值就是它）；
 * 其次是自适应算出来的（只在 autoMode 下存在）；最后才是目录里的默认 width。
 */
function widthOf(c) {
  // 填充列在**自适应**时不写死宽度：让它继续扮演"吸收剩余空间"的角色。
  // 自适应已经把总宽算得正好等于可用宽度，所以此时它既是填充、又等于算出来的值；
  // 而万一量出来的宽度有点偏差，它还能顺手把那一两像素吸收掉，不留白边。
  if (c.key === tailKey.value && autoMode.value) return undefined // 填充列：宽度交给"剩余空间"
  // 用户自定义模式下的宽屏铺满结果优先（见上面 fillWidths 的说明）
  const filled = fillWidths.value
  if (filled && filled[c.key] != null) return filled[c.key]
  return store.columnWidths[c.key] ?? store.autoColumnWidths[c.key] ?? c.width
}

/**
 * 填充列的 min-width = 它的「最小宽度」。
 *
 * 于是它的实际宽度 = minWidth + 剩余空间（table-layout.mjs 第 109 行），
 * 也就是永远铺满右端。
 *
 * 用户拖过它就是用户的值；否则用自适应算出来的值当**下限** —— 下限的作用是
 * "中间某列被拖宽时不许把它压塌"（没有下限时它会被压到 0，几列直接叠在一起）。
 */
function minWidthOf(c) {
  // 铺满生效时每一列都有明确的 px 宽度（且总宽精确等于容器），不需要再给下限：
  // 同时给 width 与 min-width 会让 Element Plus 走"弹性列"分支（见 table-layout.mjs），
  // 反而把铺满算好的宽度再改一遍。
  if (fillWidths.value) return undefined
  if (c.key === tailKey.value) {
    return store.columnWidths[c.key] ?? store.autoColumnWidths[c.key] ?? c.width ?? 120
  }
  return undefined
}

/**
 * 拖拽列宽结束。
 *
 * 【为什么要自己钳制】Element Plus 内部只保证不低于 30px
 * （table-header/event-helper.mjs 里的 `columnRect.left - tableLeft + 30`），
 * 而单元格左右各有 10px 内边距，30px 只剩 10px 文字区 ——
 * 一个汉字（约 13px）会被切掉一半，看起来就像两列叠在一起。
 * 这里把下限抬到 MIN_COL_WIDTH，保证至少能完整显示一个汉字。
 */
function onHeaderDragEnd(newWidth, oldWidth, column) {
  const key = column?.property
  if (!key) return
  const clamped = Math.max(MIN_COL_WIDTH, Math.min(MAX_COL_WIDTH, Math.round(newWidth || 0)))

  // 【用户一动列宽，自适应就永久让位】这一行必须在 setColumnWidth 之前：
  // 下面 widthOf 会立刻改按用户的值来取宽度，而 store.setColumnWidth 同时会把
  // autoColumnWidths 清掉。顺序反了的话，这一帧里 widthOf 还会读到那份自动宽度。
  autoMode.value = false

  if (key === tailKey.value) {
    // 填充列：库刚刚把 column.width 写成了一个具体数字，那会让它不再是"弹性列"，
    // 于是右端立刻冒出一条留白 —— 正是要避免的现象。
    // 这里把宽度清掉，让它重新回到弹性状态（宽度重新由剩余空间决定）。
    // 紧随其后的重排由 min-width 的 watcher 触发
    // （watcher-helper.mjs 第 24-32 行会调 store.scheduleLayout），不需要我们手动排。
    column.width = undefined
    column.realWidth = undefined
  } else if (clamped !== newWidth) {
    // 直接改库内部列的宽度：此刻 handleMouseUp 里的 scheduleLayout 还排在
    // 下一个 requestAnimationFrame，所以这次改写会被紧接着的那次重排采用，
    // 不会先按超窄的宽度画一帧（否则会看到一次闪动）。
    column.width = clamped
    column.realWidth = clamped
  }
  store.setColumnWidth(key, clamped)
}

// ------------------------------------------------------------------
// 列顺序拖拽（按住表头 → 立刻左右拖）
// ------------------------------------------------------------------
/**
 * 【为什么用指针事件，而不是 HTML5 拖放（draggable + dragstart/dragover/drop）】
 *   1. 进入排序的时机要由我们自己说了算（现在是"位移越过容差"）。原生拖放按住
 *      可拖元素移动几像素就自动开始，想控制只能在 dragstart 里补救，而那时浏览器
 *      已经进入拖放状态了；于是"只想划一下表头"也会被当成重排。
 *   2. **关键**：列宽拖拽是 Element Plus 用「表头上的 mousemove」(判断指针是否
 *      落在右边缘 8px 内、记下 draggingColumn) + 「同一个 th 的 mousedown」实现的
 *      （见 table-header/event-helper.mjs 的 handleMouseMove/handleMouseDown）。
 *      pointerdown 之后浏览器照例会派发 mousedown，所以只要我们自己不
 *      preventDefault / stopPropagation，它的列宽逻辑完全不受影响；反过来，
 *      原生 dragstart 一旦抢先开始，浏览器就不再派发 mousemove —— 列宽会当场拖不动。
 *   3. 指针事件能精确划出"从哪儿起不算"：按在右边缘热区里的那一下整个让给列宽，
 *      连状态都不进入。
 *
 * 【曾经是"长按 260ms 才认"，现在改成"位移越过 3px 就认"】
 *   使用者反馈：按下之后和悬浮分不出来（不知道有没有捏住），而且捏住了还要等几秒才动。
 *   病根是用**时间**当门槛：到点之前既不该有外观变化、也不认指针移动，于是
 *   "没反馈"和"迟钝"是一回事。改成**位移**门槛后：
 *     - pointerdown 当场进入"已捏住"态（cp-col-pressing，光标与底色立刻变化）；
 *     - 指针一旦移过容差就立刻进入拖动，中间没有任何等待；
 *     - "纯点击不换序"由同一个位移门槛保证：手不抖，位移就是 0，永远够不着门槛。
 *   判定本身在 src/columndrag.js（纯函数、有单测），这里只管拿坐标和改类名。
 *
 * 监听挂在 NodeTable 自己的容器上做事件代理：表头单元格是 Element Plus 渲染的，
 * 列一变整个 thead 都会重建，逐个 th 绑监听会跟着失效。
 */
/** 表头单元格类名前缀，与模板里 el-table-column 的 label-class-name 对应。 */
const COL_CLASS_PREFIX = 'cp-col-'
/**
 * 表头右边缘这一段归 Element Plus 的列宽热区（它自己的判定是 8px：
 * `rect.right - event.clientX < 8`，且要求列宽 > 12px）。这里取 10px ——
 * 多留 2px 余量：宁可少排一次，也不能把列宽拖拽弄坏。
 */
const RESIZE_HOT_PX = 10

/**
 * 拖拽的临时状态。
 *
 * 刻意不用 ref：它驱动的只有 DOM 类名和那根竖线，不需要 Vue 重渲染；
 * 排序结果最后一次性写进 store 就够（写 store 会让整张表重排，过程中反复写会闪）。
 *
 * 两个布尔位对应三态里的后两态，互斥且不会同时为真：
 *   pressed —— 指针按在可拖列头上（"已捏住"）。纯点击全程停在这一态，松手就退回去。
 *   active  —— 位移越过容差、真的在搬这一列。
 * 中间没有第三个"等待中"态：容差一过不是变成 active，就是整个不认（见 move 处理）。
 *
 * settledDrag 是给排序看的第三个布尔位：这次手势**已经**被当成拖动消化掉了。
 * 它只在下一次 pointerdown 时被清掉 —— 也就是"一直留到下次真正按下新的手势为止"，
 * 而不是靠一个定时器去猜 click 什么时候来（原因见 handleSortChange）。
 */
const colDrag = {
  key: '',
  th: null,
  pointerId: -1,
  startX: 0,
  startY: 0,
  x: 0,
  pressed: false,
  active: false,
  settledDrag: false,
}

/** 插入位置的竖线。挂到 body 上，用视口坐标定位（原因见 placeDropLine）。 */
let dropLine = null

/** 观察表格容器宽度的观察者（自适应列宽用，见 applyFit）。 */
let resizeObserver = null

/** 表头单元格对应的列 key（label-class-name 写在 th 的 class 里）。 */
function headerKeyOf(th) {
  for (const cls of th.classList) {
    if (cls.startsWith(COL_CLASS_PREFIX)) return cls.slice(COL_CLASS_PREFIX.length)
  }
  return ''
}

/** 表头里所有可参与重排的列（按当前渲染顺序），排除固定三列与被拖的那一列。 */
function movableHeaders() {
  const header = wrapRef.value?.querySelector('.el-table__header-wrapper')
  if (!header) return []
  const out = []
  for (const th of header.querySelectorAll('thead th')) {
    const key = headerKeyOf(th)
    if (!key || key === colDrag.key) continue
    if (FIXED_LEADING.includes(key)) continue
    out.push({ th, key })
  }
  return out
}

/**
 * 指针落在哪两个可拖列之间。
 *
 * 判定用每一列的**中线**和指针比：指针越过几条中线就往后放几位。用中线而不是
 * 左右边界，往左拖一格 / 往右拖一格的手感才对称（用边界判定时，落在同一列的
 * 左半区与右半区会差出一格）。
 *
 * 返回 null 表示无处可放（没有别的可拖列）；返回的 boundaryX 是竖线该画在视口
 * 的哪个 x 上 —— 指针落在固定三列上时它是第一根可拖列的左边缘，也就是
 * "紧跟在固定三列后面"，于是别的列永远插不到前三列前面去。
 */
function insertionAt(x) {
  const items = movableHeaders()
  if (!items.length) return null
  const rects = items.map((it) => it.th.getBoundingClientRect())
  let index = 0
  for (const r of rects) {
    if (x > r.left + r.width / 2) index++
    else break
  }
  if (index === 0) {
    return { key: items[0].key, placeAfter: false, boundaryX: rects[0].left }
  }
  return {
    key: items[index - 1].key,
    placeAfter: true,
    boundaryX: rects[index - 1].right,
  }
}

/**
 * 把插入竖线画到当前落点。
 *
 * 【为什么用 position: fixed + 视口坐标，而不是塞进表头做绝对定位】
 * `.el-table__header-wrapper` 本身不是定位元素，塞进去就得去改 Element Plus 的
 * 布局类；而表格横向滚动时表头是被它内部同步平移/滚动的，相对坐标反而更容易算错。
 * 视口坐标每次从 getBoundingClientRect 现取，滚到哪儿都对（横向滚动时会在
 * onScroll 里重画，见那里）。
 */
function placeDropLine(x) {
  const header = wrapRef.value?.querySelector('.el-table__header-wrapper')
  const at = insertionAt(x)
  if (!header || !at) {
    hideDropLine()
    return
  }
  const rect = header.getBoundingClientRect()
  if (!dropLine) {
    dropLine = document.createElement('div')
    dropLine.className = 'cp-col-dropline'
    document.body.appendChild(dropLine)
  }
  dropLine.style.top = `${rect.top}px`
  dropLine.style.height = `${rect.height}px`
  dropLine.style.left = `${at.boundaryX}px`
  dropLine.style.display = 'block'
}

function hideDropLine() {
  if (dropLine) dropLine.style.display = 'none'
}

function startColumnDrag() {
  if (colDrag.active) return
  colDrag.active = true
  // 从"已捏住"升级为"正在搬"：两个类一起只留后者（这一列此刻仍然是品牌色底，
  // 另外多了描边、阴影和半透明，见样式）。
  colDrag.th?.classList.remove('cp-col-pressing')
  colDrag.th?.classList.add('cp-col-dragging')
  document.body.classList.add('cp-col-reordering')
  // 直接写 body 的光标，让"正在搬"这件事在指针跑到别的列上时也看得出来。
  // 这个内联值可能被表头 mousemove（列宽那套）改成 col-resize，
  // 所以真正生效的是样式里带 !important 的那条类规则。
  document.body.style.cursor = 'grabbing'
  hideDropLine()
}

/**
 * 收掉拖动的全部痕迹与监听。顺序拖拽要么走 pointerup、要么走 blur，都到这里。
 *
 * 这里**不**判断当前是"已捏住"还是"正在搬"：两个类都无条件摘一遍，
 * classList.remove 对不存在的类本来就是空操作。少一个分支就少一处"某条路径忘了清"的坑。
 */
function endColumnDrag() {
  // 【这次手势是不是一次拖动】必须在清零之前问出来：下面几行会把 active 复位，
  // 之后再判就永远是 false 了。为 true 时说明这一下已经被"换列序"消费掉，
  // 紧随其后由 click 触发的排序必须吞掉（见 handleSortChange）。
  // 注意它是**被记住**而不是就地消费：click 什么时候到由浏览器决定，
  // 这里不能顺手把它清掉（清了就等于没设）。清除发生在下一次 pointerdown。
  colDrag.settledDrag = colDrag.active
  window.removeEventListener('pointermove', onHeaderPointerMove, true)
  window.removeEventListener('pointerup', onHeaderPointerUp, true)
  window.removeEventListener('pointercancel', onHeaderPointerUp, true)
  window.removeEventListener('blur', onHeaderDragCancel)
  colDrag.th?.classList.remove('cp-col-pressing')
  colDrag.th?.classList.remove('cp-col-dragging')
  document.body.classList.remove('cp-col-reordering')
  // 清掉自己写过的内联光标：留着会让后续的悬停态（grab）不再生效。
  document.body.style.cursor = ''
  hideDropLine()
  colDrag.key = ''
  colDrag.th = null
  colDrag.pointerId = -1
  colDrag.pressed = false
  colDrag.active = false
}

/**
 * 任何一次"按在表格容器上"的指针按下：把上一次拖动留下的排序守卫清掉。
 *
 * 【为什么单独一个监听，而不是塞进 onHeaderPointerDown】
 *   那个函数有三条提前 return（固定三列 / 列宽热区 / 不是表头）。守卫若只在那三条
 *   之外才清，就会出现这种漏网：拖完「延迟」列（守卫置位，而浏览器没补 click）
 *   之后去点「别名」——别名是固定列，那三条里的一条直接 return，守卫没清，
 *   于是这一下排序被上一轮的拖动挡掉了，用户看到的是"点了没反应"。
 *   这里挂在容器上、不受任何条件影响，一次按下必定清一次。
 *
 * 【为什么"留到下一次按下"才是最准的时机，而不是定时器/rAF】
 *   守卫要挡住的是**同一个手势补出来的那次 click**，它一定紧跟 pointerup 到达；
 *   而下一次 pointerdown 必然在那之后。所以"留到下次按下"既不会提前消失
 *   （拖完没补 click 的浏览器也挡得住），也不会挡住后面任何一次真实点击。
 *   用定时器就得去猜 click 何时到达，两头都可能猜错。
 *
 * 这个监听不拦事件、不改坐标，只是清一个布尔位，所以列宽那套（靠紧随 pointerdown
 * 的 mousedown 起步）完全不受影响。
 */
function onHeaderPress() {
  colDrag.settledDrag = false
}

/**
 * 表头上按下指针。
 *
 * 固定三列直接返回（不是"拖了无效"，而是压根不进入这套逻辑）；右边缘热区也直接
 * 返回，把这一整段留给列宽拖拽。
 *
 * 走到最后就是"已捏住"态：立刻加类，光标与底色当场变化。这一态**不代表**会换序 ——
 * 只有位移越过容差才会（见 onHeaderPointerMove）。
 *
 * 注意这里**不** preventDefault、**不** stopPropagation：Element Plus 的列宽靠
 * 紧随 pointerdown 的 mousedown 起步，拦掉它列宽就废了。
 *
 * 这个函数有三条提前 return 的路（固定三列 / 列宽热区 / 不是表头）：所以"新手势开始"
 * 的清理**不放在这里**，而是放在容器上那个更早触发、且没有分支的 onHeaderPress
 * （见那里的注释：有分支就会有漏清的路径）。
 */
function onHeaderPointerDown(ev) {
  if (ev.button !== 0 || colDrag.pressed || colDrag.active) return
  const th = ev.target?.closest?.('th')
  if (!th || !wrapRef.value?.contains(th)) return
  const key = headerKeyOf(th)
  if (!key || FIXED_LEADING.includes(key)) return
  if (th.getBoundingClientRect().right - ev.clientX <= RESIZE_HOT_PX) return

  colDrag.key = key
  colDrag.th = th
  colDrag.pointerId = ev.pointerId
  colDrag.startX = ev.clientX
  colDrag.startY = ev.clientY
  colDrag.x = ev.clientX
  colDrag.pressed = true
  colDrag.active = false
  th.classList.add('cp-col-pressing')

  // 拖动可能跑出表头甚至出表格，所以监听挂在 window 上（capture：抢在别的
  // pointermove 处理之前拿到坐标）
  window.addEventListener('pointermove', onHeaderPointerMove, true)
  window.addEventListener('pointerup', onHeaderPointerUp, true)
  window.addEventListener('pointercancel', onHeaderPointerUp, true)
  // 鼠标在窗口外松开时收不到 pointerup，靠窗口失焦兜底，否则会卡在拖动状态
  window.addEventListener('blur', onHeaderDragCancel)
}

function onHeaderPointerMove(ev) {
  if (ev.pointerId !== colDrag.pointerId) return
  colDrag.x = ev.clientX

  if (colDrag.active) {
    // 拖动途中禁掉浏览器默认行为（否则按住表头拖一段会把文字选中一片蓝）
    ev.preventDefault()
    placeDropLine(ev.clientX)
    return
  }

  // 按下之后第一件要判断的事：这点位移算"开始拖"还是"还没动"。
  // 纯点击（按下就松、中间没动）永远停在这里，因此不会换序，也不会影响
  // 表头原有的点击/双击交互。判定是纯函数，容差边界有单测。
  const start = { x: colDrag.startX, y: colDrag.startY }
  const current = { x: ev.clientX, y: ev.clientY }
  if (!isColumnDragStart(start, current)) return

  // 已捏住就立刻进入拖动 —— 不做二次判断、不等时间：
  // 上面那个容差本身就是"这次到底是不是拖动"的全部门槛。
  if (colDrag.pressed) {
    startColumnDrag()
    placeDropLine(ev.clientX)
    return
  }

  // 没捏住却在移动：这一下不是我们的（比如指针只是滑过表头、或在拖列宽）。
  // 注意这里**不** preventDefault —— 万一是列宽拖拽，拦掉就等于把它弄坏。
  endColumnDrag()
}

function onHeaderPointerUp(ev) {
  if (colDrag.pointerId !== -1 && ev.pointerId !== colDrag.pointerId) return
  // 先按当前落点把新顺序算出来，再收痕迹，最后才写 store：
  // 写 store 会让 Element Plus 按新顺序重建表头，收痕迹必须在那之前做完，
  // 否则类名和竖线可能留在已经换位/重建的 DOM 上收不干净。
  //
  // 只有 active（真的拖起来过）才算落点；pressed 说明是纯点击，一律不换序。
  let next = null
  if (colDrag.active) {
    const at = insertionAt(colDrag.x)
    if (at) {
      const moved = moveColumn(store.columnOrder, colDrag.key, at.key, at.placeAfter)
      if (moved.join() !== store.columnOrder.join()) next = moved
    }
  }
  endColumnDrag()
  if (next) store.setColumnOrder(next)
}

function onHeaderDragCancel() {
  endColumnDrag()
}

// ------------------------------------------------------------------
// 节点行拖拽（换顺序 / 拖到别的分组）
// ------------------------------------------------------------------
/**
 * 【抓手为什么是"悬停才出现的 ⠿"，而不是长按、也不是新增一列】
 *   - 长按被投诉过（列头那个"长按 260ms"已经删掉）：按下之后分不清有没有捏住，
 *     而且捏住了还要等。所以抓手是**看得见的东西**，按住它就等于开始拖，
 *     门槛只有位移（见 nodedrag.js 的 isNodeDragStart）。
 *   - 新增一列会牵动列目录、列宽自适应、列顺序归一化与一堆契约测试，
 *     所以把手放在「别名」单元格里（见 NodeCell.vue 的 cp-grip）。
 *
 * 【为什么抓手本身的 pointerdown 要 preventDefault】不拦的话浏览器会顺手开始
 * 文本选择：按住抓手往右拖，别名会被选成一片蓝。preventDefault 在 pointerdown 上
 * 是允许的（它不会取消后续的 click 派发，只是阻止默认的"开始选择/原生拖放"）。
 */
const dragState = {
  id: '',
  pointerId: -1,
  startX: 0,
  startY: 0,
  x: 0,
  y: 0,
  active: false,
  // 【照搬列拖拽那套守卫】这次手势已经被"拖动"消费掉了，随后浏览器补出来的那次
  // click 必须被吞掉（行上单击是选中、双击是编辑、组头点击是展开）。它是一个
  // 布尔位、只在**下一次 pointerdown** 时清掉，而不是用定时器去猜 click 何时到达
  // （理由见列拖拽那段注释）。
  settledDrag: false,
}

/**
 * 拖动中的视觉状态。用 ref 是因为它要驱动**整张表**的重渲染（行类名、抓手状态）——
 * 与列拖拽不同（那个只改 DOM 类名）。表体每秒都会被 stats 刷新重建，
 * 靠 DOM 引用记状态一定会丢（见 R12）。
 */
const nodeDrag = ref({ id: '' })

/**
 * 表头排序生效时**一律不许拖** —— 这条规则与它的 computed（canDrag）在一起，
 * 见上面「列名点击排序」那一节（它必须声明在 active 之后，原因写在那里）。
 */

/** 某一行的节点对象（从**完整**节点表取，不是只有当前可见的那几行）。 */
const nodeById = computed(() => {
  const m = new Map()
  for (const n of store.nodes) m.set(n.id, n)
  return m
})

/** 拖拽的插入指示线（横线）。与列拖拽的竖线同一个做法：挂 body、用视口坐标。 */
let dropRowLine = null
/** 当前被高亮的组头行（"放进这个组"）。 */
let dropGroupTr = null

function showRowLine(x, y, width) {
  if (!dropRowLine) {
    dropRowLine = document.createElement('div')
    dropRowLine.className = 'cp-node-dropline'
    document.body.appendChild(dropRowLine)
  }
  dropRowLine.style.left = `${x}px`
  dropRowLine.style.top = `${y}px`
  dropRowLine.style.width = `${width}px`
  dropRowLine.style.display = 'block'
}

function hideDropMarkers() {
  if (dropRowLine) dropRowLine.style.display = 'none'
  if (dropGroupTr) {
    dropGroupTr.classList.remove('cp-drop-group')
    dropGroupTr = null
  }
}

function highlightGroupRow(groupId) {
  const el = groupTrOf(groupId)
  if (dropGroupTr === el) return
  if (dropGroupTr) dropGroupTr.classList.remove('cp-drop-group')
  dropGroupTr = el
  if (dropGroupTr) dropGroupTr.classList.add('cp-drop-group')
}

/**
 * 取某个节点行的 tr。
 *
 * 【为什么要按 id 现查，而不是在 pointerdown 时把 tr 存下来】表体每秒都会被
 * stats 事件替换重建（store.refresh），存下来的 DOM 引用会变成一张已经不在文档里的
 * 旧表 —— 对它加类名什么都不会发生，看起来就是"拖到一半高亮没了"。
 * 每次现查一定跟得上（行数不多，querySelector 足够快）。
 *
 * 【为什么不靠 data-* 属性】tr 是 Element Plus 渲染的，我们插不进自定义属性；
 * 好在这张表是行数有限的分组树（默认全折叠时只有十来个组行），逐行读它的 row 对象
 * 完全够快。
 */
function rowTrOf(id) {
  const root = scroller()
  if (!root || !id) return null
  for (const tr of root.querySelectorAll('tr.el-table__row')) {
    if (rowOf(tr)?.id === id) return tr
  }
  return null
}

function groupTrOf(groupId) {
  const root = scroller()
  if (!root) return null
  for (const tr of root.querySelectorAll('tr.cp-group-row')) {
    if (rowOf(tr)?.group?.id === groupId) return tr
  }
  return null
}

/**
 * 指针命中了哪一行。
 *
 * 表体是 .el-scrollbar__wrap，行是里面的 tr.el-table__row / tr.cp-group-row；
 * 组行整行横跨所有列（span-method），所以点它任何位置都算命中组头。
 */
function hitRowAt(clientY) {
  const root = scroller()
  if (!root) return null
  const rows = root.querySelectorAll('tr.el-table__row, tr.cp-group-row')
  for (const tr of rows) {
    const rect = tr.getBoundingClientRect()
    if (rect.height <= 0) continue
    if (clientY >= rect.top && clientY <= rect.bottom) return { row: rowOf(tr), rect }
  }
  return null
}

/** 表体内容区顶边（区分"落在最后一行之后"与"落在表头/表外"）。 */
function bodyContentTop() {
  const root = scroller()
  if (!root) return 0
  return root.getBoundingClientRect().top
}

// ------------------------------------------------------------------
// 贴边自动滚动（R7）
// ------------------------------------------------------------------
// 【为什么必须有】列表是固定高度、没有虚拟滚动：拖到窗口底边就再也过不去了，
// 想搬到很远的组里得先松手、滚过去、再抓一次 —— 那几乎等于搬不动。
// 与表格已有的 onScroll 共用节流：滚动本身还是走 onScroll 的 rAF 重画指示线。
const EDGE_PX = 48
const EDGE_SPEED_PX_PER_SEC = 640
let autoScrollRaf = 0
let autoScrollLast = 0

function autoScrollTick(now) {
  const el = scroller()
  if (!el || !dragState.active) {
    autoScrollRaf = 0
    return
  }
  const dt = Math.min(64, now - (autoScrollLast || now))
  autoScrollLast = now
  const rect = el.getBoundingClientRect()
  let vel = 0
  if (dragState.y < rect.top + EDGE_PX) vel = -EDGE_SPEED_PX_PER_SEC
  else if (dragState.y > rect.bottom - EDGE_PX) vel = EDGE_SPEED_PX_PER_SEC
  if (vel) {
    const before = el.scrollTop
    el.scrollTop = before + (vel * dt) / 1000
    // 位置真的变了才重画落点（不然会在一帧里反复算 DOM 位置）
    if (el.scrollTop !== before) updateDropMarker()
  }
  autoScrollRaf = requestAnimationFrame(autoScrollTick)
}

function startAutoScroll() {
  if (autoScrollRaf) return
  autoScrollLast = 0
  autoScrollRaf = requestAnimationFrame(autoScrollTick)
}

function stopAutoScroll() {
  if (autoScrollRaf) cancelAnimationFrame(autoScrollRaf)
  autoScrollRaf = 0
}

/**
 * 折叠组悬停自动展开（R5）。
 *
 * 【为什么不做成"悬停就立刻展开"】指针扫过一个折叠组时它会自己张开，把那几行
 * 往下推 —— 用户还没决定要不要放进去，落点位置就已经变了。留一点停顿
 * （400~600ms，取 500）表示"你在这里停留了"，才是有意的。
 * 【为什么复用 store.toggleGroup】展开状态是界面状态（localStorage），
 * 只有 store 那一处知道怎么切它；自己改 children 会让 Element Plus 认为这组已展开，
 * 而 store 里那份 openGroups 没变 —— 下次任何一次重渲染又会把它收回去。
 */
let autoExpandTimer = 0
function scheduleAutoExpand(groupId) {
  if (!groupId || store.isGroupOpen(groupId)) return
  if (autoExpandTimer) return
  autoExpandTimer = setTimeout(() => {
    autoExpandTimer = 0
    store.toggleGroup(groupId)
  }, 500)
}

function cancelAutoExpand() {
  if (autoExpandTimer) clearTimeout(autoExpandTimer)
  autoExpandTimer = 0
}

/** 当前落点（每次指针移动现算，绝不缓存）。 */
function currentDrop() {
  const hit = hitRowAt(dragState.y)
  return resolveNodeDrop({
    pointerY: dragState.y,
    rows: rows.value,
    draggedId: dragState.id,
    byId: Object.fromEntries(nodeById.value),
    groupIdOf: nodeGroupKey,
    isOpen: (g) => store.isGroupOpen(g),
    hit,
    // 落点落在命中行的上半 → 插到它前面；下半 → 插到它后面。
    // 【为什么"后面"用 beforeId 为空表达不了】后端只认"插到某个 id 之前"，
    // 所以"插到这一行之后"统一表达成"插到**下一行**之前"（见下面的 lineAnchor）。
    // 由后端按完整列表去找那个下一行，前端永远不把屏幕下标当成配置下标。
    zone: hit ? rowDropZone(dragState.y, hit.rect) : 'after',
    elementTop: bodyContentTop(),
  })
}

/**
 * "插到这一行之后"要画在哪一行之上。
 *
 * 后端只收 beforeId（插到它之前）。所以"某一行之后"要落到**下一行之前**；
 * 下一行是分组头或不存在时，就不画线、改成高亮组头（那是"放进这一组"的语义）。
 * 这里只看当前渲染出来的行（它是 store.tableRows 的视图），不去猜完整列表。
 */
function nextVisibleRowId(id) {
  const list = rows.value
  for (let i = 0; i < list.length; i++) {
    if (list[i].id === id) {
      return list[i + 1] && !list[i + 1].__group ? list[i + 1].id : ''
    }
    // 组行里的节点：children 是已展开组里的可见节点
    const kids = list[i].children
    if (Array.isArray(kids)) {
      for (let k = 0; k < kids.length; k++) {
        if (kids[k].id === id) return kids[k + 1]?.id || ''
      }
    }
  }
  return ''
}

/** 把落点画出来：行间 → 横线；组头（含折叠组） → 整条组头高亮。 */
function updateDropMarker() {
  const drop = currentDrop()
  if (!drop) {
    hideDropMarkers()
    cancelAutoExpand()
    return
  }
  hideDropMarkers()
  // 插到某个邻居之前 → 在那一行**上边缘**画横线；画在下边缘会落在两行之间，
  // 看起来像"插到下一行之后"（差一格）。
  if (drop.beforeId) {
    const tr = rowTrOf(drop.beforeId)
    if (tr) {
      drawRowLine(tr, 'top')
      return
    }
  }
  if (drop.zone === 'after' && dragState.id) {
    // "插到这一行之后"：落到下一行之前；没有下一行（本组最后一个）时改成高亮组头。
    const hit = hitRowAt(dragState.y)
    const nextId = hit?.row && !hit.row.__group ? nextVisibleRowId(hit.row.id) : ''
    if (nextId) {
      const tr = rowTrOf(nextId)
      if (tr) {
        drawRowLine(tr, 'top')
        return
      }
    }
    highlightGroupRow(drop.group)
    return
  }
  // 放进某个组（组头高亮）：折叠组、组头落点、空白区都走这里。
  highlightGroupRow(drop.group)
}

/** 在一行的上边缘（或下边缘）画一条横贯表格的插入线。 */
function drawRowLine(tr, edge) {
  const rect = tr.getBoundingClientRect()
  const wrap = wrapRef.value?.getBoundingClientRect()
  const x = wrap ? wrap.left : rect.left
  const width = wrap ? wrap.width : rect.width
  showRowLine(x, edge === 'bottom' ? rect.bottom : rect.top, width)
}

function startNodeDrag(id, ev) {
  if (!canDrag.value || !id) return
  dragState.id = id
  dragState.pointerId = ev.pointerId
  dragState.startX = ev.clientX
  dragState.startY = ev.clientY
  dragState.x = ev.clientX
  dragState.y = ev.clientY
  dragState.active = false
  dragState.settledDrag = false
  window.addEventListener('pointermove', onNodePointerMove, true)
  window.addEventListener('pointerup', onNodePointerUp, true)
  window.addEventListener('pointercancel', onNodePointerUp, true)
  window.addEventListener('blur', onNodeDragCancel)
}

function onNodePointerMove(ev) {
  if (ev.pointerId !== dragState.pointerId) return
  dragState.x = ev.clientX
  dragState.y = ev.clientY

  if (!dragState.active) {
    if (!isNodeDragStart({ x: dragState.startX, y: dragState.startY }, { x: ev.clientX, y: ev.clientY })) {
      return
    }
    dragState.active = true
    // 【为什么在这里换光标 / 挂 body 类】位移一过门槛就算"正在拖"，与列头是同一套
    // 三态（grab → grabbing）。拖动期间整窗都是攥住的手，指针跑到表格外也看得出来。
    document.body.classList.add('cp-row-reordering')
    document.body.style.cursor = 'grabbing'
    nodeDrag.value = { id: dragState.id }
    startAutoScroll()
  }
  // 拖动途中禁掉浏览器默认行为（否则按住抓手拖动会把整行文字选成一片蓝）
  ev.preventDefault()
  updateDropMarker()

  // 折叠组悬停自动展开：只在指针停在组头那一行上时计时
  const hit = hitRowAt(dragState.y)
  if (hit?.row?.__group) scheduleAutoExpand(hit.row.group?.id)
  else cancelAutoExpand()
}

async function onNodePointerUp(ev) {
  if (dragState.pointerId !== -1 && ev.pointerId !== dragState.pointerId) return
  const wasActive = dragState.active
  const id = dragState.id
  // 【落点必须在收痕迹之前算】收痕迹会清掉 dragState 里的坐标，之后再问就晚了。
  const drop = wasActive ? currentDrop() : null
  endNodeDrag()
  if (!wasActive || !drop) return

  // 组内重排到"它自己原来的位置"、或者拖回同一组末尾这类空操作，交给后端判
  // （后端会比对组内先后，没变就什么都不写）。这里只把落点原样发出去。
  try {
    await store.moveNodes([id], drop.group, drop.beforeId || '')
  } catch (e) {
    notify('error', '移动节点失败', String(e?.message || e))
  }
}

function onNodeDragCancel() {
  endNodeDrag()
}

/** 收掉拖动的全部痕迹与监听（pointerup / pointercancel / blur / 卸载都到这里）。 */
function endNodeDrag() {
  // 【守卫必须在清零之前置位】下面几行会把 active 复位，之后再判就永远是 false。
  // 为真时说明这一下已经被"拖动"消费掉，紧随其后由 click 触发的选中/编辑/展开
  // 必须吞掉（见 onRowClick / handleSortChange）。它留到**下一次 pointerdown**
  // 才清（见 onTablePressGame），而不是靠定时器猜 click 何时到达。
  dragState.settledDrag = dragState.active
  window.removeEventListener('pointermove', onNodePointerMove, true)
  window.removeEventListener('pointerup', onNodePointerUp, true)
  window.removeEventListener('pointercancel', onNodePointerUp, true)
  window.removeEventListener('blur', onNodeDragCancel)
  document.body.classList.remove('cp-row-reordering')
  document.body.style.cursor = ''
  hideDropMarkers()
  cancelAutoExpand()
  stopAutoScroll()
  dragState.id = ''
  dragState.pointerId = -1
  dragState.active = false
  nodeDrag.value = { id: '' }
}

/**
 * 任何一次"按在表格容器上"：把上一次拖动留下的守卫清掉。
 *
 * 与列头那边同一个理由：清守卫这件事不能带任何条件（塞进别的分支里就会漏清，
 * 表现是"拖完一次之后，点哪儿都没反应"）。它只是清一个布尔位，不拦事件。
 */
function onTableAnyPointerDown() {
  dragState.settledDrag = false
}

// ------------------------------------------------------------------
// 悬停高亮：**按行身份**点亮，恰好一行
// ------------------------------------------------------------------
/**
 * 【这是本次修的那个"鼠标在 A 行、B 行也变色"的根因所在，务必读完再改】
 *
 * 症状：鼠标压在「手动节点」某一行上，隔着分组头的「kc 分组第一个节点」也自己变色；
 * 偶发，不是每次都能看到。
 *
 * 取证（原文见报告与 .cache/hoverprobe/）：
 *   · 出问题那一行的 classList 是 `el-table__row--level-1 el-table__row` ——
 *     **没有** `hover-row`、**没有** `current-row`、**没有**任何我们加的类；
 *   · 但它的 td 计算底色是 `rgba(79, 124, 255, 0.1)`，正来自 Element Plus 的
 *     `:hover` 伪类规则
 *     （`.el-table--enable-row-hover .el-table__body tr:hover > td.el-table__cell`，
 *      配 `--el-table-row-hover-bg-color: var(--cp-brand-soft)`）。
 *   · 实测本表里 `hover-row` **从不出现**：Element Plus 的"按下标加类"那条路
 *     （table-body/index.mjs 第 22-56 行的 `rows[newVal]`）只在 isComplex
 *     （有固定列）时跑，而我们没有任何 fixed 列。
 *
 * 所以这是 **CSS 伪类**问题（浏览器的命中测试缓存），不是"JS 按下标加类"。
 * 伪类的判定权在浏览器手里，而这张表每秒都被 stats 重建一次；缓存与真实布局
 * 一旦错开，同一个指针位置就会同时命中两个元素 —— 两行同时亮。
 *
 * 【怎么修】不再让伪类决定"哪一行亮"：`:hover` 只负责产生事件，
 * 亮哪一行由这里的**单个身份字符串**决定（纯函数在 src/rowidentity.js）：
 *   · 状态只有一个字符串 → 结构上不可能同时表达两行；
 *   · 比较的是行身份（节点 id / 组 id）而不是下标 → 分组头夹在中间也不会串行；
 *   · 样式表里把 EP 那条 `:hover` 底色显式压掉（见本文件底部与 styles.css），
 *     否则它还会自己亮一行，等于双保险失效。
 *
 * 【为什么还要那条"指针没动也要重新判定"的定时器】重建/重排之后 DOM 可能在指针
 * 底下换了行。`mouseover` 系事件只在指针**移动**时来，所以补一个低频兜底：
 * 用 elementFromPoint 现算"指针下是哪一行"，仍然只写这一个字符串。
 * 频率取 120ms：肉眼看不到延迟，而它只做一次 elementFromPoint + 最多一次赋值。
 */
const hoverKey = ref('')
let hoverTimer = 0
/** 指针最后一次的视口坐标（页面级，用于 elementFromPoint）。 */
const hoverPoint = { x: -1, y: -1 }

/** 指针事件：把"这一行是谁"翻译成身份，交给纯函数决定要不要改。 */
function onTablePointerOver(ev) {
  if (ev.pointerType && ev.pointerType !== 'mouse') return
  hoverPoint.x = ev.clientX
  hoverPoint.y = ev.clientY
  hoverKey.value = nextHighlightKey(hoverKey.value, hoverKeyFromEventTarget(ev.target))
}

/** 指针离开表格容器：一律熄灭（没有任何行可以被算作悬停）。 */
function onTablePointerLeave() {
  hoverPoint.x = -1
  hoverPoint.y = -1
  hoverKey.value = ''
}

/**
 * 兜底：指针没动、但行在它下面换了位置时重新判定。
 *
 * 【为什么不用 :hover 现查】那正是要摆脱的东西。"指针下是谁"只能由布局回答，
 * 所以这里问 elementFromPoint —— 它与真实布局同步，与浏览器的
 * `:hover` 缓存**不是**同一份数据（这次量到过两者不一致的情形：命中测试缓存
 * 还停在上一次布局上）。
 */
function resampleHover() {
  if (hoverPoint.y < 0) return
  const el = document.elementFromPoint(hoverPoint.x, hoverPoint.y)
  const key = hoverKeyFromEventTarget(el)
  hoverKey.value = nextHighlightKey(hoverKey.value, key)
}

// ------------------------------------------------------------------
// 列表行（内部排序 / 截断口径见上面的"列名点击排序"一节）
// ------------------------------------------------------------------

/**
 * 列头点击后由 Element Plus 告知"排哪列、往哪边"。

/**
 * 列头箭头的状态。
 *
 * 【为什么要绑 default-sort，尽管库只在挂载时读它一次】
 *   库读它的时机（table-header 里那句 `props.defaultSort` 的 watch）只在**挂载时**
 *   执行一次，之后箭头完全跟着库自己维护的列 order 走 —— 也就是说这一绑定不是
 *   驱动箭头的东西（箭头由 sort-change 那条路跟着走），它只是"初始状态"的声明。
 *   留着它，是为了在任何一次表头重建（比如切列显示）之后，我们的 ref 仍然是
 *   唯一那份"排的是哪列"的声明；去掉它，箭头就会在一段时间里只剩库的记忆。
 *   关闭排序（order 为 null）时 prop 给空串：库看到 prop 为空什么都不做，
 *   而不是去"排一列空列"。
 */
const defaultSort = computed(() =>
  active.value ? { prop: active.value.key, order: active.value.order } : { prop: '', order: null },
)

/**
 * 表格真正渲染的行：store 的分组树行，按当前排序**只在组内**重排。
 *
 * 分组头是顶层行，它的顺序与身份一律不动（见 nodesort.js 的 sortRows）；
 * 没有生效中的排序时直接把 store 那一份原样交出去 —— 不复制、不重排，
 * 所以"第三次点击还原"是无条件的。
 *
 * 【为什么要把 GROUP_LIMIT / groupShowAll 传进去】
 *   组行里的 children 是被 GROUP_LIMIT 砍过的（默认每组只渲染前 200 个）。
 *   排序必须排在**截断之前**：否则第 201 个节点哪怕延迟最低也永远进不了这一屏，
 *   排序结果就是错的。所以这里只传"截到几个、哪些组不截"，由 nodesort 先排完整列表
 *   再截断。不排序时一次都不涉及（走上面那条原样返回的路）。
 */
const rows = computed(() =>
  active.value
    ? sortRows(store.tableRows, active.value, {
        limit: GROUP_LIMIT,
        showAllKeys: store.groupShowAll,
      })
    : store.tableRows,
)

/**
 * 列头点击后由 Element Plus 告知"排哪列、往哪边"。
 *
 * 【为什么"刚拖过列顺序"的那一下要吞掉】
 *   列头既是"按住拖动换列序"的把手，又是"点击排序"的按钮，浏览器一次
 *   press-move-release 之后照样会补一个 click。换列序是拖拽手势的**结果**，
 *   这一下不该再顺带把表排一遍（而且排序图标还会出现在一个刚刚被搬走的列上）。
 *   所以拖动结束时打一个"这次手势是拖动"的守卫，这里读到就直接返回。
 *   守卫在**下一次 pointerdown** 时清除（onHeaderPress），而不是用定时器/rAF 去猜
 *   click 何时到达：拖完没触发 click 的浏览器里，定时器方案的守卫会提前消失；
 *   而"下一次按下"必然晚于本次手势补出来的那次 click，两头都不会错。
 *
 * 【为什么能直接信 order】库给的 order 恰好就是 asc → desc → null 的循环结果，
 * 点另一列时它还会把旧列的 order 清成 null（事件里会看到旧列的那一次），
 * 所以我们这里只做"这是哪一列、什么方向"的翻译，不自己数点击次数。
 */
function handleSortChange({ prop, order }) {
  if (colDrag.settledDrag) return
  sortState.value = nextSortState(sortState.value, prop || '')
}

function rowClass({ row }) {
  // 【组行也要按身份点亮】组头的悬停底色同样不该交给 :hover（同一个理由）。
  // 身份是 'g:<组 id>'，与下面 hoverKey 的来源（data-row-key，取自 rowIdentity）
  // 是同一个字符串，所以这里直接用同一个判据。
  const hover = rowIsHighlighted(row, hoverKey.value) ? ' cp-row-hover' : ''
  if (row.__group) return 'cp-group-row' + hover
  const cls = []
  if (store.selectedIds.includes(row.id)) cls.push('cp-row-selected')
  // 正在被拖动的那一行：给个明确的视觉态（背景 + 左侧描边，不做花哨效果）。
  // 【为什么要用**行类名**而不是直接改 DOM】表体每秒都会被 stats 事件重建，
  // 直接改 DOM 的话下一秒就没了；行类名跟着渲染走，重建之后照样在。
  if (nodeDrag.value.id === row.id) cls.push('cp-row-dragging')
  if (hover) cls.push('cp-row-hover')
  return cls.join(' ')
}

/**
 * 单元格类名。
 *
 * 用途：
 *   - `cp-tag-cell`：「类型」「传输协议」两列的内容只有一个协议标签。这两列的单元格
 *     自己要做成 flex 容器来垂直居中 —— `inline-block` 的标签默认按**基线**对齐，
 *     在表格这类行高比内容高的地方会明显往下坠（实测比别名文字低 8~9px）。
 *     用单元格级的 flex 比在模板里套一层包装 span 可靠：不管里面装的是行内还是块级，
 *     都由单元格统一居中。
 *   - `cp-name-cell`：「别名」列的单元格同理必须做成 flex 容器 —— 原因不是标签的
 *     基线，而是这一格里有**两个不同层级**的孩子：抓手 `⠿`（行内级）与 `.cp-name`
 *     （块级）。行内级盒子后面跟块级盒子时，浏览器会在它俩之间插一个匿名块，两者
 *     不可能排在同一行，于是整格变成两行、名字被挤到第二行（实测真机偏低 8.5px、
 *     贴下边框）。详见样式里那条规则的说明。
 */
function cellClass({ row, column }) {
  if (row.__group) return ''
  const prop = column?.property
  if (prop === 'protocol' || prop === 'transport') return 'cp-tag-cell'
  if (prop === 'name') return 'cp-name-cell'
  return ''
}

/**
 * 组行横跨所有列。
 *
 * 这样组头（名字、节点数、流量/到期、更新按钮）就与用户怎么排列表格列无关；
 * 不这么做的话，组头会被塞进"当前第一列"，用户一拖列宽就散了。
 *
 * 【判据为什么搬去 groupspan.js】"这一行是不是组头"错了不会报错，只会画歪：
 * 组头被塞进第一列、右边一排空单元格。所以判据放在一个能被单测直接喂行的
 * 纯函数里；这里只负责把**当前可见列数**（cols.length，列显示可多选）
 * 现算出来传进去 —— 用列目录总数会多跨不存在的格子。
 */
function spanMethod({ row, columnIndex }) {
  return groupSpan(row, columnIndex, cols.value.length)
}

function onRowClick(row, column, ev) {
  // 【吞掉拖动之后补出来的那一下 click（R6）】浏览器一次 press-move-release 之后
  // 照样会补一个 click；拖动改顺序/改归属是那个手势的**结果**，这一下不该再顺带
  // 把选中集合改掉（否则每次拖完选中都变）。守卫在收拖动时置位、在下一次
  // pointerdown 时清除（与列头排序那套完全同一个做法）。
  if (dragState.settledDrag) return
  if (row.__group) {
    store.toggleGroup(row.group.id)
    return
  }
  ui.closeContextMenu()
  store.selectRow(row, ev)
}

function onRowContextMenu(row, column, ev) {
  // 右键也走同一个守卫：拖完立刻右键不该把菜单弹在一个意料之外的行上
  if (dragState.settledDrag) return
  ev.preventDefault()
  if (row.__group) {
    // 组头的订阅菜单由 ContextMenu 处理（见 ui.openGroupContextMenu）。
    ui.openGroupContextMenu(ev.clientX, ev.clientY, row.group)
    return
  }
  store.selectForContext(row)
  // 【这里只负责"菜单弹在指针处"，不负责"别超出窗口"】
  //
  // 原先这里有一套估高：常数 menuH = 440（早先 396，菜单变长后被人工调过一次），
  // 用它和鼠标位置比出 top。常数必然会过期 —— 实测真实菜单 543px，贴底右键时
  // 按 440 算出来的 top 让菜单多伸出 89px，最后三项（分享 / 清零今日统计 /
  // 移除测试无效项）被窗口下边缘切掉。
  //
  // 现在位置一律由 ContextMenu.vue 在**菜单渲染出来之后**用 getBoundingClientRect
  // 量真实尺寸、再夹进视口（纯函数见 menuplace.js，单测见 tests/menuplace.test.mjs）。
  // 所以这里只把指针坐标原样传过去，不再有任何高度常数 —— 菜单再加几项也不会复发。
  ui.openContextMenu(ev.clientX, ev.clientY, row)
}

function onRowDblClick(row) {
  // 双击也吞掉：拖完那一下不该顺手打开编辑对话框
  if (dragState.settledDrag) return
  if (row.__group) return
  actions.editNode(row)
}

// ------------------------------------------------------------------
// 组头显示的信息
// ------------------------------------------------------------------

/** 流量文案：机场没给 total 就退回"已用"，什么都没给就显示 —。 */
function groupTrafficText(g) {
  const info = g.sub?.subscription?.userInfo || {}
  const used = (info.upload || 0) + (info.download || 0)
  const parts = []
  if (info.total > 0) parts.push(`剩余 ${formatBytes(Math.max(0, info.total - used))}`)
  else if (used > 0) parts.push(`已用 ${formatBytes(used)}`)
  if (info.expire > 0) parts.push(`到期 ${formatWhen(new Date(info.expire * 1000))}`)
  return parts.length ? parts.join(' · ') : '—'
}

/** 悬停看明细：已用/总量/到期/上次更新/失败原因。 */
function groupTrafficTip(g) {
  const s = g.sub?.subscription || {}
  const info = s.userInfo || {}
  const lines = []
  if (info.upload || info.download) {
    lines.push(`已用 ${formatBytes((info.upload || 0) + (info.download || 0))}`)
  }
  if (info.total > 0) lines.push(`总量 ${formatBytes(info.total)}`)
  lines.push(info.expire > 0 ? `到期 ${formatWhen(new Date(info.expire * 1000))}` : '到期时间：机场未提供')
  if (s.lastUpdate) lines.push(`上次更新 ${formatWhen(s.lastUpdate)}`)
  if (s.lastError) lines.push(`上次失败：${s.lastError}`)
  lines.push(s.userAgent ? `User-Agent：${s.userAgent}` : 'User-Agent：用设置里的默认值')
  return lines.join('\n')
}

// ------------------------------------------------------------------
// 滚动：记住位置 + 组头滑出时给出浮动按钮
// ------------------------------------------------------------------

/** 表体真正的滚动容器（Element Plus 用 el-scrollbar 包住表体）。 */
function scroller() {
  const root = wrapRef.value
  if (!root) return null
  return root.querySelector('.el-scrollbar__wrap') || root.querySelector('.el-table__body-wrapper')
}

/** 取某个 tr 对应的行对象（Element Plus 没有暴露，只能从组件实例上拿）。 */
function rowOf(tr) {
  return tr.__vueParentComponent?.props?.row || null
}

let scrollRaf = 0

function onScroll() {
  const el = scroller()
  if (!el) return
  // 位置记忆：store 里做了节流 + 去抖（滚动事件一秒能来上百次）
  store.onListScroll(el.scrollTop)
  if (scrollRaf) return
  scrollRaf = requestAnimationFrame(() => {
    scrollRaf = 0
    updateSticky(el)
    // 拖动重排期间表格横向滚了：插入竖线是按视口坐标画的，得跟着重画
    if (colDrag.active) placeDropLine(colDrag.x)
    // 节点行拖动同理：插入横线/组头高亮都是按视口坐标画的
    if (dragState.active) updateDropMarker()
    // 滚动会让行从指针下面滑过去：悬停高亮跟着重新判定一次，
    // 否则要等那条 120ms 的兜底才跟上（看起来就是"滚完还亮着上一行"）。
    resampleHover()
  })
}

/**
 * 找出"组头已经滑到视野之上"的那个组。
 *
 * 逐个体检组行的位置：最后一个 top 已越过容器顶边的组，就是当前看不见组头的组。
 * 只查 DOM 里真实存在的组行 —— 折叠的组也有组行，所以这个判定始终准确。
 */
function updateSticky(el) {
  const rows = el.querySelectorAll('tr.cp-group-row')
  if (!rows.length) {
    stickyGroup.value = null
    return
  }
  const top = el.getBoundingClientRect().top
  let found = null
  for (const tr of rows) {
    if (tr.getBoundingClientRect().top - top <= 1) {
      found = rowOf(tr)?.group || found
    } else {
      break
    }
  }
  stickyGroup.value = found
}

/** 把某个组的组头滚回视野顶部。 */
function scrollToGroup(id) {
  const el = scroller()
  if (!el) return
  const top = el.getBoundingClientRect().top
  for (const tr of el.querySelectorAll('tr.cp-group-row')) {
    if (rowOf(tr)?.group?.id === id) {
      el.scrollTop += tr.getBoundingClientRect().top - top
      store.onListScroll(el.scrollTop)
      return
    }
  }
}

onMounted(async () => {
  // 列顺序拖拽（事件代理，见上面 onHeaderPointerDown 的注释）。
  // onHeaderPress 挂同一个事件但**不加条件**，只为清上一次拖动留下的排序守卫，
  // 所以它先注册（同一个元素上按注册顺序触发）。
  wrapRef.value?.addEventListener('pointerdown', onHeaderPress)
  wrapRef.value?.addEventListener('pointerdown', onHeaderPointerDown)
  // 节点行拖拽的清守卫监听：与 onHeaderPress 同一个理由 —— 清守卫这件事
  // **不能带任何条件**，塞进别的分支里迟早会漏清（表现是"拖完一次之后点哪儿都没反应"）。
  wrapRef.value?.addEventListener('pointerdown', onTableAnyPointerDown)

  // 悬停高亮：事件委托在容器上（行是 Element Plus 渲染的、而且每秒会重建，
  // 逐个 tr 绑监听一定会跟着失效）。见上面"悬停高亮"那段说明。
  wrapRef.value?.addEventListener('pointerover', onTablePointerOver)
  wrapRef.value?.addEventListener('pointerleave', onTablePointerLeave)
  // 兜底重判：与鼠标事件互补 —— 指针不动时事件不会来，但行可能在它下面换了位置。
  hoverTimer = setInterval(resampleHover, 120)

  // 量表格容器：首帧的宽度决定了"首次打开"的列宽（见 applyFit）。
  // 一挂上就先量一次 —— 只在 observer 回调里赋值的话，挂载与第一次回调之间
  // 会隔一帧，那一帧里表格还是按目录里的默认宽度画的，会闪一下。
  wrapWidth.value = wrapRef.value?.clientWidth || 0
  if (typeof ResizeObserver !== 'undefined' && wrapRef.value) {
    let lastW = wrapWidth.value
    resizeObserver = new ResizeObserver(() => {
      const w = wrapRef.value?.clientWidth || 0
      // 【为什么要比一下】ResizeObserver 在"尺寸没变、只是被重新观测"时也会回调，
      // 而无条件写同一个值会白白触发一次 watch。用户拖动列宽会改变表格内部
      // 每个元素的尺寸，但**容器**宽度不变，于是这里不会因为用户拖拽而重算 ——
      // 这正是"用户拖过之后不许再自动改"所依赖的行为。
      if (w !== lastW) {
        lastW = w
        wrapWidth.value = w
      }
    })
    resizeObserver.observe(wrapRef.value)
  }

  await nextTick()
  const el = scroller()
  if (!el) return
  el.addEventListener('scroll', onScroll, { passive: true })
  // 恢复上次的滚动位置：等表格把行铺完（它是异步渲染的），否则会被重置到 0。
  const saved = store.savedScrollTop()
  if (saved > 0) {
    setTimeout(() => {
      el.scrollTop = saved
      updateSticky(el)
    }, 60)
  }
})

onBeforeUnmount(() => {
  wrapRef.value?.removeEventListener('pointerdown', onHeaderPress)
  wrapRef.value?.removeEventListener('pointerdown', onHeaderPointerDown)
  wrapRef.value?.removeEventListener('pointerdown', onTableAnyPointerDown)
  wrapRef.value?.removeEventListener('pointerover', onTablePointerOver)
  wrapRef.value?.removeEventListener('pointerleave', onTablePointerLeave)
  if (hoverTimer) clearInterval(hoverTimer)
  hoverTimer = 0
  resizeObserver?.disconnect()
  resizeObserver = null
  if (layoutRAF) cancelAnimationFrame(layoutRAF)
  endColumnDrag()
  dropLine?.remove()
  dropLine = null
  // 节点行拖拽：收掉监听、定时器与指示线（组件被销毁时还留着拖动状态的话，
  // 下一次挂载会看到一根挂在 body 上的横线）。
  endNodeDrag()
  dropRowLine?.remove()
  dropRowLine = null
  const el = scroller()
  if (el) el.removeEventListener('scroll', onScroll)
  if (scrollRaf) cancelAnimationFrame(scrollRaf)
})
</script>

<template>
  <div ref="wrapRef" class="cp-table-wrap">
    <el-table
      ref="tableRef"
      :data="rows"
      height="100%"
      row-key="id"
      :tree-props="{ children: 'children' }"
      :expand-row-keys="store.openGroups.map((g) => 'g:' + g)"
      :row-class-name="rowClass"
      :cell-class-name="cellClass"
      :span-method="spanMethod"
      :default-sort="defaultSort"
      @row-click="onRowClick"
      @row-contextmenu="onRowContextMenu"
      @row-dblclick="onRowDblClick"
      @header-dragend="onHeaderDragEnd"
      @sort-change="handleSortChange"
      border
      allow-drag-last-column
    >
      <el-table-column
        v-for="c in cols"
        :key="c.key"
        :prop="c.key"
        :label="c.label"
        :width="widthOf(c)"
        :min-width="minWidthOf(c)"
        :align="c.align || 'left'"
        :header-align="c.align || 'left'"
        :label-class-name="'cp-col-' + c.key"
        :sortable="SORTABLE_KEYS.includes(c.key) ? 'custom' : false"
      >
        <template #default="{ row }">
          <!-- 组行：整行横跨，画成组头 -->
          <div
            v-if="row.__group"
            class="cp-group cp-group-cell"
            :data-row-key="rowIdentity(row)"
            @click.stop="store.toggleGroup(row.group.id)"
          >
            <!--
              方向标 + 分组名放在固定宽度的 lead 里：名字短的时候也把后面撑到同一条竖线上，
              于是所有分组的「N 个节点 / 流量 / 到期」都从同一个 x 开始，扫一眼就能竖着比。
              名字特别长时（超过 lead 里的上限）整体往右让位，不挤掉后面的信息。
            -->
            <span class="cp-group-lead">
              <span class="cp-group-chevron" :class="{ 'is-open': store.isGroupOpen(row.group.id) }">
                <el-icon><Top /></el-icon>
              </span>
              <span class="cp-group-name" :title="row.group.name">{{ row.group.name }}</span>
            </span>
            <span class="cp-group-count">{{ row.group.nodes.length }} 个节点</span>

            <template v-if="!row.group.isManual">
              <span class="cp-group-meta" :title="groupTrafficTip(row.group)">
                {{ groupTrafficText(row.group) }}
              </span>
              <span v-if="row.group.sub?.missing" class="cp-tag is-warn">
                {{ row.group.sub.missing }} 个已下架
              </span>
              <span v-if="row.group.sub?.pending" class="cp-group-count">
                {{ row.group.sub.pending }} 个未启用
              </span>
            </template>

            <span class="cp-group-spacer" />

            <!-- 长列表的"按需展开"：默认每组只渲染前 200 个 -->
            <span
              v-if="row.hiddenCount > 0"
              class="cp-group-more"
              @click.stop="store.toggleGroupShowAll(row.group.id)"
            >
              显示全部 {{ row.group.nodes.length }} 个
            </span>

            <el-tooltip
              v-if="!row.group.isManual"
              content="更新这条订阅"
              placement="top"
              :show-after="400"
            >
              <span class="cp-group-action" @click.stop="store.refreshSubscription(row.group.id)">
                <el-icon :class="{ 'cp-spin': store.refreshingSubs.includes(row.group.id) }">
                  <Refresh />
                </el-icon>
              </span>
            </el-tooltip>
          </div>

          <!--
            节点行：**别名那一列**走带具名插槽，好把"拖拽抓手"塞进去（见 NodeCell.vue）。
            其它列照旧不具名。这样一行代码都不用动就能让抓手只出现在别名列里。

            【为什么不新增一列】新增列会牵动列目录、列宽自适应、列顺序归一化与
            一堆契约测试（使用者明确要求不要这么做）。
          -->
          <!--
            节点行：还是原来的单元格渲染。拖拽抓手由 NodeCell 在「别名」列里画
            （使用者要求：抓手放在行首/别名单元格内，**不新增一列** ——
            新增列会牵动列目录、列宽自适应、列顺序归一化与一堆契约测试）。
          -->
          <NodeCell
            v-else
            :row="row"
            :col="c.key"
            :data-row-key="rowIdentity(row)"
            :can-drag="c.key === 'name' && canDrag"
            :dragging="nodeDrag.id === row.id"
            @drag-start="(p) => startNodeDrag(p.id, p.event)"
          />
        </template>
      </el-table-column>

      <template #empty>
        <div class="cp-empty">
          <template v-if="store.nodes.length === 0">
            <div class="cp-empty-title">还没有任何节点</div>
            <div class="cp-hint" style="text-align: center; max-width: 470px; line-height: 1.8">
              点右上角「添加节点」手工添加，或者用「导入」从剪贴板里的分享链接、
              屏幕上的二维码批量导入。<br />
              每个节点可以单独指定本地代理端口，也可以让它经由另一个节点当前置。
            </div>
            <el-button type="primary" plain @click="actions.addNode()">
              添加第一个节点
            </el-button>
          </template>
          <template v-else>
            <div class="cp-empty-title">没有符合条件的节点</div>
            <div class="cp-hint">清空搜索框或把状态切回「全部状态」试试。</div>
          </template>
        </div>
      </template>
    </el-table>

    <!--
      组头滑出视野后的浮动按钮。

      【为什么要它】一份订阅可能有上千个节点，展开后往下翻很久，想"回到这组开头"
      或者"把这组收起来"就得一路滚回去 —— 那很烦。有这一对按钮，任何时候都能
      就地回到组头或收起本组。
    -->
    <transition name="cp-fade">
      <div v-if="stickyGroup" class="cp-sticky-group">
        <div class="cp-sticky-name" :title="stickyGroup.name">{{ stickyGroup.name }}</div>
        <button class="cp-sticky-btn" @click="scrollToGroup(stickyGroup.id)">
          <el-icon><Top /></el-icon>
          <span>组头</span>
        </button>
        <button class="cp-sticky-btn" @click="store.toggleGroup(stickyGroup.id)">
          <span>收起</span>
        </button>
      </div>
    </transition>
  </div>
</template>

<style>
/* ------------------------------------------------------------------
   表头：一律不换行。

   【为什么必须由我们写】Element Plus 给 `.el-table .cell` 的默认值是
   `white-space: normal` + `overflow-wrap: break-word`，CJK 还允许在任意字符间断行
   （`word-break` 的常规行为）。于是列一旦偏窄，「延迟(ms)」这类列名就会**折成两行**，
   行高一变、后面每一行的文字都跟着错位 —— 这是使用者在另一台电脑上实报的现象。
   列宽自适应（columnfit.js）负责"别把列算窄"，这里负责"万一真窄了也不折行"：
   两层各自独立成立，任一层失效都不会再出现两行表头。

   溢出改走省略号（库已经在 .cell 上声明了 text-overflow: ellipsis + overflow: hidden），
   被切掉的部分配合列的 title/省略策略，比折行好读得多。
   ------------------------------------------------------------------ */
.cp-table-wrap .el-table__header th .cell {
  white-space: nowrap;
}

/* ------------------------------------------------------------------
   排序标志：只有**正在排序的那一列**显示箭头，其余列连占位都没有。

   【为什么要藏掉而不是留着】Element Plus 对每一列 sortable 的列头都渲染一个
   `.caret-wrapper`（两个小箭头叠在一起）。它是 inline-flex、宽 24px，参与排版 ——
   所以**没在排序的列头也照样被它占掉二十几个像素**，列名因此变窄；
   「延迟(ms)」这类刚好放得下的标签就会被顶得换成两行（表头一换行，
   后面每一行的文字都跟着错位）。使用者的要求就是"没排序的时候不要展示排序标志"。

   【类名从哪儿核实的（不凭记忆）】Element Plus 2.14.7 的渲染代码：
     node_modules/element-plus/es/components/table/src/table-header/index.mjs
       第 154-165 行：column.sortable && h('button', { class: 'caret-wrapper' }, [
                        h('i', { class: 'sort-caret ascending' }),
                        h('i', { class: 'sort-caret descending' }) ])
     同一目录 style.helper.mjs 第 35-57 行：th 的 class 里含 `column.order`
       （取值 'ascending' / 'descending' / null，见 table-column/defaults.mjs），
       所以"这一列正在排序"在 DOM 上就是 th 上多出 .ascending 或 .descending。
       —— 这就是本规则里两个后缀的来历，也是下面那条 :is() 的依据。

   【为什么用 display:none 而不是 visibility:hidden】后者仍占排版宽度，
   等于什么都没解决（这就是要修的"被挤占"）。display:none 连盒子都不生成，
   列名能直接用满这一列的宽度。

   【第三态：悬浮】EP 没有"悬浮才显示箭头"的类（2.14.7 里 .caret-wrapper 只有
   :focus-visible 一条，见 theme-chalk 的 el-table.css），未排序列上那对箭头是
   **一直画着**的（灰色），所以鼠标一进这一列就看到"两个箭头都亮起来"。
   把它整体 display:none 之后这一态自然没有了，不需要单独写 hover 规则。
   ------------------------------------------------------------------ */
.cp-table-wrap .el-table__header th .caret-wrapper {
  display: none;
}
/* 正在排序的那一列：把整个箭头组件放回来 —— 一套里两个箭头本来就只有对应方向
   那一个会上色（.ascending .sort-caret.ascending / .descending .sort-caret.descending，
   见 theme-chalk/src/table.scss），所以"升序只有向上的箭头亮、降序只有向下的亮"
   由 Element Plus 自己保证，这里不去改它的大小与颜色。

   :is() 把"升序列"与"降序列"写进一条规则；特异性 (0,4,1) 高于上面那条 (0,3,1)，
   所以排序列不会被上面的 display:none 拦住（不需要 !important）。 */
.cp-table-wrap .el-table__header th:is(.ascending, .descending) .caret-wrapper {
  display: inline-flex;
}

/* 选中行：用品牌色浅底，比 Element 自带的 current-row 更柔和 */
.cp-table-wrap .el-table__body tr.cp-row-selected > td.el-table__cell,
.cp-table-wrap .el-table__body tr.cp-row-selected.cp-row-hover > td.el-table__cell {
  background: var(--cp-brand-soft) !important;
}

/* ------------------------------------------------------------------
   悬停高亮：**由行身份驱动**，不交给浏览器的 :hover

   【为什么必须把 Element Plus 那条 :hover 底色压掉】
   它自己的规则是
     `.el-table--enable-row-hover .el-table__body tr:hover > td.el-table__cell
        { background-color: var(--el-table-row-hover-bg-color) }`
   而 `--el-table-row-hover-bg-color` 在 styles.css 里被我们设成了
   `var(--cp-brand-soft)` —— 于是"哪一行亮"完全由浏览器的 :hover 命中缓存决定。
   就是这条规则造成了本次要修的病：鼠标压在「手动节点」上时，隔着分组头的
   「kc 分组第一个节点」也被算作 :hover，两行同时变成淡蓝底（取证里那一行的
   classList 干净、没有 hover-row，但 td 计算底色正是 rgba(79,124,255,.1)）。

   【压掉之后靠什么亮】靠上面的 rowClass 按**行身份**加上的 .cp-row-hover
   （纯函数见 src/rowidentity.js）。状态只有一个字符串，所以"同时亮两行"
   在结构上不可能发生；比较的又只是身份，分组头夹在中间也不会串行。

   只关掉"行的悬停底色"这一条：行上的其它悬停交互（组头的 .cp-group-row:hover、
   组头更新按钮、日志区等）各自有自己的规则，一个都不动。
   ------------------------------------------------------------------ */
.cp-table-wrap .el-table__body tr:hover > td.el-table__cell {
  background-color: transparent !important;
}
/* 我们按身份点亮的那一行 = Element Plus 原来那条悬停底色 */
.cp-table-wrap .el-table__body tr.cp-row-hover > td.el-table__cell {
  background-color: var(--cp-brand-soft) !important;
}

/* ------------------------------------------------------------------
   把表体单元格的**背景过渡**关掉 —— 没有这一条，"同时只有一行亮"就守不住

   【为什么】Element Plus 给表体每个单元格挂了
     `.el-table--enable-row-transition .el-table__body td.el-table__cell
        { transition: background-color .25s 1ms }`
   （来自 theme-chalk，真机 `CSS.getMatchedStylesForNode` 取到过原文；
    computed 上是 `transition=background-color 0.25s 0.001s`，每一格都有）。

   于是**指针从 A 行移到 B 行的头 250ms 里，A 行还在淡出、B 行同时在淡入 ——
   两行同时有色**。真机逐 20~30ms 读数（在真实 WebView2 页面里合成指针）实测：
     手动节点 7 → 手动节点 1：t+33ms〔7:a=0.094｜1:a=0.008〕→ t+94ms〔0.04｜0.063〕
                              → t+186ms〔0.004｜0.098〕→ t+218ms 单行
     两个 alpha 之和恒 ≈ 0.1，就是交叉淡入淡出的签名；14 次读数里 6 次 ≥2 行。
   这正是使用者报的"鼠标在手动节点上、另一个节点（他刚离开的那一行）也变色"，
   也解释了"偶发"——只在 250ms 窗口内看得见，而且**那一行的类名是干净的**
   （类早就摘掉了，剩下的是过渡的中间态）。

   【为什么必须整个关掉，而不是缩短】任何"淡出"都意味着上一行在过渡期间仍然有色。
   要满足"任意时刻恰好一行有色"，切换就必须是**一帧完成**。这不是动效取舍，
   而是那条不变式的前提。

   【为什么限定在 .cp-table-wrap 里】只影响这张表；别的表格/控件该有的过渡不动。
   特异性 (0,4,1) 高于 EP 那条 (0,3,1)，不需要 !important。
   ------------------------------------------------------------------ */
.cp-table-wrap .el-table--enable-row-transition .el-table__body td.el-table__cell {
  transition: none;
}
.cp-empty-title {
  font-size: 14px;
  color: var(--cp-text-2);
  font-weight: 600;
}

/* ------------------------------------------------------------------
   组头：稍深的底 + 加粗名字，节点行保持原样，层次一眼可辨
   ------------------------------------------------------------------ */
.cp-table-wrap .el-table__body tr.cp-group-row > td.el-table__cell {
  background: var(--cp-group-bg);
  border-bottom: 1px solid var(--cp-border);
  padding-top: 6px;
  padding-bottom: 6px;
}
/* 组头的悬停态同样按行身份点亮（.cp-row-hover 由 rowClass 加，见上面"悬停高亮"）。
   【为什么这里不再写 :hover 那一条】"哪一行亮"由身份决定；留着伪类那条等于让
   浏览器也能自己点亮一行 —— 正是这次要摆脱的东西。 */
.cp-table-wrap .el-table__body tr.cp-group-row.cp-row-hover > td.el-table__cell {
  background: var(--cp-group-bg-hover) !important;
}
/* ------------------------------------------------------------------
   悬停整行时出现拖拽抓手（⠿，见 NodeCell.vue）

   【为什么不写在 NodeCell.vue 里】它是 scoped 组件，而抓手是
   `tr > td > div.cell > span.cp-grip` 这条后代链**末端**的元素：scoped 的
   data-v 属性只能加在链条里的某一个元素上，加在中间就把整条链断掉 ——
   实测两种写法都命不中（`:global(...) .cp-grip` 生成
   `...cp-row-hover .cp-grip{opacity:1}` 完全没有 data-v；
   `:deep(...) .cp-grip` 生成 `[data-v-x] .cp-table-wrap ... .cp-grip`，
   哈希落在祖先上、要求根元素就带 data-v-x，一样不匹配）。
   所以它必须是一条**全局**规则；放在这里与"组头悬停底色"同处一地，
   因为两者都由 .cp-row-hover 这个行类名驱动。
   ------------------------------------------------------------------ */
.cp-table-wrap .el-table__body tr.el-table__row.cp-row-hover .cp-grip {
  opacity: 1;
}
/* ------------------------------------------------------------------
   组头文字的垂直居中：与节点行**同一套口径**（单元格内容做成 flex 容器）。

   【为什么必须显式写，不能靠 .cp-group 自己的 align-items】
   居中要有两个条件同时成立：容器得**撑满行高**、并且有一条纵向对齐规则。
   `.cp-group` 只是一个 inline-flex 的盒子：它的高度等于内容高（实测 18.19px），
   而行是 34px —— `align-items: center` 只在这个 18.19px 的盒子里居中，
   对整行没有任何作用（实测名字盒的中心比整格中心高 2px），看起来就是文字
   贴着这一行的下边框。

   【为什么高度用 100%】td 的高度是表格布局算出来的（上下 padding 各 6px 加上
   内容高 ≈ 34px，实测）。`.cell` 只有自身内容高，flex 容器若跟着它，
   align-items 等于没做事；撑满之后才真正对着"整格"居中（实测偏移 0px）。

   【为什么只给组头加 cp-group-cell，不改 td 上的 .cell】节点行的居中口径里
   只有「类型」「传输协议」两列走 flex（见下面的 td.cp-tag-cell），别名列有它
   自己的 .cp-name；对**所有** .cell 下手会改到节点行。这里只加一个组头专用的类。
   ------------------------------------------------------------------ */
.cp-table-wrap .el-table__body tr.cp-group-row td.el-table__cell .cell {
  height: 100%;
}
.cp-group-cell {
  display: flex;
  align-items: center;
  height: 100%;
}
.cp-group {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  user-select: none;
  cursor: pointer;
  min-width: 0;
}
/* 整行都是可点的（不只是压在组头那一小块文字上），所以光标要整行都是手型 */
.cp-table-wrap .el-table__body tr.cp-group-row > td.el-table__cell {
  cursor: pointer;
}
/* 方向标 + 名字：固定最小宽度 188px（加上单元格左右 12px 内边距 = 从行左边缘起 200px），
   名字长到超过上限时这个盒子跟着变宽，把后面的信息整体往右推。 */
.cp-group-lead {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 188px;
}
/*
 * 组行的方向标由我们自己画（见上面的 chevron），所以要把 Element Plus 树形模式
 * 自带的展开箭头与缩进关掉。
 *
 * 【为什么必须关】展开的组才有 children，库才会给这一行插它自己的"箭头 + 缩进"；
 * 结果是：组头被挤到第二行、整行变高，而收起时又恢复 —— 用户实测反馈的就是这个
 * "展开时组头往下走一行"。
 */
.cp-table-wrap .el-table__body tr.cp-group-row .el-table__expand-icon,
.cp-table-wrap .el-table__body tr.cp-group-row .el-table__indent,
.cp-table-wrap .el-table__body tr.cp-group-row .el-table__placeholder {
  display: none !important;
}
.cp-group-chevron {
  display: inline-flex;
  flex: 0 0 16px;
  color: var(--cp-text-3);
  transition: transform 0.15s ease;
}
.cp-group-chevron.is-open {
  transform: rotate(180deg);
}
.cp-group-name {
  font-weight: 600;
  color: var(--cp-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 420px;
}
.cp-group-count,
.cp-group-meta {
  font-size: 12px;
  color: var(--cp-text-3);
  white-space: nowrap;
}
.cp-group-spacer {
  flex: 1 1 auto;
}
/* 【已删除】曾经给订阅节点的「别名」列加过 18px 缩进做层次感，使用者反馈
   看起来就像"名字前面塞了两个空格"，去掉；层次靠组头体现就够了。 */

/*
 * 只装一个协议标签的列（类型 / 传输协议）：把**单元格内容**变成 flex 容器来居中。
 *
 * 【为什么必须这么做】`.cp-tag` 是 inline-block，默认按基线对齐，而表格行通常比
 * 一个标签高，于是标签整体往下坠（实测比同一行的别名文字低 8~9px，看起来像贴着行下边框）。
 * 给标签自己写 `vertical-align: middle` 效果不够；把单元格内容做成 flex、用
 * `align-items: center`，才是与行高无关的居中。
 *
 * 【不要再写"别名列本来就靠 .cp-name 居中"】这句话原来是这条规则的理由，而它是错的：
 * `.cp-name` 自己是个 flex 容器没错，但它是**块级**的，而同一格里还有一个行内级的抓手，
 * 于是那一格是两个块级盒子（见下面 td.cp-name-cell 的说明）—— 它从来就没有把名字居中过。
 * 这次实测把它查出来了（真机偏低 8.5px）。别名列现在也走"单元格 flex"这一套口径。
 */
.cp-table-wrap .el-table__body td.cp-tag-cell .cell {
  display: flex;
  align-items: center;
  /* 撑满行高：flex 容器若只有自身内容那么高，align-items 就只是在那个小盒子里居中。
     行高由同行最高的那一格决定，所以这里不能假设行高恰好等于标签高。 */
  height: 100%;
}
/*
 * 【本次实报缺陷 · 根因在这里：标签格里的**树形缩进占位**】「类型」是第一个自定义列，
 * 于是 Element Plus 的树形模式会把两个"缩进占位"塞进这一格的 `.cell` 里（见
 * element-plus/src/table/src/config.mjs 的 treeCellPrefix：
 * `<span class="el-table__indent" style="padding-left:16px">` 与
 * `<span class="el-table__placeholder">`，后者库里的样式是 `width: 20px`）。
 *
 * 真机实测（1180×740 逻辑窗口，隔离数据目录，8 种协议各一行；列宽取自适应算出的 100px，
 * 用 CDP 读 getBoundingClientRect / Range.getClientRects / computed 样式）：
 *   · 该格 `.cell` 的边框盒 99px、左右内边距 = 左 14 + 右 10 ⇒ 内容区只有 75px；
 *   · 里面有三个 flex 项：缩进盒 16px（x 14→30）+ 占位盒 14.67px（x 30→44.67）
 *     + 标签行 `.cp-tag-row` 60.39px ⇒ 需要 91.06px，比 75px 多 16.06px；
 *   · flex 项默认可收缩（`flex-shrink:1`），而缩进/占位是不带文字的 span（压不扁），
 *     于是这 16px 几乎全从 `.cp-tag-row` 上扣掉 —— 实测它被压到 **44.33px**（x 44.67→89）；
 *   · 但 `.cp-tag` 自己带着 `white-space:nowrap`，**不会**跟着变窄：实测它仍是
 *     60.39px、右边界落在 **105.06**，比这一格 `.cell` 的边框盒右边界 99 还多出 6.06px。
 * 于是三种可观察的坏结果同时出现（按列宽由宽到窄）：
 *   ① 标签的**底色与圆角右边被切**（`.cell` 的 `overflow:hidden` 只裁到 99）；
 *   ② 文字**紧贴甚至越过**裁剪边界：`SOCKS5` 墨迹右边界 = 97.06，距 99 只剩 1.94px，
 *      最后一个字被压得只剩一线（看起来就像 `SOCKSS`）；`WireGuard` = 109.52、
 *      `Shadowsocks` = 122.56 —— 已经**越过边界被真的切掉**；
 *   ③ 而同为 5 字符的 `VLESS` 墨迹右边界只有 88.31（字符推进更窄），
 *      恰好停在内边距边界 89 之内 —— 这就是使用者看到的"`SOCKS5` 花了、`VLESS` 正常"。
 *
 * 【改法】这一列的内容只有一个标签，**不需要**参与树形缩进：把两个占位盒子从版面上
 * 彻底去掉（`display:none`，盒子都不生成），把宽度全留给标签。
 * · 为什么不用 `width:0`：`.el-table__indent` 的缩进是**行内 style** 的 padding-left，
 *   只有 `display:none` 能一并绕开它，不必和行内样式的优先级打架。
 * · 去掉之后实测：标签行与标签都从 x=14 起画，`SOCKS5` 的墨迹右边界从 97.06 收到 66.39
 *   （离裁剪边界 99 还剩 30px 以上），"最后一个字被压扁"的现象消失。
 * · 横向层次由「别名」等其余列保留（组头自己跨全列，不受影响），
 *   这一列的文字因而与「别名」列左对齐 —— 这是刻意换来的"协议名完整显示"。
 * · 组头行早就有同一套做法（见上面 tr.cp-group-row 那三条 display:none 的规则），
 *   这里只是把它扩展到节点行的标签格。
 */
.cp-table-wrap .el-table__body td.cp-tag-cell .el-table__indent,
.cp-table-wrap .el-table__body td.cp-tag-cell .el-table__placeholder {
  display: none !important;
}
/*
 * 标签自己**钉住不被压扁**。
 *
 * 【为什么必须显式写】`.cp-tag-row` 是 flex 容器（见 NodeCell.vue 的 .cp-tag-row），
 * `.cp-tag` 是它的 flex 项，默认 `flex-shrink:1`。这一列用户是可以拖窄的
 * （下限见 columns.js 的 PROTOCOL_COL_MIN），拖窄时若允许收缩，标签只会被
 * `.cell` 的 `overflow:hidden` 切掉一截 —— 那正是使用者看到的"字被遮住"。
 * 钉成 `0 0 auto` 之后它始终保持自身宽度：宽度够就完整显示，宽度不够也是
 * 整个标签一起溢出（可被横向滚动看到），不会出现"半个字"。
 */
.cp-table-wrap .el-table__body td.cp-tag-cell .cp-tag-row > .cp-tag {
  flex: 0 0 auto;
}
/*
 * 「别名」列：单元格内容同样必须做成 flex 容器（cp-name-cell 由 cellClass 打上）。
 *
 * 【为什么原来会偏 —— 这是本次的根因】
 * 这一格里有**两个层级不同**的孩子：拖拽抓手 `⠿`（`.cp-grip`，`display:inline-flex`，
 * 行内级）与名字盒 `.cp-name`（`display:flex`，**块级**）。行内级盒子后面跟一个块级
 * 盒子时，浏览器会在两者之间插入一个匿名块：它们**不可能**排在同一行。于是这一格的
 * 内容被排成两行 ——
 *     第 1 行：抓手（`opacity:0`，平时看不见，但**照样占一行的高度**）
 *     第 2 行：`.cp-name`（名字真正画在这里）
 * 真机实测（1180×740，清理过的隔离配置）：
 *     · 整行被撑到 37.38px（CSS 里写的是 `td { height: 34px }`）；
 *     · 名字行盒的中心比行中心低 8.5px，**墨迹**中心低 10.3~10.8px；
 *     · 名字下面只剩 0px，上面却有 22px —— 就是使用者看到的"贴着下边框"。
 * 同一行其它列没有第二个块级盒子，所以一直是正的（类型列 -0.5px、延迟列 -0.6px）：
 * 这也解释了为什么"只有别名列看起来偏下"。
 *
 * 【改法】把这一格的 .cell 变成 flex 容器：抓手与 `.cp-name` 成为**并列的 flex 项**，
 * 由 `align-items: center` 一起居中，那一行"抓手行"自然消失，行高回到 CSS 写的 34px。
 *
 * 【为什么抓手要钉住不收缩】flex 项默认可收缩：别名很长时 14px 的抓手会被压窄
 * （实测被压到 9.8~10.5px），抓手的位置与命中区就跟着变了。钉成 `0 0 auto` 之后
 * 它仍是 14×13、左边缘仍在单元格内容起点（实测 x 110→124，与改前一致）。
 *
 * 【改名文字为什么会右移 16px】抓手本来就是"常驻占位、只过渡透明度"（见 NodeCell.vue
 * 的说明），它占的是行内 16px（宽 14px + 右外边距 2px）。改前它在自己那一行上，
 * 这 16px 没有从名字里扣掉；现在两者真的并排了，名字就从 123px 变成 139px 起画。
 * 这正是那段注释里"代价是别名整体右移一点点"的原意，不是本次新引入的行为。
 */
.cp-table-wrap .el-table__body td.cp-name-cell .cell {
  display: flex;
  align-items: center;
}
.cp-table-wrap .el-table__body td.cp-name-cell .cp-grip {
  flex: 0 0 auto;
}
/*
 * 【同一格里还有一处"看着像省略号、其实是硬切断字"的坑，根因不在这一条】
 * 名字过长时 `.cp-name` 正好占满这一格的剩余宽度，名字 span 的右边界与
 * `.cell` 的裁剪边界重合（实测 132px 列宽下两者都在相对 121.00px 处），
 * 于是 `text-overflow:ellipsis` 画的"…"被 `.cell` 的 overflow:hidden 切掉半颗，
 * 屏幕上就是"最后一个字被硬切"。修法是给 `.cp-name` 预留一点宽度
 * （见 src/styles.css 的 .cp-name：padding-right + 逐档实测数字）。
 * 这里只改"谁居中/谁不收缩"，**没有**动抓手的位置与命中区（仍 14×13、
 * 左边缘仍在单元格内容起点），行高也仍是 34px。
 */
.cp-group-more {
  font-size: 12px;
  color: var(--cp-brand);
  border-bottom: 1px dashed var(--cp-brand);
  white-space: nowrap;
  cursor: pointer;
}
.cp-group-more:hover {
  opacity: 0.8;
}
.cp-group-action {
  display: inline-flex;
  align-items: center;
  padding: 2px 6px;
  border-radius: 6px;
  color: var(--cp-text-2);
  cursor: pointer;
}
.cp-group-action:hover {
  background: var(--cp-brand-soft);
  color: var(--cp-brand);
}
.cp-tag.is-warn {
  color: var(--cp-warning);
  border-color: var(--cp-warning);
}

/* ------------------------------------------------------------------
   组头滑出后的浮动按钮（贴右边缘，竖向两个）
   ------------------------------------------------------------------ */
.cp-sticky-group {
  position: absolute;
  right: 14px;
  top: 50%;
  transform: translateY(-50%);
  z-index: 6;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 8px 6px;
  border-radius: 10px;
  background: var(--cp-panel);
  border: 1px solid var(--cp-border);
  box-shadow: 0 6px 18px rgba(0, 0, 0, 0.14);
  max-width: 132px;
}
.cp-sticky-name {
  font-size: 11px;
  color: var(--cp-text-3);
  max-width: 120px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-sticky-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 4px 8px;
  font-size: 12px;
  color: var(--cp-text-2);
  background: transparent;
  border: 1px solid var(--cp-border);
  border-radius: 8px;
  cursor: pointer;
}
.cp-sticky-btn:hover {
  color: var(--cp-brand);
  border-color: var(--cp-brand);
}
.cp-fade-enter-active,
.cp-fade-leave-active {
  transition: opacity 0.15s ease;
}
.cp-fade-enter-from,
.cp-fade-leave-to {
  opacity: 0;
}

/* ------------------------------------------------------------------
   列顺序拖拽的视觉反馈
   ------------------------------------------------------------------ */
/*
 * "已捏住"（pointerdown 到 pointerup 之间，还没开始拖也算）。
 *
 * 【为什么按下就要有反馈】使用者反馈原话的意思是"分不清按下和悬浮"，所以这里不能再等
 * 任何条件：按下那一刻底色就压深一层，配合 styles.css 里的 grabbing 光标，
 * "捏住了"是当场可见的。它同时也是拖动前的准备态（真开始拖会换挂 .cp-col-dragging）。
 *
 * 【右下角那个列宽热区怎么办】这一态里指针若正好滑到右边缘 8px 内，Element Plus 会给
 * 它自己和子元素写 inline 的 col-resize；这里**不**去抢（没加 !important）——
 * 那一刻用户要的就是改列宽，让列宽光标露出来反而更诚实。真按下热区根本进不了这一态
 * （见 onHeaderPointerDown 的最后一道判断）。
 */
.cp-table-wrap .el-table__header th.cp-col-pressing {
  background: var(--cp-brand-soft);
}
/*
 * 正在被搬走的那一列。
 *
 * 【为什么不是只有 opacity】原来只做了半透明，使用者反馈"看不出来"。这里叠了三层，
 * 都用 --cp-* 变量（跟着明暗主题走），且**只改颜色/阴影、不改尺寸** ——
 * 表头盒子一变形，列宽热区（右边缘 10px）和插入竖线立刻跟着错位：
 *   - 背景：品牌色淡淡一层，比周围列"亮"一点；
 *   - 左右描边：给这一列封个边，一眼能框出"搬的是它"；
 *   - 轻微下沉阴影：像被拎起来了一点，但不至于花哨。
 * 半透明保留：让下面那层文字的"搬走了"感觉还在。
 */
.cp-table-wrap .el-table__header th.cp-col-dragging {
  opacity: 0.45;
  background: var(--cp-brand-soft);
  border-left: 1px solid var(--cp-brand);
  border-right: 1px solid var(--cp-brand);
  box-shadow: 0 2px 8px rgb(0 0 0 / 12%);
}
/*
 * 插入位置的竖线。
 *
 * 【为什么是 fixed】它是 document.body 的直接子元素、用**视口坐标**定位
 * （原因见 placeDropLine）。换成 absolute 就会被 .cp-table-wrap 的
 * overflow: hidden 裁掉，或者按别的定位祖先算错位置。
 */
.cp-col-dropline {
  position: fixed;
  display: none;
  width: 2px;
  background: var(--cp-brand);
  box-shadow: 0 0 6px var(--cp-brand-soft);
  pointer-events: none; /* 别抢拖动中的指针事件 */
  z-index: 3000;
}
/*
 * 拖动期间禁掉文本选择：否则按住表头往左/往右拖，会把表头文字选中一片蓝。
 *
 * 攥住手的光标放在 styles.css（那里和"悬浮 grab / 固定列 default"写在一起，
 * 三态光标才读得全）；!important 的原因也写在那边。
 */
body.cp-col-reordering {
  user-select: none;
}

/* ------------------------------------------------------------------
   节点行拖拽的视觉反馈
   ------------------------------------------------------------------ */
/*
 * 被拖动的那一行。
 *
 * 【为什么只改颜色/描边、不改尺寸】行高一变，插入横线的坐标、命中判定的行矩形
 * 全都要跟着重算，而且表体每秒还会被重建一次 —— 尺寸一动就一定会看到错位。
 * 背景 + 左侧描边足够表达"搬的是它"，也不花哨。
 */
.cp-table-wrap .el-table__body tr.cp-row-dragging > td.el-table__cell {
  background: var(--cp-brand-soft) !important;
  opacity: 0.72;
}
.cp-table-wrap .el-table__body tr.cp-row-dragging > td.el-table__cell:first-child {
  box-shadow: inset 2px 0 0 var(--cp-brand);
}
/*
 * 拖到某个组头上：整条组头高亮，表示"放进这个组"。
 * 用 outline 而不是 border/背景：组头行本来就有自己的底色与边框，
 * outline 不参与布局（不会让整行变高、把下面的行推走）。
 */
.cp-table-wrap .el-table__body tr.cp-group-row.cp-drop-group > td.el-table__cell {
  background: var(--cp-brand-soft) !important;
  box-shadow: inset 0 0 0 2px var(--cp-brand);
}
/*
 * 插入位置的横线（行间 = 插到该行前/后）。
 *
 * 【为什么是 fixed + 视口坐标】与列拖拽那根竖线同一个理由：它是 body 的直接子元素，
 * 用 fixed 才不会被 .cp-table-wrap 的 overflow: hidden 裁掉，也不会因为滚动而错位
 * （滚动时 onScroll 会重画）。
 */
.cp-node-dropline {
  position: fixed;
  display: none;
  height: 2px;
  background: var(--cp-brand);
  box-shadow: 0 0 6px var(--cp-brand-soft);
  pointer-events: none; /* 别抢拖动中的指针事件 */
  z-index: 3000;
}
/* 拖动节点期间禁掉文本选择（与列拖拽同一套处理：按住抓手横着拖不该选中文字）。 */
body.cp-row-reordering {
  user-select: none;
}
</style>
