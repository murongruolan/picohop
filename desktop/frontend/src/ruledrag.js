/**
 * 「域名分流」规则行的拖拽排序：**全部纯判定**收在这里。
 *
 * 【为什么单独一个模块，而不是写在 SettingsDialog.vue 里】与 nodedrag.js /
 * columndrag.js 同一个理由：这套逻辑里最容易错的几件事（落点怎么表达、
 * 3px 门槛、拖完吞掉 click）在组件里只能靠真机点出来，而本仓库的前端测试设施是
 * node:test（没有 DOM）。所以判定抽成纯函数，组件只负责「拿坐标 → 问这里 → 改数组」。
 *
 * 【复用哪一套】就是 NodeTable.vue + nodedrag.js 那一套：3px 位移门槛、
 * 悬停抓手、插入指示线、落点用 **id** 表达、拖完吞掉紧随其后的 click。
 * 这里只留规则列表需要的那一小半（不需要分组、不需要自动展开、不需要多选），
 * 不把表格那套整个搬过来。
 *
 * 【落点为什么必须用"邻居 id"表达，而不是屏幕下标】规则列表本身没有截断，
 * 看起来下标也行；但"拖动过程中数组可能已经被别处改过"（例如用户在中途点了
 * 删除、或开关某条规则）会让下标指向另一条规则。id 表达的是"排到谁前面"，
 * 找位置时现查，永远落在用户看到的那两条之间。
 */

/** 按下抓手到"算开始拖"之间允许的位移容差（CSS 像素，逐轴）。与 nodedrag 同一个数。 */
export const RULE_DRAG_TOLERANCE_PX = 3

/** 一维位移是否已经越过容差（含边界：正好等于也算）。 */
export function beyondDragTolerance(from, to, tolerancePx = RULE_DRAG_TOLERANCE_PX) {
  return Math.abs(to - from) >= tolerancePx
}

/** 这次指针移动是否应该让规则行进入拖动状态（逐轴比较，理由见 nodedrag.js）。 */
export function isRuleDragStart(start, current, tolerancePx = RULE_DRAG_TOLERANCE_PX) {
  if (!start || !current) return false
  return (
    beyondDragTolerance(start.x, current.x, tolerancePx) ||
    beyondDragTolerance(start.y, current.y, tolerancePx)
  )
}

/** 指针落在一行里的哪个位置：上半 → 插到这一行**之前**，下半 → 之后。 */
export function ruleDropZone(clientY, rect) {
  if (!rect) return 'after'
  return clientY < rect.top + rect.height / 2 ? 'before' : 'after'
}

/**
 * 把一次拖动换算成"排到哪条规则前面"，并顺手判掉空操作。
 *
 * @param {object} p
 *   - rows      当前规则行（每条带 id），顺序即配置顺序
 *   - draggedId 被拖的那条规则 id
 *   - hit       {id, rect} | null：指针命中的行与它的矩形
 *   - zone      'before' | 'after'：指针落在命中行的上半还是下半
 * @returns {{beforeId: string|null, noop: boolean}|null}
 *   null = 这次指针位置上没有可落的语义；noop = 落点就是它现在的位置（什么都不做）
 *
 * 【返回 null 表示末尾，而不是报错】落点只认"插到某个 id 之前"，所以"插到这一行
 * 之后"统一表达成"插到**下一行**之前"；没有下一行时就是末尾，用 null 表达。
 *
 * 【空操作只有两种情形，而且落点不能靠"插到谁之前"硬算】
 *   上半落在**自己的下一行**上，或下半落在**自己的上一行**上 —— 那两步都等于没动。
 *   除此之外都要真的重排。所以这里同时给出 noop 与"插到谁之前"：
 *   - noop 为真时组件**什么都不做**（不重排数组，`settingsDirty` 也就不会被顶真）；
 *   - 相邻回拖时真正要插到的是**被拖的那一条自己**之前（beforeId = 它自己的 id），
 *     这是"插到上一行之后"唯一准确的表达 —— 让组件去算这一步，就会在
 *     "往前拖一格"时把元素送到自己原来的位置而看起来毫无反应。
 *
 * 【为什么 noop 判定写在纯函数里】"拖回原位"与"拖到下一行之前"在屏幕上看起来
 * 是同一个位置，组件那边判容易差一格；差一格的后果是白白重排一次数组、
 * 用户什么都没改却被要求保存。
 */
