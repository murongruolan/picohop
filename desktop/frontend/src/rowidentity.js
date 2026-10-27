/**
 * 行级视觉状态（悬停高亮）**只按行身份**决定，绝不按下标。
 *
 * ---------------------------------------------------------------------------
 * 【为什么单独一个模块，而且只做一件事】
 * ---------------------------------------------------------------------------
 * 这次要修的病：鼠标压在「手动节点」上的时候，**下面隔着分组头**的
 * 「kc 分组第一个节点」也会跟着变色。取证结论（`.cache/hoverprobe/` 里有两轮
 * 逐行取证的原文）：
 *
 *   1. 出问题的那一行 `classList` 里**没有** `hover-row`、没有 `current-row`、
 *      没有我们的 `cp-row-*`（原文见报告）——也就是说它没有被**任何一个 JS 加类**；
 *   2. 但它的 td 计算底色变成了 `rgba(79, 124, 255, 0.1)`，正来自
 *      Element Plus 那条 `:hover` 伪类规则
 *      （`.el-table--enable-row-hover .el-table__body tr:hover > td.el-table__cell`）。
 *
 *   所以这是**伪类**问题，不是"JS 按下标加类"问题。伪类的判定权在浏览器手里
 *   （它自己维护一份命中测试缓存），而我们的表体每秒都会被 stats 事件重建一次；
 *   缓存与真实布局一旦错开，就会出现"指针在 A 行、B 行也被算作 :hover"
 *   —— 同一个指针位置可以同时命中两个元素，于是**两行同时亮**。
 *
 *   我们改不了浏览器的命中测试缓存，但可以**不再依赖它**：
 *   把行的悬停高亮改成由我们按**行身份**（节点 id / 组 id）显式点亮**恰好一行**。
 *   `:hover` 只用来产生事件，绝不用来决定"哪一行亮"。
 *
 * ---------------------------------------------------------------------------
 * 【为什么必须按身份，而不是像 Element Plus 那样按下标】
 * ---------------------------------------------------------------------------
 * Element Plus 内部的 hover 状态存的是**行下标**
 * （`table-body/events-helper.mjs` 的 `handleMouseEnter($index)` →
 * `store.commit('setHoverRow', index)`，再由 `table-body/index.mjs` 的
 * `rows[newVal]` 取行加类）。行集合里夹着分组头行、而且组可以折叠/展开、
 * 还有「显示全部 N 个」会改变渲染条数 —— 下标随时会指向**另一个组**的行。
 * 这里所有判定都只比身份，下标在整条链路上不出现，所以"跨过分组头就撞上
 * 另一个组的第 i 行"这类偶发从根上不可能发生。
 */

/**
 * 一行在"身份空间"里的键。
 *
 * 组行用 `g:<组 id>`、节点行用节点 id。两者前缀不同，所以哪怕某个组 id 恰好等于
 * 某个节点 id 也不会互相点亮（el-table 自己也是这么区分树形父子行的，
 * 见 store.js 的 `id: 'g:' + g.id`）。
 */
export function rowIdentity(row) {
  if (!row) return ''
  if (row.__group) return row.group?.id ? `g:${row.group.id}` : ''
  return row?.id ? String(row.id) : ''
}

/**
 * 这一行此刻该不该点亮。
 *
 * 【为什么入参是"身份字符串"而不是行对象】调用方（NodeTable 的 rowClass）手里
 * 既有行对象、也有鼠标事件那边记下来的身份；两者用同一个字符串比较，
 * 中间没有任何"第几行"的转换。
 *
 * 空目标（鼠标不在任何行上、或那一行没有可用身份）一律返回 false ——
 * 于是"鼠标移开"与"行被删掉"都自然表现为全都不亮，不需要额外的清理路径。
 */
export function rowIsHighlighted(row, targetKey) {
  const key = rowIdentity(row)
  return !!key && key === targetKey
}

