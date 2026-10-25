/**
 * 列表列的元信息。
 *
 * 默认显示的就是产品要求的 8 列（类型、别名、本地端口、地址、远程端口、
 * 传输协议、延迟、速度）；其余的通过「列显示」多选打开。
 *
 * 【宽度模型】
 *   - 每一列都有 `width`（初始宽度，可拖拽调整）
 *   - `min` 是拖拽下限（保证至少能看到一个汉字）
 *   - **最右边那一列是"填充列"**：它不吃 `width`，而是自动占满右侧剩余空间。
 *     这样任何一列被拖窄省出来的空间都会被它吸收，永远不会在表格右边
 *     冒出一条留白（见 NodeTable.vue 里的 widthOf / minWidthOf）。
 *     代价是"把它自己拖窄"在空间还有富余时看不出变化 —— 这是刻意的，
 *     拖它实际改的是它的最小宽度。
 *
 * 【首次打开为什么不直接用上面的 width】`width` 是按"够宽的大屏"定的：
 * 八列加满是 1142px，而在 1280 这类小屏上（扣掉竖向滚动条与边框）只剩 ~1265px，
 * 更小的窗口就更紧 —— 于是表头文字（比如「延迟(ms)」）会被挤成两行。
 * 现在的做法是：**没有用户自定义列宽时**按可用宽度重新分配，每列不透支
 * `columns.js` 里的 `min`（见 columnfit.js 的 fitColumnWidths）。
 * 一旦用户拖过列宽，就完全按用户的值来，不再参与自适应。
 */

/**
 * 拖拽列宽的下限。
 *
 * Element Plus 自己在拖拽时只做了 `Math.max(列左边界 + 30, ...)` 的钳制，
 * 也就是**允许把一列拖到只剩 30px**。30px 在左右各 10px 的单元格内边距下
 * 只剩 10px 文字区，一个汉字（约 13px）会被切掉一半 —— 看起来就是"列叠在一起"。
 * 所以下限由我们自己定，并在 header-dragend 里钳制（见 NodeTable.vue）。
 */
export const MIN_COL_WIDTH = 56
/** 上限：避免手滑把一列拖到把其它列全挤出屏幕。 */
export const MAX_COL_WIDTH = 900

/** 默认可见的列，顺序即产品要求顺序。 */
export const DEFAULT_VISIBLE = [
  'protocol',
  'name',
  'listenPort',
  'server',
  'port',
  'transport',
  'latency',
  'speed',
]

/**
 * 永远排在最前面的三列。
 *
 * 【为什么要钉死】用户扫列表靠的就是"什么协议、叫什么、本地端口多少"这一组信息，
 * 它们必须在同一个位置。所以这三列既不参与拖动，也不许别的列被拖到它们前面去
 * （钳制见下面的 moveColumn）。
 */
export const FIXED_LEADING = ['protocol', 'name', 'listenPort']

/** 全部可选列。 */
export const ALL_COLUMNS = [
  { key: 'state', label: '状态', width: 88, min: 56, align: 'center' },
  { key: 'protocol', label: '类型', width: 106, min: 56 },
  { key: 'name', label: '别名', width: 208, min: 72 },
  { key: 'listenPort', label: '本地端口', width: 100, min: 90, align: 'right' },
  { key: 'server', label: '地址', width: 300, min: 80 },
  { key: 'port', label: '远程端口', width: 96, min: 90, align: 'right' },
  { key: 'transport', label: '传输协议', width: 122, min: 90 },
  { key: 'latency', label: '延迟(ms)', width: 94, min: 92, align: 'right' },
  { key: 'real', label: '真连接(ms)', width: 106, min: 108, align: 'right' },
  { key: 'speed', label: '速度(MB/s)', width: 116, min: 104, align: 'right' },
  { key: 'exitIp', label: '出口 IP', width: 134, min: 76 },
  { key: 'today', label: '今日统计', width: 106, min: 90, align: 'right' },
  { key: 'lastUsed', label: '最近使用', width: 152, min: 90, align: 'right' },
  { key: 'createdAt', label: '创建时间', width: 152, min: 90, align: 'right' },
  { key: 'remark', label: '备注', width: 180, min: 72 },
  { key: 'front', label: '前置', width: 200, min: 72 },
  { key: 'tls', label: 'TLS', width: 64, min: 56, align: 'center' },
  { key: 'activeConn', label: '活动连接', width: 94, min: 90, align: 'right' },
  { key: 'totalConn', label: '累计连接', width: 94, min: 90, align: 'right' },
]

/**
 * 列的默认顺序：固定三列打头，其余按 ALL_COLUMNS 的声明顺序。
 *
 * 【为什么不直接用 ALL_COLUMNS 的顺序】那张表是按"重要程度"排的（state 写在最前），
 * 而渲染顺序必须让固定三列在最前 —— 两件事。混用的话，用户一勾上「状态」，
 * 它就会插到「类型」前面去。
 */
export const DEFAULT_ORDER = [
  ...FIXED_LEADING,
  ...ALL_COLUMNS.filter((c) => !FIXED_LEADING.includes(c.key)).map((c) => c.key),
]

