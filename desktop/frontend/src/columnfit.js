/**
 * 列宽自适应（纯函数，有单测）。
 *
 * 【为什么单独一个模块】"首次打开多宽才合适"是一段纯算术：给可用宽度和列目录，
 * 算出一份宽度表。它不该长在组件里 —— 长在组件里就只能靠"开窗口看一眼"来验证，
 * 而这正是上一次出问题的地方（另一台电脑上表头被挤得换行）。
 * 抽出来之后，窄窗口 / 极窄窗口 / 用户自定义 / 记录里有已删列 这些情形都能在
 * node:test 里直接断言。
 *
 * 手动调整过的列保留用户宽度，只在未调整的列之间分配剩余空间。
 *
 * 【为什么用 min 兜底，而不是把百分比硬撑到 100%】
 *   比例分配能保证"总宽刚好等于可用宽度"，但保证不了任何单列的**下限**：
 *   窗口一窄，按比例缩下去最先崩的就是表头文字（「延迟(ms)」换成两行）。
 *   所以每列先按表头文字算出一个不得再低的下限（headerMinWidth），
 *   再在剩下的空间里按原始 width 的比例分配。宁可整表横向滚动，
 *   也不允许把某一列压到表头都放不下 —— 滚动条是可用的，两行表头是坏掉的。
 */

/**
 * 单元格左右内边距合计（Element Plus `.el-table .cell{padding:0 12px}`）。
 * 算文字可用宽度时先扣掉它，否则估算出来的"放得下"会在真机上差出 24px。
 */
export const CELL_PADDING_PX = 24

/**
 * 排序图标预留宽度。
 *
 * 【只给"正在排序的那一列"留】列头一旦 `sortable`，Element Plus 会在标签后面渲染
 * .caret-wrapper 参与排版；但它**不该在未排序时占位** —— 未排序的列头上那个占位
 * 宽度白占着，等于无缘无故把列名挤窄（「延迟(ms)」这种刚好放得下的标签就换行了）。
 * 所以界面上未排序列的 .caret-wrapper 由 CSS 彻底 display:none（连盒子都不生成），
 * 这里也就只在 sortKey 命中这一列时才把这 16px 算进下限。
 *
 * 不这么做就会两边打架：CSS 里藏了、下限里还算着，算出来的宽度会比实际需要宽
 * 十几个像素，用户看到的仍是一个"为了看不见的图标而留白"的表头。
 */
export const SORT_ICON_PX = 16

/**
 * 按字号估算一段文字的宽度（px）。
 *
 * 【为什么用估算而不是真实测量】真实测量要等字体就绪、要往 DOM 里塞一个隐藏节点，
 * 而且缩放 / DPI 一变就得重测 —— 一段纯算术只要能**偏保守**（略宽于实际），
 * 就不会出现"算出来刚好、渲染出来换行"。汉字按满宽 13px（字号 13px）、
 * 其余字符按 7px（数字与半角字母的常见宽度）估，再统一加一点裕量。
 */
export function estimateTextWidth(text) {
  let w = 0
  for (const ch of String(text || '')) {
    // 中日韩统一表意文字（以及全角标点）：一个字符占满字号宽度
    w += /[\u2e80-\u9fff\uff00-\uffef\u3000-\u303f]/.test(ch) ? 13 : 7
  }
  return w
}

/**
 * 某一列"再窄就放不下表头"的下限（px）。
 *
 * 取三者的最大：
 *   - 目录里的 min：作者已经按列的语义定过下限（例如「别名」72px），要尊重；
 *   - 表头文字 + 内边距（**正在排序的那一列**还要再 + 排序图标，见下）；
 *   - MIN_COL_WIDTH：拖拽下限，保证最窄也能看清一个汉字。
 *
 * @param {object} o
 * @param {number} o.minColWidth 全局拖拽下限（columns.js 的 MIN_COL_WIDTH）
 * @param {string} o.sortKey     当前**正在排序**的列 key；只有它 + SORT_ICON_PX。
 *                               传空串 / 不传 = 没在排序，任何列都不留图标位。
 *                               它必须由调用方跟着排序状态传进来：排序一变，
 *                               "哪一列该宽一点"就跟着变（见 fitColumnWidths）。
 *
 * 结果保证 >= MIN_COL_WIDTH，所以"某列被压成 0 宽"在这条路径上不可能发生。
 */
export function headerMinWidth(col, { minColWidth = 56, sortKey = '' } = {}) {
  // 【为什么图标位是个条件项】未排序的列表头不显示图标（CSS 里 display:none），
  // 却还按"图标 + 16px"算下限的话，等于给一个不存在的盒子留了 16px 永远用不上的宽度
  // —— 那正是这次要修的"未排序也被挤窄"。只有正在排序的那一列真的多出一个箭头。
  const icon = col?.key && sortKey && col.key === sortKey ? SORT_ICON_PX : 0
  const byText = Math.ceil(estimateTextWidth(col?.label) * 1.06) + CELL_PADDING_PX + icon
  const byDeclared = Number(col?.min) || 0
  return Math.max(minColWidth, byDeclared, byText)
}

