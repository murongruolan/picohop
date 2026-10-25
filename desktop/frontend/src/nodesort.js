/**
 * 列表「列名点击排序」的全部纯逻辑：三态循环、逐列比较器、组内重排。
 *
 * 【为什么单独一个模块，而不是写在 NodeTable.vue 里】
 *   和 columndrag.js 同一个理由：排序里最容易错的是**比较规则**（别名怎么比、
 *   未分配的端口排哪儿、没测出数值的沉不沉底），而组件里那段代码要先起 Vue
 *   运行时、再搭一张 el-table 才跑得起来，本仓库的测试设施是 node:test（没有 DOM）。
 *   所以把规则抽成纯函数，组件只负责「拿事件 → 问这里 → 改 ref」。
 *
 * 【为什么不让 Element Plus 自己排数据】
 *   我们的表格是**分组树行**：顶层行是分组头，节点挂在它的 children 上
 *   （见 store.tableRows / span-method）。交给 Element Plus 排，它排的是**顶层数组**，
 *   分组头会跟着一起被搬走；而且它排的是 store 里那份数据的引用，
 *   等于把底层顺序改掉了 —— 那样「第三次点击还原」就再也还原不回去。
 *   所以列头用 sortable="custom"：库只负责画箭头、走 asc→desc→null 的循环并把
 *   「哪一列、哪个方向」告诉我们（sortable 是字符串时它直接 return，见 table 的
 *   sortData：`if (!sortingColumn || isString(sortingColumn.sortable)) return data`），
 *   真正的排序由这里在**视图层**另做一份。
 *
 * 【排序状态为什么不进 store】
 *   它是「这一次看到哪儿了」，不是用户意图；存进 store 就等于多一份会漂移的
 *   底层顺序。只放一个 ref：关掉排序时直接拿 store 原样的行，天然就是原样。
 */

/**
 * 可以排序的四列。
 *
 * 其余列要么是标签/文本（类型、传输协议、地址…），要么是「今日统计」这种
 * 汇总值，点它们排序没有使用价值，保持原样（连箭头都不给）。
 */
export const SORTABLE_KEYS = ['name', 'listenPort', 'latency', 'speed']

/**
 * 别名用的排序器。
 *
 * 【为什么必须用 Intl.Collator，而不是 `a < b`】
 *   1. `'<'` 比的是 UTF-16 码点：中文会按**码点**排（一看就是乱序），而 Collator
 *      在 zh 这类语言环境下按**拼音**排；
 *   2. 我们的别名形如 `🇭🇰 香港-Sha Tin A3 …`、`A9(x1)`、`B7(x1)` ——
 *      既有 emoji 前缀又有数字后缀。码点比较会把 emoji 全部甩到最前/最后，
 *      而且 `A10 < A9`（逐字符比较，'1' < '9'）。
 *      `numeric: true` 让数字段按**数值**比，于是 A9 排在 A10 前面；
 *   3. `sensitivity: 'base'` 让大小写与全半角不参与区分（HKBN 与 hkbn 同序），
 *      这符合「名字看起来一样就当作一样」的直觉。
 *
 * 【locale 为什么写成候选数组】没有完整 ICU 的精简运行时里 zh-Hans-CN 可能不存在，
 * 传数组让运行环境自己挑第一个能用的，挑不到就是默认排序 —— 不抛错、不崩。
 */
const collator = new Intl.Collator(['zh-Hans-CN', 'zh', 'en'], {
  numeric: true,
  sensitivity: 'base',
})

/** 别名比较：完全相同的名字（Collator 返回 0）由 Array#sort 的稳定性保持原顺序。 */
function compareName(a, b) {
  return collator.compare(String(a ?? ''), String(b ?? ''))
}

/**
 * 「延迟」列显示的那个值。
 *
 * 【为什么这两个函数在这里、并被 NodeCell 复用】
 *   排序必须跟**眼睛看到的**一致：列里显示的是「最近一次测试」的结果
 *   （测真连接就显示真连接、测 TCP 就显示 TCP，由后端的 latencyKind 指明哪次在后）。
 *   这个判定只允许有一处实现 —— 两处各推一份，早晚会出现「箭头说升序、
 *   数字却不是升序」。
 */
