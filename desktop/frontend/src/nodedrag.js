/**
 * 节点行拖拽排序 / 拖到别的分组：**全部纯判定**收在这里。
 *
 * 【为什么单独一个模块，而不是写在 NodeTable.vue 里】和 columndrag.js / nodesort.js
 * 同一个理由：这套逻辑里最容易错的几件事（落点怎么表达、截断时下标怎么算、排序生效时
 * 要不要禁拖）在组件里只能靠真机点出来，而本仓库的测试设施是 node:test（没有 DOM）。
 * 所以把判定抽成纯函数，组件只负责「拿坐标 → 问这里 → 写 store / 改类名」。
 *
 * 【落点为什么必须用"邻居 id + 前/后"表达，而不是屏幕上的下标】
 * 组内默认只渲染前 GROUP_LIMIT（200）个（见 store.js 的 tableRows），但顺序走的是
 * **完整**列表。如果前端把可见行的下标当成配置下标发给后端，"把第 3 行拖到第 2 行"
 * 会把节点插到第 200 位之后 —— 看着换了个位置，一刷新就不见了。
 * 所以这里只回答"排到哪个节点前面"（beforeId 为空 = 该组末尾），下标一律由后端
 * 在完整列表上现算。后端 internal/app/nodes.go 的 MoveNodes 注释里说的是同一件事。
 *
 * 【没有验到的】这里没有 DOM、没有真实指针：手感、自动滚动的速度、指示线长什么样
 * 都不在这个文件的范围内（见 tests/nodedrag.test.mjs 末尾对组件文本契约的检查）。
 */

/** 「手动节点」那一组的固定 ID，必须与 nodegroup.js 的 MANUAL_GROUP_ID 一致。 */
export const MANUAL_GROUP = '__manual'

/**
 * 按下抓手到"算开始拖"之间允许的位移容差（CSS 像素，逐轴）。
 *
 * 【为什么与列头拖拽同一个数】两者是同一类交互（按住把手拖动），手感必须一致；
 * 更重要的是**不许有长按时间门槛** —— 这个项目刚因为列头"长按 260ms"被投诉过
 * （按下之后分不清有没有捏住、而且捏住了还要等）。所以这里只有位移，没有时间。
 */
export const NODE_DRAG_TOLERANCE_PX = 3

/** 一维位移是否已经越过容差（含边界：正好等于也算）。 */
export function beyondDragTolerance(from, to, tolerancePx = NODE_DRAG_TOLERANCE_PX) {
  return Math.abs(to - from) >= tolerancePx
}

/**
 * 这次指针移动是否应该让节点行进入拖动状态。
 *
 * 逐轴比较（与 columndrag.js 同一个理由）：斜着划一下的直线距离可能已经过线，
 * 但用户主观上"我几乎没动"。逐轴比较对"往某一方向移动了多少"更保守也更直观。
 */
export function isNodeDragStart(start, current, tolerancePx = NODE_DRAG_TOLERANCE_PX) {
  if (!start || !current) return false
  return (
    beyondDragTolerance(start.x, current.x, tolerancePx) ||
    beyondDragTolerance(start.y, current.y, tolerancePx)
  )
}

/**
 * 指针落在一行里的哪个位置：上半 → 插到这一行**之前**，下半 → 之后。
 *
 * 【为什么用中线而不是 1/4、3/4】中线只需要用户"往哪一半放"这一个判断，
 * 越过程度与视觉上的插入线完全一致（线画在哪一半，落点就在哪一半）。
 * 用 1/4/3/4 会在中间留一段"不动"的死区，反而让人以为没反应。
 */
export function rowDropZone(clientY, rect) {
  if (!rect) return 'after'
  return clientY < rect.top + rect.height / 2 ? 'before' : 'after'
}

/**
 * 表头排序生效时**一律不许拖**。
 *
 * 【为什么】表头点列排序是**纯视图**（nodesort.js 每次从基准顺序重排、不落盘），
 * 而拖拽改的是**基准顺序**。两者同时生效时，用户看到的是排过序的列表，拖出来的
 * 却是另一份顺序 —— "我明明把它放在第一个，怎么还在第八个"。所以排序生效时抓手
 * 直接不可用（见 NodeTable 的 canDragRows）。
 */
export function canDragRows(activeSortState) {
  return !activeSortState || !activeSortState.key || !activeSortState.order
}