/**
 * 一次指针经过之后，应该高亮哪一行。
 *
 * @param {string} currentKey 当前高亮的身份（'' = 没有）
 * @param {string} nextKey    这次指针命中的身份（'' = 不在任何行上）
 * @returns {string} 新的高亮身份
 *
 * 【为什么单独抽出来还值得】"换了行才更新"这条判断决定了响应式写入的次数：
 * 指针在同一行内部移动时每次 pointerover 都会到这里，若不比一下就会反复写
 * 同一个值、让整张表无谓重渲染（这张表每秒本身就还会被重建一次）。
 * 它同时是"最多只有一行亮着"的**唯一**写入点 ——
 * 状态只有一个字符串，不可能同时表达两行。
 */
export function nextHighlightKey(currentKey, nextKey) {
  const next = nextKey || ''
  return currentKey === next ? currentKey : next
}

/**
 * 从指针事件的 target 里取出它落在哪一行上（身份字符串）。
 *
 * 事件委托挂在表格容器上，所以 target 可能是 td / span / 抓手等任意后代；
 * 往上找到最近的 `tr` 再问身份。`.cp-group-row` 与 `tr.el-table__row` 都认
 * （组行整行横跨所有列，点它任何位置都算命中组头）。
 *
 * 【为什么不读 `tr.dataset.rowKey` 就完事】
 * 实测表体 tr 上并没有挂行对象（`tr.__vueParentComponent` 是 undefined），
 * 所以身份只能由**渲染这一行时**写进 DOM 的 `data-row-key` 读回来。而它落在
 * 行内的元素上，不在 tr 上：
 *   · 组行：`.cp-group-cell` 那个 div（整行横跨，只有它一个孩子）；
 *   · 节点行：Element Plus 把 `<td>` 里的内容包在自己的容器里，从组件透传下去的
 *     `data-row-key` 落在**单元格内容**那一层（实测事件 target 是
 *     `<span class="cp-mono cp-ellipsis">`，它 closest('tr') 命中的 tr 上没有该属性）。
 * 所以按"先 tr、再 tr 内第一个带该属性的元素"两级读取；两级都在**这一行内部**找，
 * 拿到的永远是这一行的身份，不可能指到别的行。找不到就给空串（点不亮，绝不猜）。
 */
export function hoverKeyFromEventTarget(el) {
  const tr = el?.closest?.('tr.el-table__row, tr.cp-group-row')
  if (!tr) return ''
  const own = tr.dataset?.rowKey
  if (own) return own
  return tr.querySelector?.('[data-row-key]')?.getAttribute?.('data-row-key') || ''
}

/**
 * Shift 范围选择：从**锚点那一行**到目标那一行之间应该被选中的节点 id。
 *
 * 【为什么锚点必须是 id 而不是下标】原来 store 里存的是 `visibleNodes` 的下标
 * （`anchorIndex`），而那个列表是"筛选 + 分组"的产物：
 *   · 展开/收起任一分组 → 同一批节点的下标整体平移；
 *   · 搜索、切状态筛选 → 列表换了一份。
 * 下标一旦过期，Shift 点下去选中的就是**另一个分组里的另一行**（症状与悬停错行
 * 一样是"高亮的不是我指的那一行"，但路径完全不同）。所以锚点改存节点 id，
 * 每次现算它现在在第几个 —— 下标只在**这一刻**用一次，不跨事件存活。
 *
 * 目标行不在列表里（理论上不该发生）时返回空数组，调用方据此不做任何改动，
 * 绝不退化成一个"猜出来的范围"。
 */
export function shiftRangeIds(nodes, anchorId, targetId) {
  const list = Array.isArray(nodes) ? nodes : []
  const a = list.findIndex((n) => n && n.id === anchorId)
  const b = list.findIndex((n) => n && n.id === targetId)
  if (a < 0 || b < 0) return []
  const from = Math.min(a, b)
  const to = Math.max(a, b)
  return list.slice(from, to + 1).map((n) => n.id)
}