export function latestLatency(row) {
  if (!row) return 0
  return row.latencyKind === 'real' ? row.realMs || 0 : row.latencyMs || 0
}

/** 「速度」列显示的那个值（MB/s）。 */
export function displayedSpeed(row) {
  return row?.speedMbps || 0
}

/**
 * 数值列：把「显示成 —」的那些归一成 null。
 *
 * 【为什么用 `!(n > 0)` 而不是 `=== 0`】NodeCell 渲染时的判断就是「真值」
 * （`v-if="latestLatency(row)"` / `v-if="row.speedMbps"`），而 `formatMs` / `formatSpeed`
 * 都把 `<= 0` 当没有数据。负数、NaN、undefined 在这一套里和 0 是一回事，
 * 归一成 null 才能和「显示成 —」严格对齐。
 */
function numericValue(raw) {
  const n = Number(raw)
  return n > 0 ? n : null
}

/**
 * 数值列比较器。
 *
 * 【为什么 null 在**两个方向**都沉底，而不是被方向翻转】
 *   「未分配端口」「没测出延迟」「测速失败」都不是「小」，而是「没有结论」。
 *   如果按普通数值比（把 null 当 0 或者当极小值），用户点升序会看到一串
 *   「未分配」占满第一屏 —— 那是在看噪音，不是在找最快的节点。
 *   所以空值单独占一个「桶」，永远排在最后；方向只作用于有值的那些。
 */
function compareNumber(a, b, dir) {
  const av = a == null
  const bv = b == null
  if (av || bv) {
    if (av && bv) return 0
    return av ? 1 : -1
  }
  return dir === 'ascending' ? a - b : b - a
}

/**
 * 「本地端口」的取值。
 *
 * 【为什么未分配要走 null】这类节点（订阅导入后还没启用）根本不占端口，
 * 单元格里显示的是「未分配」。拿 0 去比会把它排到最前面，看起来就像
 * 「端口 0 是最小的端口」—— 用户要的是把它们统一沉到最后。
 */
function portValue(row) {
  if (row?.portPending) return null
  return numericValue(row?.listenPort)
}

/** 每一列怎么取「用来比较的那个值」。表里没有的列不可排序（列头也不会出现排序态）。 */
const VALUE_OF = {
  name: (row) => String(row?.name ?? ''),
  listenPort: portValue,
  latency: (row) => numericValue(latestLatency(row)),
  speed: (row) => numericValue(displayedSpeed(row)),
}

/** 按列取比较函数。数值列走 compareNumber（空值沉底），别名走 Collator。 */
function comparatorFor(key, dir) {
  const valueOf = VALUE_OF[key]
  if (!valueOf) return null
  if (key === 'name') {
    return (a, b) => {
      const r = compareName(valueOf(a), valueOf(b))
      return dir === 'ascending' ? r : -r
    }
  }
  return (a, b) => compareNumber(valueOf(a), valueOf(b), dir)
}

/**
 * 三态循环：升 → 降 → 关闭（还原）。
 *
 * 纯函数：给「现在排的是哪列、什么方向」和「这次点的是哪列」，返回下一份状态。
 *   - 点的是**另一列** → 从升序开始（旧列的状态整个丢掉，所以旧列的箭头也没了）；
 *   - 点的是**同一列** → ascending → descending → null；
 *   - 第三次回到 null（`key` 也一起清掉），调用方据此把原样的行交回去。
 *
 * 【为什么不自己维护一个计数器】状态就是这两个字段本身，没有第三份真相。
 * 单测可以直接喂序列，不需要先造一个组件。
 */
export function nextSortState(state, key) {
  const same = !!key && state?.key === key
  if (!same) return key ? { key, order: 'ascending' } : { key: '', order: null }
  if (state.order === 'ascending') return { key, order: 'descending' }
  if (state.order === 'descending') return { key: '', order: null }
  // 同一列但方向是空的（比如隐藏列把状态清掉了）：从升序重新开始。
  return { key, order: 'ascending' }
}

