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
 * 【这个文件现在也管"编辑对话框里换组"】下拉放开成全部分组之后，在对话框里换组与
 * 把这一行拖到另一组是**同一件事**（后端都是清 SubID 提取）。所以"要不要确认提取"
 * 与"确认之后落点是什么"这两条判定也收在这里，对话框与 store.moveNodes 共用：
 * 判据两份的话，两条路的结果迟早不一致（见下面那几个 *AfterDialogSave 纯函数）。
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
 * 这次拖动 / 这次保存要不要弹"提取确认"。
 *
 * 【两个调用方】拖动（store.moveNodes）与编辑对话框的「分组」下拉（NodeDialog.vue）。
 * 两处的判据必须是同一份：否则会出现"拖动会问、保存不问"，而保存那条路同时还写别的
 * 字段，用户更容易以为只是改了个备注。
 *
 * 【为什么必须是显式确认】把订阅节点拖到别的分组 = 把它**从订阅里取出来**变成手动
 * 节点（后端会清 SubID）。这是不可逆的用户意图变更：取出来之后，机场那边同名节点
 * 不会再自己回来（身份相同，合并时会被当成冲突跳过）。不说清楚就静默改数据，
 * 用户下次会以为"我的节点怎么跑到别的组去了、而且订阅读不到它"。
 *
 * 【拖到「手动节点」那一组也算】那是同一个动作的另一半：目标组不同而已，都是提取
 * （见下面循环里的说明）。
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
    //
    // 【拖到「手动节点」那一组同样要确认，所以这里不写特例】使用者拍板放开的规则是
    // "订阅节点可以拖进手动组，并且真的变成手动节点"——那正是一次提取，与拖到别的
    // 订阅分组是同一件事。目标为空串（或界面上的 '__manual'）时 subId !== targetGroup
    // 天然成立，于是走到下面 push。上一轮在这里把手动组拒掉，现在删掉那条路径。
    if (subId === targetGroup) continue
    out.push(n)
  }
  return out
}

/**
 * 提取确认的文案。
 *
 * 【文案要适配两种目标，因为这两种目标说的是两件事】
 *   - 拖到某个订阅分组：它还是"用户放在这一组里的节点"，只是不再是那条订阅的了
 *     → 说"放进分组 X（会从订阅取出）"；
 *   - 拖到「手动节点」那一组：它的归宿就是手动组 → 说"**取出为手动节点**"。
 *     这两句都不许少：只说"取出"的话，用户不知道它会落到哪个组；
 *     只说"放进 X"的话，在手动组这一支听起来像"手动组里还能有订阅节点"。
 *
 * 无论哪一种，都必须说清使用者拍板的那两件事：
 *   1. 会**从订阅里取出**（不再是那条订阅的节点，订阅刷新不再管它）；
 *   2. 机场那边**同名节点不会自己再回来** —— 身份（协议+服务器+端口+凭据）相同，
 *      合并时会被当成冲突跳过。
 */
export function nodeMoveConfirmText(extracted, targetLabel) {
  const names = extracted.map((n) => n?.name || n?.id || '').filter(Boolean)
  const list = names.length > 6 ? `${names.slice(0, 6).join('、')} 等 ${names.length} 个` : names.join('、')
  // 【为什么要判空串】手动组在界面上的键是 MANUAL_GROUP（'__manual'），但这里
  // 不能写死它、也不能写死空串：后端把"手动节点那一组"定义为空串，而调用方
  // （store.groupLabelOf）对这两种输入都给「手动节点」。所以这里按**标签**判，
  // 少一处"分组键长什么样"的真相，也就少一处会漂移的地方。
  const manual = !String(targetLabel || '').trim() || targetLabel === '手动节点'
  const headline = manual
    ? `将把 ${extracted.length} 个节点从订阅里取出，取出为手动节点：`
    : `将把 ${extracted.length} 个节点从订阅里取出，放进「${targetLabel}」：`
  return (
    `${headline}\n${list}\n\n` +
    '取出之后它们就是手动节点了：订阅刷新不会再更新它们，' +
    '而且机场那边同样的节点（协议、服务器、端口、凭据都相同）不会自己再回来 —— ' +
    '合并时身份相同会被跳过。'
  )
}

/**
 * 编辑对话框里的「分组」下拉：这次改动要不要确认"会把节点从订阅里取出来"。
 *
 * 【为什么对话框必须走同一份判据】下拉现在列的是**全部**组，所以"在对话框里换组"
 * 与"把这一行拖到另一组"是同一件事：后端都是清 SubID（见 internal/app 的 MoveNodes）。
 * 判定散成两份的话，迟早出现"拖动会问、保存不问"，而保存那条路更危险 ——
 * 它同时还写别的字段，用户以为只是改了个备注。
 *
 * 【为什么"选回它自己所属的那条订阅"要当没改】那个取值与它当前的归属一模一样，
 * 用户没有表达任何意图；此时若按"订阅节点换组"处理，就会凭空清掉 SubID
 * （订阅刷新从此不再管它），而界面上一点变化都看不出来。所以这里比的是
 * **取值 vs 当前 subId**，而不是"它是不是订阅节点"。
 *
 * 【'__manual' 与空串都算「手动节点」那一组】后者是后端认的写法，前者是界面上的
 * 哨兵（见 nodegroup.js）。两者都不等于任何订阅 ID，所以不必特殊处理就会走到"要提取"。
 *
 * @returns {boolean} true = 保存前必须先确认（取消则**什么都不保存**）
 */
