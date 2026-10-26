/**
 * 「这个节点属于哪个分组」与「能选哪些分组」的判据。
 *
 * 【为什么抽成单独的模块】这套判据要同时服务三个地方：列表按分组归堆（store.js）、
 * 编辑/新增对话框的「分组」下拉（NodeDialog.vue）、右键菜单的「移到分组」。写在
 * 组件里就只能靠手点验证，而这里恰恰有一处**很容易写反**的规则：
 *
 *   订阅带进来的节点（subId 非空）的归属只由订阅推导；手动添加的节点（subId 为空）
 *   才可以自己选一个分组。
 *
 * 【为什么现在两种节点都能选全部组，以及"选了自己那条订阅"为什么要当没改】
 * 让订阅节点选一个别的组 = **把它从订阅里取出来**变成手动节点（清 SubID）。
 * 这件事本身是对的（拖动那条路已经这么做、并且逐条测过了），所以下拉不再禁用、
 * 也不再把选项砍成一个。但"选回它自己所属的那条订阅"绝不能当成一次改动：
 * 那个取值与它现在的归属完全一致，用户没表达任何意图，此时若顺手清掉 SubID，
 * 就是凭空把一个订阅节点变成手动节点 —— 界面上完全看不出来。所以判据是
 * 拿**取值与当前 subId 比**（见 nodedrag.js 的 nodeGroupChangeNeedsExtract），
 * 不是"它是不是订阅节点"。
 *
 * 【没有验到的】这里没有 DOM、没有 Element Plus：下拉长什么样、点保存之后
 * 网络请求有没有真的发出去，都不在这个文件的范围内（见 tests/nodegroup.test.mjs
 * 末尾对组件文本契约的检查）。
 */

/**
 * "手动节点"那一组的固定 ID。
 *
 * 必须与 store.js 的 GROUP_MANUAL 一致 —— 它同时是 el-select 的取值与列表分组的键，
 * 两处对不上会表现为"选完手动分组，节点跑到一个空组里"。用一个带下划线的名字是为了
 * 不与后端生成的订阅 ID（随机串）撞名。
 */
export const MANUAL_GROUP_ID = '__manual'

/**
 * 旧名字（store.js 历史上导出过它，别的模块与测试按这个名字引用）。
 * 保留一个别名，免得为了改个名字去动那些与本次改动无关的文件。
 */
export const GROUP_MANUAL = MANUAL_GROUP_ID

/** 手动组的显示名（后端不提供订阅记录时也要有个能看的名字）。 */
export const MANUAL_GROUP_LABEL = '手动节点'

/**
 * 取一个节点**显示时**归到哪个分组。
 *
 * 优先用后端算好的 groupKey（internal/app 的 NodeView.GroupKey）：判据只能有一份，
 * 前端再推导一次迟早与后端漂移。拿不到时（老后端、单测里的裸对象）退回本地推导。
 *
 * 【注意手动节点归到手动组时 groupKey 是空串】空串是"手动组"的标识，不是"没有分组"；
 * 这里把它换成 MANUAL_GROUP_ID，让返回值永远是一个可直接当分组键用的非空字符串。
 */
export function nodeGroupKey(node) {
  if (!node) return MANUAL_GROUP_ID
  const key = node.groupKey !== undefined && node.groupKey !== null ? node.groupKey : (node.subId || '')
  return key || MANUAL_GROUP_ID
}

/**
 * 这个节点是不是"订阅带进来的"。分组能不能改，只由它决定。
 *
 * 判据是 subId 而不是 groupKey：手动节点被放进订阅分组时 groupKey 非空，
 * 但它**仍然是手动节点**（订阅刷新不会动它）。
 */
export function isSubNode(node) {
  return !!node && !!String(node.subId || '').trim()
}

/** 节点当前被用户设过的分组（空串 = 手动组）。只有手动节点有值。 */
export function nodeGroupValue(node) {
  if (!node || isSubNode(node)) return ''
  return String(node.group || '').trim()
}

/**
 * 下拉里列出的分组。
 *
 * 顺序与列表里的分组顺序一致：手动组在最前，然后按后端给的 Sort（再退到字母序，
 * 让顺序至少是稳定的）。停用的订阅也算合法目标 —— 它只是不自动更新，分组与节点都还在。
 *
 * 【为什么传进来的 subscriptions 要容错】它来自 store（异步加载），初始是空数组；
 * 而写成 `subscriptions || []` 之外还得容忍元素缺 id 的脏数据（后端结构变了、
 * 或手工拼的测试数据）。
 */
export function groupOptions(subscriptions, node) {
  const out = []
  out.push({ value: MANUAL_GROUP_ID, label: MANUAL_GROUP_LABEL, disabled: false })

  const subs = Array.isArray(subscriptions) ? subscriptions.slice() : []
  const norm = []
  for (const s of subs) {
    const sub = (s && s.subscription) || {}
    const id = String(sub.id || '').trim()
    if (!id || id === MANUAL_GROUP_ID) continue
    norm.push({ id, name: String(sub.name || '').trim() || '订阅', sort: Number(sub.sort) || 0 })
  }
  norm.sort((a, b) => (a.sort - b.sort) || a.name.localeCompare(b.name))

  // 【这里为什么要用 nodeGroupKey 而不是 nodeGroupValue】兜底问的是"下拉里显示的
  // 那个取值在不在列表里"，而对话框显示的是 nodeGroupKey：订阅节点是它的 subId
  // （nodeGroupValue 对它恒为空串）。用错了的话，订阅表还没加载完（store 的订阅是
  // 异步来的，而节点列表可能先到）时兜底项不会补，下拉显示成"没选"，用户一按保存
  // 就把归属改掉了 —— 正是这一支要防的事。
  const current = nodeGroupKey(node)
  for (const g of norm) {
    out.push({ value: g.id, label: g.name, disabled: false })
  }
  // 【为什么要兜住"当前分组不在列表里"这一种】订阅可能刚被删掉，而这一行还留着
  // 那个分组 ID（后端会在下一次写入时清掉它）。此时下拉里必须有一个与当前值对得上
  // 的选项，否则 el-select 会显示成"没选"，用户一按保存就把归属**悄悄改掉**了。
  if (current && !out.some((o) => o.value === current)) {
    const fallback = String(node?.groupName || '').trim()
    out.push({ value: current, label: `${fallback || '已删除的分组'}（已不存在）`, disabled: false })
  }
  return out
}

/**
 * 把下拉的取值变成落盘用的 group 字段：手动组写成空串。
 *
 * 【为什么不能把 MANUAL_GROUP_ID 直接存进配置】后端把空串定义为"手动节点那一组"
 * （见 config.Node.Group）；存一个前端哨兵值进去，配置里就会多出一个永远查不到
 * 的订阅 ID，校验还会报"所属分组已不存在"。
 */
export function groupValueToField(value) {
  const v = String(value ?? '').trim()
  return v === MANUAL_GROUP_ID ? '' : v
}

/**
 * 校验一个分组取值是否可接受（保存前用，避免把非法值写到后端）。
 *
 * 返回空串表示没问题，否则是给用户看的原因。
 */
export function validateGroupChoice(value, options) {
  const v = String(value ?? '').trim()
  if (!v) return '请选择分组'
  if (!Array.isArray(options) || !options.length) return '当前节点不能修改分组'
  if (!options.some((o) => o.value === v)) return '这个分组已不存在，请重新选择'
  if (options.find((o) => o.value === v)?.disabled) return '这个分组不能作为目标'
  return ''
}