/**
 * Manual widths stay exact. Only untouched columns share the remaining space;
 * when they reach their minima, the table scrolls instead of shrinking a pinned column.
 */
export function fitPinnedColumnWidths({ available, cols, pinned = {}, maxColWidth, sortKey = '' }) {
  let auto = []
  const out = {}
  let reserved = 0
  for (const c of cols) {
    const width = pinned[c.key]
    if (!Number.isFinite(width)) {
      auto.push(c)
      continue
    }
    out[c.key] = Math.max(headerMinWidth(c, { sortKey }), Math.min(maxColWidth, Math.round(width)))
    reserved += out[c.key]
  }
  while (auto.length) {
    const fitted = fitColumnWidths({ available: Math.max(1, available - reserved), cols: auto, sortKey })
    const remaining = []
    for (const c of auto) {
      const limit = Math.max(headerMinWidth(c, { sortKey }), Math.min(c.maxAutoWidth ?? maxColWidth, maxColWidth))
      if (fitted[c.key] <= limit) {
        remaining.push(c)
        continue
      }
      out[c.key] = limit
      reserved += limit
    }
    if (remaining.length === auto.length) return Object.assign(out, fitted)
    auto = remaining
  }
  // Leave space on the right instead of stretching a pinned or capped column.
  return out
}

/**
 * 按可用宽度算一份列宽表。
 *
 * @param {object}   o
 * @param {number}   o.available      表格可用宽度（px，已扣掉竖向滚动条）
 * @param {Array}    o.cols           当前**可见**的列定义，顺序即渲染顺序（最后一个是填充列）
 * @param {object}   o.storedWidths   用户存下来的列宽记录（cp.columnWidths）。**只用来定下限**，
 *                                    不直接参与分配：有它就没必要调用本函数了，但"记录里有已删/
 *                                    已隐藏的列"这种情况必须不炸、也不影响结果，所以按 key 取用。
 * @param {number}   o.minColWidth    全局拖拽下限（columns.js 的 MIN_COL_WIDTH）
 * @param {string}   o.sortKey        当前正在排序的列 key（没有在排序就传空串）。
 *                                    只有这一列的表头多出一个排序箭头，所以只有它
 *                                    的下限要带上 SORT_ICON_PX；其余列一律不带。
 *                                    调用方必须让它跟着排序状态变 —— 排序换一列，
 *                                    "谁多占 16px"就跟着换，于是这里要重算一次。
 * @returns {object|null} key -> 宽度整数；或 null 表示"这次算不了，保持现状"
 *                        （列集合为空 / 可用宽度还没量出来 / 连填充列都放不下）
 */
export function fitColumnWidths({
  available,
  cols,
  storedWidths = {},
  minColWidth = 56,
  sortKey = '',
}) {
  const list = Array.isArray(cols) ? cols.filter(Boolean) : []
  if (!list.length) return null
  const avail = Math.floor(Number(available) || 0)
  if (avail <= 0) return null

  // 每一列的"不得再低"和"期望宽度"。storedWidths 只有这个用途：
  // 记录里若有这一列（哪怕是老版本留下来的），把它也算作一条下限。
  const items = list.map((c) => {
    const floor = headerMinWidth(c, { minColWidth, sortKey })
    const stored = Number(storedWidths?.[c.key])
    const min = Number.isFinite(stored) && stored > 0 ? Math.max(floor, Math.round(stored)) : floor
    return { key: c.key, min, want: Math.max(Number(c.width) || min, min) }
  })

  const sumMin = items.reduce((s, it) => s + it.min, 0)
  const sumWant = items.reduce((s, it) => s + it.want, 0)

  // 【窄到连下限都放不下】每列取下限，整表横向滚动。
  // 刻意**不**按比例继续压：压下去就是"表头换行 / 列名被切"，那是这次要修的病。
  if (sumMin >= avail) {
    const out = {}
    for (const it of items) out[it.key] = it.min
    return out
  }

  // 【连填充列都被挤到没有宽度】表格的主滚动区此时不到 100px 宽（窗口被拖到极窄），
  // 连"一个节点行"都画不出来，这时候只管保证下限，别去做无意义的比例分配。
  const tail = items[items.length - 1]
  if (tail.min >= avail) {
    const out = {}
    for (const it of items) out[it.key] = it.min
    return out
  }

  const surplus = avail - sumMin
  const out = {}
  let used = 0
  for (let i = 0; i < items.length; i++) {
    const it = items[i]
    // 最后一列（填充列）：把四舍五入的零头全吃掉，保证总宽**精确等于**可用宽度。
    // 差额都得有归属：留 1px 就是表格右端的一条白边（使用者会看见）。
    if (i === items.length - 1) {
      out[it.key] = Math.max(it.min, avail - used)
      break
    }
    // 富余按"期望宽度"的比例分。用 want 而不是 min 做权重：
    // 「地址」本来就该宽，窗口宽裕时它该拿到更多；用 min 加权会把长列拉平。
    const exact = it.min + (surplus * it.want) / sumWant
    const w = Math.max(it.min, Math.floor(exact))
    out[it.key] = w
    used += w
  }
  return out
}
