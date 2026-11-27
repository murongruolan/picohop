/**
 * T2.5 的"端口置为未分配"纯逻辑。
 *
 * 为什么单独一个 .mjs：这条链路有三个判断点，而且三处都要**同一套口径** ——
 * 编辑框（NodeDialog）、右键菜单（ContextMenu）、以及将来任何新的入口：
 *   1. "留空 / 0 / 负数"都算未分配（统一归一成 0）；
 *   2. 未分配时跳过 1024-65535 与占用校验，但**激活状态下不允许**；
 *   3. 停用运行中的节点时，要把"以它为链式前置且正在运行"的下游一并讲清楚。
 *
 * 写死在组件里的话，这三条只能靠肉眼对齐，而且没法用 `node --test` 钉住。
 */

/** 未分配端口的规范取值（落盘与后端校验都认 0）。 */
export const PENDING_PORT = 0

/**
 * 把界面上的端口输入归一成"要落盘的数字"。
 *
 * 空串 / 空格 / 0 / 负数 / NaN → 0（未分配）；其余四舍五入取整。
 * 【为什么负数也归 0】用户手滑打 `-1` 时，报"端口不合法"再让他改成 0 是两次操作，
 * 而 `-1` 在他心里表达的就是"不要端口"。
 */
export function listenPortValue(v) {
  const n = Number(String(v ?? '').trim())
  if (!Number.isFinite(n) || n <= 0) return PENDING_PORT
  return Math.round(n)
}

/** 是否处于"未分配"状态。 */
export function isPendingPort(v) {
  return listenPortValue(v) === PENDING_PORT
}

/**
 * 端口范围校验（只对已分配端口生效）。
 *
 * 返回空串表示通过。文案要带上"留空/0 = 未分配"这句话 —— 用户被拦下来时，
 * 第一反应是"那我到底能不能不填"，这里直接回答他。
 */
export function portRangeError(port) {
  const p = Number(port)
  if (p === PENDING_PORT) return ''
  if (!Number.isFinite(p) || p < 1024 || p > 65535) {
    return '本地端口应在 1024-65535 之间；留空或填 0 表示「未分配」'
  }
  return ''
}

/**
 * 单个节点"置为未分配"的影响面。
 *
 * dependents = 以该节点为链式前置（`front === node.id`）且**正在运行**的下游节点名。
 * 只列运行中的：没在跑的下游本来就不受影响，列出来只会让用户以为要多停几个。
 */
export function unassignImpact({ node = null, nodes = [] } = {}) {
  const target = node || {}
  const dependents = (nodes || [])
    .filter((n) => n && n.id !== target.id && n.front === target.id && n.active)
    .map((n) => n.name)
  return {
    running: !!target.active,
    dependents,
    // 只有"正在运行"才需要拦一下；未运行节点置未分配是无副作用的日常操作
    needsConfirm: !!target.active,
  }
}

/**
 * 批量（右键菜单）的影响面：选了一堆节点时，把"其中在跑的"与"会被连带停的"分开列。
 *
 * 连带停用只算**不在选中集合里**的下游 —— 已经选中的节点会在正文里单独说，
 * 重复列名字只会让确认框变长。
 */
export function bulkUnassignImpact({ ids = [], nodes = [] } = {}) {
  const want = new Set(ids || [])
  const selected = (nodes || []).filter((n) => n && want.has(n.id))
  const running = selected.filter((n) => n.active).map((n) => n.name)
  const dependents = []
  for (const n of nodes || []) {
    if (!n || want.has(n.id) || !n.active) continue
    if (n.front && want.has(n.front)) dependents.push(n.name)
  }
  return {
    running,
    dependents,
    // 全是未运行节点 → 无打扰直接释放
    needsConfirm: running.length > 0,
  }
}

/**
 * 统一的确认文案（编辑框与右键菜单共用同一套说法）。
 *
 * 必须说清三件事，缺一件用户就会选错：
 *   1. 你现在动的是正在运行的节点（不是"一个配置"）；
 *   2. 它下面还挂着谁，会一起停；
 *   3. 两个按钮各会发生什么。
 */
export function unassignConfirmMessage({ subject = '该节点', running = [], dependents = [] } = {}) {
  const lines = [`${subject}正在运行。置为未分配端口前需要先停用它 —— 停用后这个端口立即失效，本机与局域网都不会再从这里连上。`]
  if (dependents.length) {
    lines.push(`以它为链式前置、且正在运行的下游节点会被一并停用：${dependents.join('、')}。`)
  } else {
    lines.push('当前没有以它为前置的下游节点，不会连带停用其它节点。')
  }
  if (running.length > 1) {
    lines.push(`本次选中的运行中节点共 ${running.length} 个：${running.join('、')}。`)
  }
  return lines.join('\n')
}
