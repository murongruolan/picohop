/**
 * 分组头行的横向合并判据。
 *
 * 【为什么单独抽一个模块】
 *   组头横跨所有列靠的是 el-table 的 `span-method`，而"这一行是不是组头行"这个判据
 *   在组件里出现过两次口径（`row.__group` 与 `row.group`）就会**静默画歪**：
 *   判据不成立时 span-method 返回 [1,1]，组头就被塞进第一列，右边一排空单元格 ——
 *   没有任何报错，只有一张难看的截图。抽成纯函数之后这个判据能被 node:test 钉住，
 *   不需要起 WebView、也不需要一张真表格。
 *
 * 【与 NodeTable.vue 里那个同名判据的关系】
 *   组件里 rowClass / cellClass / onRowClick 等处的 `row.__group` 是**同一份数据**
 *   （store.tableRows 造的行对象，见 store.js），这里只是把"合并多少列"这件事
 *   单独拎出来，判据仍然是 `row.__group` 一个来源。
 */

/**
 * 某一行某一列该合并多少。
 *
 * 返回 `[rowspan, colspan]`：
 *   - 组头行：只有第 0 格有内容，它横跨**当前可见的全部列**（columnCount）；
 *     其余格子返回 [0, 0] —— el-table 拿到 0 就不渲染这一格（见
 *     element-plus 的 table-body/render-helper.mjs：`if (!rowspan || !colspan) return null`）。
 *   - 节点行：永远是 [1, 1]，一个字节都不改。
 *
 * 【columnCount 为什么是"当前可见列数"】列显示是多选，用户随时可以勾掉几列。
 * 用列目录的总数（19 列）而不是当前渲染出来的列数，组头就会多跨 8~11 个不存在的格子；
 * 用固定数字则一改列目录就漂。所以由上层的 `cols.length` 现算。
 *
 * 【columnCount 兜底成 1】万一上层传进来 0/undefined（列被全部隐藏之类的边界），
 * 返回 [1, 0] 会让整行一列都不渲染 —— 组头直接消失。兜成 1 至少还能看见它。
 */
export function groupSpan(row, columnIndex, columnCount) {
  if (!row || !row.__group) return [1, 1]
  if (columnIndex !== 0) return [0, 0]
  const n = Number(columnCount)
  return [1, n > 0 ? n : 1]
}