export function nodeGroupChangeNeedsExtract(node, targetGroup) {
  const subId = String(node?.subId || '').trim()
  // 手动节点换组没有副作用：它本来就是手动节点，改的只是 Group 字段。
  if (!subId) return false
  return subId !== String(targetGroup ?? '').trim()
}

/**
 * 弹一次"从订阅里取出节点"的确认；返回 true = 用户确认，false = 取消（什么都别做）。
 *
 * 【为什么这一个函数要同时被对话框与 store.moveNodes 调用】确认的**判据**（哪些节点
 * 会被取出）与**文案**（取出之后不再跟订阅、机场同名节点不会自己再回来）都只许有一份。
 * 两处各写一遍的话，对话框里的提示与拖动时的提示会各说各话，而它们说的是同一件事。
 *
 * 【为什么动态 import element-plus】真的 element-plus 在导入时就要碰 DOM，
 * 而本仓库的前端测试设施（node:test）没有 DOM；静态导入会让 nodegroup/nodedrag 这类
 * 纯函数单测连模块都加载不起来（loader.mjs 只替得掉被测模块自己的导入）。
 *
 * @param {object} p
 *   - nodes        当前节点列表（判据要用它们的 subId）
 *   - ids          这次要改分组的节点 id
 *   - targetGroup  目标分组键（'__manual' / 空串 = 手动节点那一组）
 *   - targetLabel  目标分组的可读名（文案用，来自 store.groupLabelOf）
 *   - groupIdOf    节点 → 当前分组键（默认读 groupKey，与列表归堆同一份判据）
 */
export async function confirmSubExtraction(p) {
  const groupIdOf = typeof p?.groupIdOf === 'function' ? p.groupIdOf : (n) => n?.groupKey || ''
  const extracted = nodeMoveNeedsConfirm(p?.nodes, p?.ids, p?.targetGroup, groupIdOf)
  // 【业务上没有要取出的就一个框都不弹】下面的 import 也要留在这条判断之后：
  // 纯手动节点的换组不该为了弹不出来的框去多加载一次模块。
  if (!extracted.length) return true
  const { ElMessageBox } = await import('element-plus')
  try {
    await ElMessageBox.confirm(
      nodeMoveConfirmText(extracted, p?.targetLabel),
      '从订阅里取出节点',
      { type: 'warning', confirmButtonText: '取出并移动', cancelButtonText: '取消' },
    )
  } catch {
    return false // 用户取消：什么都不改
  }
  return true
}

/**
 * 编辑对话框保存之后，这个节点的分组归属**最终**该落在哪一组。
 *
 * 【为什么按 subId 分两支】后端两条写入路径的分工是不一样的：
 *   - 订阅节点：UpdateNode 里的 normalizeGroupLocked 会**清空**它带回来的 Group
 *     （订阅节点的归属只能由 SubID 推导，见 internal/config 的 Node.Group），
 *     所以换组必须走 MoveNodes（提取：清 SubID + 置 Group）；
 *   - 手动节点：没有 SubID 可清，直接由 UpdateNode 写 Group 即可，不必多一次 IPC。
 * 这里把这条分工写成纯函数，是为了能直接断言"对话框保存"与"拖动"的落点一致
 * （见 tests/nodedrag.test.mjs 的对齐用例）。
 */
export function nodeGroupAfterDialogSave(node, targetGroup) {
  const subId = String(node?.subId || '').trim()
  const target = targetGroup ?? ''
  if (!subId) return target
  return nodeGroupChangeNeedsExtract(node, target) ? target : subId
}

/**
 * 编辑对话框保存之后，这个节点的分组字段（Go 的 config.Node.Group）该是什么。
 *
 * 【为什么单独一条】它与"显示归属"不是一回事：订阅节点留在原订阅时 Group 必须仍是
 * 空串（GroupKey 只认 SubID），而提取出来之后 Group 才指向目标分组。
 * 这两条合起来才等价于拖动路径的结果。
 */
export function nodeGroupFieldAfterDialogSave(node, targetGroup) {
  return nodeGroupChangeNeedsExtract(node, targetGroup) ? (targetGroup ?? '') : ''
}

/**
 * 一次移动**只允许**动这三个字段（Go 侧 config.Node 的 SubID/Group/SubMissing）。
 *
 * 【为什么把清单也写在这里】"移动不能碰别的东西"这条不变量前后端各验一次：
 * 前端用它把两条路的结果归一化之后逐字段比对，后端用 reflect.DeepEqual 逐字段比对
 * （见 internal/app/movenodes_test.go）。清单写在纯函数里，两边引用的是同一份名字。
 */
export const NODE_MOVE_TOUCHED_FIELDS = ['SubID', 'Group', 'SubMissing']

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

// 【这条契约的来历】编辑对话框回传的是**整行**，而 App.UpdateNode 只刻意保留运行时
// 字段（统计、测试结论、CreatedAt…）。所以分组归属（Group/SubID）必须由对话框带回来
// （编辑时 GetNode 会把当前归属一并带回界面 —— 见 nodegroup.js）；反过来，任何"移动"
// 都只许动上面那三个字段，**从不**写 speedMBps 这类字段。