/**
 * 把一次拖动换算成后端要的 (targetGroup, beforeId)。
 *
 * @param {object} p
 *   - pointerY    指针的视口 Y 坐标
 *   - rows        store.tableRows（组行 + 已展开组里的节点行，已按当前视图截断）
 *   - draggedId   被拖的节点 id（目前只用于日志/调试，不参与落点判定）
 *   - byId        节点 id → 节点对象（由组件从"**完整**节点表"建，不是只有可见行）
 *   - groupIdOf   节点 → 分组键
 *   - isOpen      分组是否展开
 *   - hit         {row, rect} | null：指针命中的行与它的矩形
 *   - zone        'before' | 'after'：指针落在命中行的上半还是下半
 *   - elementTop  表格内容区顶边（视口坐标，空白区判定用）
 * @returns {{group: string, beforeId: string|null}|null}
 *   null = 这次指针位置上没有可落的语义（调用方什么都不做）
 *
 * 【空白区（R9）的语义】指针落在表格末尾的空白处 = **最后一组的末尾**。
 * 那条"最后一组"取的是当前渲染出来的最后一组（筛选态下就是用户看见的那几个组），
 * 而不是配置里的最后一组 —— 否则"我明明把它拖到屏幕最下面"会掉进一个看不见的组。
 *
 * 【折叠的组（R5）】折叠组的 children 是空数组，一个节点行都没有，所以指针只能落在
 * 组头上：那时落点是"放进这个组"，beforeId 为空（该组末尾）。这里**绝不**去碰
 * children（给它写值会让 Element Plus 认为这组是展开的，收起的组会自己张开
 * —— 同一个坑在 store.tableRows / nodesort.js 里也记着）。
 */
export function resolveNodeDrop(p) {
  const rows = Array.isArray(p?.rows) ? p.rows : []
  const groupIdOf = typeof p?.groupIdOf === 'function' ? p.groupIdOf : (n) => n?.groupKey || ''
  const isOpen = typeof p?.isOpen === 'function' ? p.isOpen : () => false
  const byId = p?.byId || {}
  const hit = p?.hit || null

  if (hit && hit.row) {
    const row = hit.row
    if (row.__group) {
      // 组头行（不只是折叠的组）：指针落在组头上 = "放进这个组"，落点是**该组末尾**
      // （beforeId 为空）。展开的组也一样 —— 组头这一行不是任何节点行的"上半/下半"，
      // 猜一个 beforeId 出来只会让落点变得不可预期。
      return { group: row.group?.id ?? '', beforeId: null, zone: 'group' }
    }
    const node = byId[row.id]
    const group = node ? groupIdOf(node) : ''
    // 指针落在某个节点行上，但那一组是折叠的（理论上不该有节点行）：
    // 退化成"放进这个组"，绝不猜 beforeId。
    if (!isOpen(group)) return { group, beforeId: null, zone: 'group' }
    // 【注意不能因为"同一组"就提前返回】同一组内的排序正是最常用的那个动作
    // （落点在哪个邻居之前必须照实发给后端），提前返回会把组内重排变成空操作。
    const beforeId = p.zone === 'before' ? row.id : null
    return { group, beforeId, zone: p.zone === 'before' ? 'before' : 'after' }
  }

  // 指针进了表格末尾的空白区
  if (typeof p.pointerY === 'number' && typeof p.elementTop === 'number' && p.pointerY >= p.elementTop) {
    const last = rows[rows.length - 1]
    if (last?.group) return { group: last.group.id ?? '', beforeId: null, zone: 'group' }
  }
  return null
}

/**
 * 这次拖动要不要弹"提取确认"。
 *
 * 【为什么必须是显式确认】把订阅节点拖到别的分组 = 把它**从订阅里取出来**变成手动
 * 节点（后端会清 SubID）。这是不可逆的用户意图变更：取出来之后，机场那边同名节点
 * 不会再自己回来（身份相同，合并时会被当成冲突跳过）。不说清楚就静默改数据，
 * 用户下次会以为"我的节点怎么跑到别的组去了、而且订阅读不到它"。
 *
 * 返回需要确认的节点（空数组 = 不用弹）。
 */
export function nodeMoveNeedsConfirm(nodes, ids, targetGroup, groupIdOf = (n) => n?.groupKey || '') {
  const byId = new Map()
  for (const n of Array.isArray(nodes) ? nodes : []) byId.set(n.id, n)
  const out = []
  for (const id of Array.isArray(ids) ? ids : []) {
    const n = byId.get(id)
    // 只有"订阅带进来的节点"才需要确认；手动节点换组没有副作用。
    const subId = String(n?.subId || '').trim()
    if (!n || !subId) continue
    // 目标与它现在所属的订阅一致 = 只是在订阅内部挪位置，不提取。
    if (subId === targetGroup) continue
    out.push(n)
  }
  return out
}