/** 按 key 取列定义。 */
export function columnByKey(key) {
  return ALL_COLUMNS.find((c) => c.key === key)
}

/**
 * 把任意一份"列顺序"整理成一份合法且完整的顺序。
 *
 * 【为什么必须有这一步】顺序存在 localStorage 里，而列的目录会随版本变（加列、去列），
 * 存下来的东西永远不能直接信。这里保证：未知 key 丢掉、重复的合并、目录里新增
 * 但存储里没有的列补到尾部（不能因为"没存过"就整列消失）、固定三列强制归位。
 * 于是哪怕存进去的是一串垃圾，也只是回落到一份可用的顺序，不会让表格少列或者报错。
 */
export function normalizeColumnOrder(list) {
  const known = ALL_COLUMNS.map((c) => c.key)
  const out = []
  for (const k of Array.isArray(list) ? list : []) {
    if (typeof k === 'string' && known.includes(k) && !out.includes(k)) out.push(k)
  }
  for (const k of known) {
    if (!out.includes(k)) out.push(k)
  }
  return [...FIXED_LEADING, ...out.filter((k) => !FIXED_LEADING.includes(k))]
}

/**
 * 把 dragKey 这一列移到 targetKey 的前面（placeAfter=false）或后面（placeAfter=true）。
 *
 * 纯函数：不碰 store、不碰 DOM。拖拽的"落点是谁"由组件算，顺序怎么变全在这里，
 * 这样顺序规则（尤其"不许插到固定三列前面"）只有一处实现，也就只有一处会错。
 * 返回值一定是 normalizeColumnOrder 规范化过的，调用方可以直接存。
 */
export function moveColumn(order, dragKey, targetKey, placeAfter) {
  const base = normalizeColumnOrder(order)
  // 固定三列根本不该被拖动；真被调到了也原样返回，不做任何变化。
  if (FIXED_LEADING.includes(dragKey)) return base
  const list = base.filter((k) => k !== dragKey)
  const at = list.indexOf(targetKey)
  if (at < 0) return base
  // 【钳制】插入点不能落在固定三列里（索引 0~2），否则把「备注」拖到最左端
  // 就等于把「类型」挤成了第二列。越过固定三列的落点统一算作"紧跟在它们后面"。
  const index = Math.max(FIXED_LEADING.length, at + (placeAfter ? 1 : 0))
  list.splice(index, 0, dragKey)
  return normalizeColumnOrder(list)
}

// ---------------------------------------------------------------------------
// 格式化
// ---------------------------------------------------------------------------

/** 字节数 -> KB/MB/GB/TB/PB（最小单位 KB，和后端 FormatBytes 口径一致）。 */
export function formatBytes(n) {
  if (!n || n <= 0) return '0 KB'
  const units = ['KB', 'MB', 'GB', 'TB', 'PB']
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  if (v >= 100) return `${v.toFixed(0)} ${units[i]}`
  if (v >= 10) return `${v.toFixed(1)} ${units[i]}`
  return `${v.toFixed(2)} ${units[i]}`
}

/** 毫秒 -> 带单位的文本，0 视为"没有数据"。 */
export function formatMs(v) {
  if (!v || v <= 0) return ''
  return String(v)
}

/** 速度 -> 保留两位。 */
export function formatSpeed(v) {
  if (!v || v <= 0) return ''
  return v >= 100 ? v.toFixed(0) : v.toFixed(2)
}

/** 时间戳 -> 相对时间（刚刚 / 3 分钟前 / 昨天 12:03 ...）。 */
export function formatWhen(ts) {
  if (!ts) return ''
  const t = new Date(ts)
  if (Number.isNaN(t.getTime()) || t.getFullYear() < 2000) return ''
  const now = Date.now()
  const diff = now - t.getTime()
  if (diff < 60_000) return '刚刚'
  if (diff < 3_600_000) return `${Math.floor(diff / 60_000)} 分钟前`
  const sameDay = new Date(now).toDateString() === t.toDateString()
  const hhmm = `${String(t.getHours()).padStart(2, '0')}:${String(t.getMinutes()).padStart(2, '0')}`
  if (sameDay) return `今天 ${hhmm}`
  const yesterday = new Date(now - 86_400_000)
  if (yesterday.toDateString() === t.toDateString()) return `昨天 ${hhmm}`
  const y = t.getFullYear() === new Date(now).getFullYear() ? '' : `${t.getFullYear()}-`
  return `${y}${String(t.getMonth() + 1).padStart(2, '0')}-${String(t.getDate()).padStart(2, '0')} ${hhmm}`
}

/** 时间戳 -> 绝对时间（悬停提示用）。 */
export function formatFullTime(ts) {
  if (!ts) return ''
  const t = new Date(ts)
  if (Number.isNaN(t.getTime()) || t.getFullYear() < 2000) return ''
  const p = (n) => String(n).padStart(2, '0')
  return `${t.getFullYear()}-${p(t.getMonth() + 1)}-${p(t.getDate())} ${p(t.getHours())}:${p(t.getMinutes())}:${p(t.getSeconds())}`
}