export function resolveRuleDrop(p) {
  const rows = Array.isArray(p?.rows) ? p.rows : []
  const hit = p?.hit || null
  const draggedId = p?.draggedId || ''
  if (!hit?.id || hit.id === draggedId) return null
  const hitIdx = rows.findIndex((r) => r.id === hit.id)
  if (hitIdx < 0) return null
  const from = rows.findIndex((r) => r.id === draggedId)

  const before = p.zone === 'before'
  if (from >= 0) {
    if (before && hitIdx === from + 1) return { beforeId: hit.id, noop: true }
    if (!before && hitIdx === from - 1) return { beforeId: rows[from].id, noop: true }
  }
  if (before) return { beforeId: hit.id, noop: false }
  const next = rows[hitIdx + 1]
  return { beforeId: next ? next.id : null, noop: false }
}

/**
 * 按"排到 beforeId 之前"重排一份**新数组**。
 *
 * @param {Array} rules    当前规则数组
 * @param {string} id      被移动的规则 id
 * @param {string|null} beforeId 目标位置（null = 末尾）
 * @returns {Array} 新数组（原数组不动；调用方整份写回 v-model 绑定的字段）
 *
 * 【为什么返回新数组而不是就地改】规则列表是 v-model 绑在表单上的，就地改
 * 不会触发 Vue 的重渲染条件（数组引用没变）。返回新数组让"改了什么"一眼可见。
 */
export function moveRule(rules, id, beforeId) {
  const list = Array.isArray(rules) ? rules.slice() : []
  const from = list.findIndex((r) => r.id === id)
  if (from < 0) return list
  // 【为什么要按 id 现查目标下标，而不是"先删再按旧下标插"】删除会让后面的
  // 下标整体前移；用删除**之后**的数组去查 beforeId 才落在用户看到的那两条之间。
  const [item] = list.splice(from, 1)
  if (!beforeId) {
    list.push(item)
    return list
  }
  const to = list.findIndex((r) => r.id === beforeId)
  if (to < 0) {
    list.push(item)
    return list
  }
  list.splice(to, 0, item)
  return list
}

/**
 * 纯前端补一个稳定的行 id。
 *
 * 【为什么规则要有 id，尽管配置里没有这个字段】拖拽落点必须用 id 表达（见文件
 * 顶部）。配置里的 Rule 只有 type/value/action/enabled 四个字段，而"两条一模一样的
 * 规则"是完全合法的输入，用下标或内容当 id 都会串行。
 *
 * 【为什么用递增计数 + 前缀】不需要全局唯一，只需要"这份列表内不重名、且跨渲染
 * 稳定"。计数器按组件实例走，所以不会与后端的任何 id 撞车。
 */
export function makeRuleId(seq) {
  return `r${seq}`
}

/**
 * 保证每一行都有 id（读回配置时用）。
 *
 * 【为什么读回时要补，而不是只在新增时补】老配置与手工编辑过的配置里都没有
 * id（它不落盘）。读回来统一补一遍，拖拽与增删才有稳定坐标可用。
 */
export function ensureRuleIds(rules, nextSeq = 1) {
  let seq = nextSeq
  return (Array.isArray(rules) ? rules : []).map((r) => {
    if (r && typeof r.id === 'string' && r.id) return r
    const id = makeRuleId(seq++)
    return { ...(r || {}), id }
  })
}

/** 提交给后端之前去掉 id（它纯粹是界面坐标，不进配置）。 */
export function stripRuleIds(rules) {
  return (Array.isArray(rules) ? rules : []).map((r) => ({
    type: r?.type || '',
    value: r?.value || '',
    action: r?.action || '',
    enabled: r?.enabled !== false,
  }))
}