/**
 * 提取确认的文案。
 *
 * 必须说清两件事（使用者拍板的原话）：
 *   1. 会**从订阅里取出**（不再是那条订阅的节点，订阅刷新不再管它）；
 *   2. 机场那边**同名节点不会自己再回来** —— 身份（协议+服务器+端口+凭据）相同，
 *      合并时会被当成冲突跳过。
 */
export function nodeMoveConfirmText(extracted, targetLabel) {
  const names = extracted.map((n) => n?.name || n?.id || '').filter(Boolean)
  const list = names.length > 6 ? `${names.slice(0, 6).join('、')} 等 ${names.length} 个` : names.join('、')
  return (
    `将把 ${extracted.length} 个节点从订阅里取出，放进「${targetLabel}」：\n${list}\n\n` +
    '取出之后它们就是手动节点了：订阅刷新不会再更新它们，' +
    '而且机场那边同样的节点（协议、服务器、端口、凭据都相同）不会自己再回来 —— ' +
    '合并时身份相同会被跳过。'
  )
}

/**
 * 用户把订阅节点往「手动节点」那一组拖时，要给出的解释。
 *
 * 【为什么这条要显式拒绝并说清楚，而不是默默什么都不做】手动组的语义就是
 * "SubID 为空的节点"：一个还带着 SubID 的节点被塞进去，界面仍会把它显示在原订阅下
 * （归属由 SubID 推导），而下一次订阅刷新还会拿远端字段刷它、或把它标成"机场已下架"
 * —— 等于后台改写配置。所以后端安全拒绝（见 internal/app 的 MoveNodes）。
 * 但"拖过去没反应"对用户是无法解释的，必须当场说清两条路。
 *
 * 返回 null 表示这次移动不涉及这种节点。
 */
export function nodeMoveManualGroupWarning(nodes, ids) {
  const byId = new Map()
  for (const n of Array.isArray(nodes) ? nodes : []) byId.set(n.id, n)
  const blocked = []
  for (const id of Array.isArray(ids) ? ids : []) {
    const n = byId.get(id)
    if (n && String(n.subId || '').trim()) blocked.push(n)
  }
  if (!blocked.length) return null
  const names = blocked.map((n) => n.name || n.id).filter(Boolean)
  const list = names.length > 3 ? `${names.slice(0, 3).join('、')} 等 ${names.length} 个` : names.join('、')
  return (
    `${list} 还在订阅里，不能只靠拖拽就放进「手动节点」：` +
    '那样它下次订阅刷新会被机场的数据覆盖，或者被标成"已下架"。\n\n' +
    '要把它变成手动节点，请拖到**别的分组**（会先问你要不要从订阅里取出），' +
    '或者先在右键菜单里删掉那条订阅（节点会保留成手动节点）。'
  )
}

/**
 * 选中的多行里要不要整批移动。
 *
 * 【语义（使用者没有要求批量，这里明确只移动被拖的那一行）】
 * 只移动被拖的那一行：批量移动会引入"一部分成功、一部分失败"的中间态
 * （比如其中几个的落点在另外的组里、或者有几个提取失败），而那正是最难解释、
 * 也最容易让用户以为数据坏了的情况。多选仍然照旧工作（选中、右键、批量测试），
 * 只是拖动不改它们的顺序 —— 谁被按住谁动，没有例外。
 */
export function nodeDragIds(draggedId, _selectedIds) {
  return draggedId ? [draggedId] : []
}

/**
 * 编辑对话框回传后要保住的分组字段。
 *
 * 【为什么需要它】确认编辑对话框回传的是**整行**还是表单子集，只能看后端：
 * App.UpdateNode 会整体替换一个节点，但**刻意保留**运行时字段（统计、测试结论、
 * CreatedAt…）。分组字段（Group / SubID）必须由对话框带回来（编辑时 GetNode 会把
 * 当前归属一并带回界面 —— 见 nodegroup.js）。这里是给测试与组件共用的一条契约：
 * 拖拽排序只写 Group/SubID 与数组顺序，**从不**写 speedMBps 这类字段。
 */
export const NODE_MOVE_TOUCHED_FIELDS = ['Group', 'SubID', 'SubMissing']