/** 这一列现在是否还显示着。visibleKeys 传的是「当前可见的列 key」。 */
function stillVisible(key, visibleKeys) {
  if (!visibleKeys) return true
  const list = typeof visibleKeys === 'function' ? visibleKeys() : visibleKeys
  if (!list || typeof list.includes !== 'function') return true
  return list.includes(key)
}

/**
 * 归一化排序状态：不生效时一律返回 null。
 *
 * 【为什么要这一步】Element Plus 的 default-sort 只认 `prop` 与 `order` 这一对，
 * 而「点过排序的那一列后来被用户隐藏了」完全可能。这时必须当作**没排序**：
 * 箭头不显示（列都不在了）、行交回原样，否则用户会看到一份排过序的列表
 * 却找不到是哪一列在排。
 */
export function activeSort(state, visibleKeys) {
  if (!state?.key || !state?.order) return null
  if (!stillVisible(state.key, visibleKeys)) return null
  return { key: state.key, order: state.order }
}

/**
 * 按分组树行重排节点。
 *
 * 输入是 store.tableRows 那份「组行 + 组内节点」的结构，输出结构完全一样，
 * 只有 **children 的顺序**变了：
 *   - 顶层行的顺序与身份一律不动（分组头待在原地 —— 这是产品要求：按延迟排序
 *     不该把「香港」这一组搬到「日本」前面去）；
 *   - 组行是**新对象**（children 换了顺序，沿用旧对象的话 Vue 的 props 引用没变，
 *     子树可能不重渲染），组头需要的 group / hiddenCount 原样带着；
 *   - 没有生效中的排序时**原样返回 source 本身**（连数组都不复制）：调用方就能保证
 *     「没排序 == store 里那份行」，第三次点击还原是无条件的。
 *
 * 【为什么排的是 group.nodes（完整那批），而不是行里已经截断的 children】
 *   组行里那份 children 是被 GROUP_LIMIT 砍过的（默认每组只渲染前 200 个，
 *   见 store.tableRows）。直接排它的话，只有"前 200 个里的第 1 名"能露出来 ——
 *   第 201 个节点哪怕延迟最低也永远进不了这一屏，排序结果就是错的。
 *   所以这里对 options.limit 的用法是**先排完整列表、再截断**；
 *   hiddenCount 与 store 的算法一致（总数 - 实际给出的个数），所以组头那句
 *   「显示全部 N 个」不会变样。
 */
export function sortRows(rows, state, options = {}) {
  const key = state?.key
  const dir = state?.order
  const cmp = key && dir ? comparatorFor(key, dir) : null
  if (!cmp || !Array.isArray(rows)) return rows

  const limit = Number(options?.limit) > 0 ? Number(options.limit) : 0
  const showAll = options?.showAllKeys
  const isShowAll = (id) => !!showAll && typeof showAll.includes === 'function' && showAll.includes(id)

  return rows.map((row) => {
    const truncated = Array.isArray(row?.children) ? row.children : null
    if (!truncated) return row
    // 折叠的组：children 是空数组，而组对象上仍然挂着全部节点。这里必须原样放过 ——
    // 一旦给它塞回节点，Element Plus 就会认为这一组是"展开"的，
    // 收起的分组会自己张开。
    if (!truncated.length) return row
    // 未截断的完整列表在组对象上；理论上一定在（children 就是从它切出来的），
    // 但不能保证，缺了就退回用行里那份 —— 排得少总好过不排或者崩。
    const groupNodes = row?.group?.nodes
    const full = Array.isArray(groupNodes) && groupNodes.length ? groupNodes : truncated
    // 只复制数组、不复制节点：节点对象是 store 里那一批，排序绝不动它们。
    let next = full.slice().sort(cmp)
    if (limit && !isShowAll(row.group?.id)) next = next.slice(0, limit)
    return { ...row, children: next }
  })
}
