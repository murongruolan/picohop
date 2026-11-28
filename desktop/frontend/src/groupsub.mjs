/**
 * 分组（订阅）右键菜单：删除订阅的"会删谁、谁受影响、文案怎么说"。
 *
 * 【为什么抽成纯函数】T2.8 的 bug 不是文案问题，而是**整条点击链路是哑的**：
 * 两个删除项被写成了"工厂函数"（`(alsoNodes) => run(...)`），模板里 `@click`
 * 只是把工厂产出的包装函数丢掉，一行都没执行。修完之后必须能单测锁住"到底删谁、
 * 提示说什么"，而不是再靠人点一遍看有没有反应。
 *
 * 判据口径（与后端 `DelteSubscription` 对齐，见 internal/app/subscribe.go）：
 *   - "这条订阅下的节点" = `node.subId === 订阅ID`（后端就是按 SubID 找的）；
 *   - 保留节点时后端把 `SubID` 清空、并把手工归到该订阅组的 `Group` 也清空
 *     → 两类都落回最上面的「手动节点」组，配置与端口不动；
 *   - 连同节点删除时走 `DeleteNodes`：正在运行的先 `Stop()`，
 *     其它以它们为前置的节点前置改回「直连」。
 */

/**
 * 算出这次删除会牵涉到谁。
 *
 * @param {{id:string, name?:string}} group 分组对象（`id` 就是订阅 ID）
 * @param {Array<object>} nodes 全部节点（store.nodes，不是筛选后的可见节点）
 * @returns {{subId:string, ids:string[], total:number, running:string[],
 *            dependents:string[], keepAsManual:boolean}}
 */
export function groupDeleteTargets(group, nodes = []) {
  const subId = String((group && group.id) || '')
  const list = Array.isArray(nodes) ? nodes.filter(Boolean) : []
  if (!subId) return { subId: '', ids: [], total: 0, running: [], dependents: [], keepAsManual: false }

  const ids = []
  const running = []
  for (const n of list) {
    if (String(n.subId || '') !== subId) continue
    ids.push(n.id)
    // active 是"用户希望它在跑"，state 是"实际跑起来了" —— 提示按 active 算，
    // 才不会漏掉"点了激活但启动失败"的那种，它对用户同样是"正在运行的东西"。
    if (n.active) running.push(n.name || n.id)
  }

  const want = new Set(ids)
  const dependents = []
  for (const n of list) {
    if (want.has(n.id)) continue
    if (n.front && want.has(n.front)) dependents.push(n.name || n.id)
  }

  return { subId, ids, total: ids.length, running, dependents, keepAsManual: true }
}

/**
 * 确认框文案。
 *
 * 【为什么要把"去哪儿"写死在文案里】主人实测时就卡在"删了订阅我的节点还有没有、
 * 跑哪去了"这个问题上。后端行为是确定的（解绑 → 手动节点），文案不该让人猜。
 *
 * @param {{name?:string, total?:number, running?:string[], dependents?:string[],
 *         alsoNodes?:boolean}} o
 */
export function groupDeleteConfirmText({ name = '', total = 0, running = [], dependents = [], alsoNodes = false } = {}) {
  const label = name || '这条订阅'
  const n = Math.max(0, Number(total) || 0)
  const runList = Array.isArray(running) ? running.filter(Boolean) : []
  const depList = Array.isArray(dependents) ? dependents.filter(Boolean) : []

  if (!alsoNodes) {
    const kept = n > 0
      ? `仅删除订阅源「${label}」，它的 ${n} 个节点将保留并移至「手动节点」分组（配置与端口不变，之后不再随订阅更新）。`
      : `仅删除订阅源「${label}」，它下面目前没有节点。`
    const note = runList.length
      ? `其中 ${runList.length} 个正在运行，会继续保持运行（端口不受影响）。`
      : ''
    return [kept, note].filter(Boolean).join('')
  }

  const head = n > 0
    ? `将删除订阅源「${label}」及其下 ${n} 个节点，不可撤销。`
    : `将删除订阅源「${label}」（它下面目前没有节点），不可撤销。`
  const stopNote = runList.length
    ? `其中 ${runList.length} 个正在运行，会先停用并释放端口。`
    : ''
  const depNote = depList.length
    ? `另有 ${depList.length} 个节点以它们为前置，前置会改回「直连」。`
    : ''
  return [head, stopNote, depNote].filter(Boolean).join('')
}

/** 两个删除项的标题（确认框抬头）。 */
export const GROUP_DELETE_TITLE = {
  keepNodes: '删除订阅（保留节点）',
  alsoNodes: '删除订阅并移除节点',
}
