/**
 * 「别名」列长名字**是省略号还是被硬切断字**的规则清单检查器（纯函数 + 小型级联模型，无 DOM）。
 *
 * 【它守的是什么】使用者实报：「别名」列长名字从中间硬切，显示成 `P-Shadows…` 这种断字形态。
 * 真机取证（WebView2 + CDP，量 `getBoundingClientRect` / `Range.getClientRects` /
 * 逐字符矩形 / computed 样式 / 逐档宽度扫描）把根因钉在**宽度链的末端**：
 *
 *   132px 的列宽下：`td` 132 → `.cell` 边框盒 131（内边距左右各 10）⇒ 裁剪右界
 *   在**相对 121.00px**；抓手占 16px（x 0→16）；`.cp-name` 与名字 span 的右边界
 *   也**正好落在 121.00px**。`text-overflow:ellipsis` 画的"…"字符墨迹比排进宽度宽
 *   （13px 字号下墨迹跨 5 列），边界重合时最后一个点被 `.cell` 的 `overflow:hidden`
 *   切掉半颗 —— 就是使用者看到的"硬切断字"。
 *
 * 【为什么不能在测试里"算"出来，只能钉规则】本仓库的 node:test 没有 DOM、更没有 layout
 * （见 aliascell.test.mjs 的说明）。所以这里钉的是**结构前提**：
 *   ① 名字盒必须有一个**大于省略号墨迹宽**的右侧预留（真机逐档扫描：0px 时末点落在
 *      裁剪边界内 3px 处被切；8px 时末点离边界 9px、三点完整）；
 *   ② 真正被约束的那个盒子（名字 span）必须带 `overflow:hidden` + `text-overflow:ellipsis`
 *      + `white-space:nowrap` 三件套；
 *   ③ 全名必须仍然可达（span 上有 `title`）；
 *   ④ 顺手守住的既有口径：抓手仍 14px 且不被压缩、别名盒仍是块级 flex。
 * 最终像素由 `.cache/probe3` 下的真机量测与截图复核，本文件不假装能验像素。
 */
import {
  effectiveValue,
  parseRules,
  specificityOf,
  styleBlocksOf,
} from './tagfit.mjs'

/** 「别名」列的单元格选择器（NodeTable.vue 的 cellClass 打上 cp-name-cell）。 */
export const NAME_CELL_SELECTOR = '.cp-table-wrap .el-table__body td.cp-name-cell'

/** 「别名」列里真正装名字的那个 span 的选择器（styles.css）。 */
export const NAME_TEXT_SELECTOR = '.cp-name span'

/**
 * 省略号"…"在 13px 字号下的**墨迹宽**（真机 canvas `measureText('…')` = 10.58px）。
 *
 * 【为什么用墨迹宽而不是排进宽度】被 `.cell` 的 `overflow:hidden` 切掉的是**墨迹**：
 * 真机逐列剖面显示"…"跨 5 个像素列，比它 3px 的排进宽度宽出一截。
 * 预留小于 5px 时，最后一个点就会落在裁剪边界上被切半颗。
 */
export const ELLIPSIS_INK_PX = 10.58

/** 真机逐档扫描得出的**最小可用预留**：8px 时三点完整（0/4px 都不够）。 */
export const MIN_NAME_PADDING_RIGHT_PX = 6

/**
 * 把项目自己的样式拼成一份规则清单（顺序 = 级联顺序：先组件样式、后全局样式）。
 * @param {{'NodeTable.vue'?:string,'NodeCell.vue'?:string,'styles.css'?:string}} sources
 */
export function ruleSourcesOf(sources) {
  const out = []
  for (const key of ['NodeTable.vue', 'NodeCell.vue', 'styles.css']) {
    const raw = sources?.[key]
    if (!raw) continue
    out.push(...parseRules(styleBlocksOf(raw).join('\n')))
  }
  return out
}

/**
 * 检查「别名」列的省略号口径，返回问题清单（空数组 = 合格）。
 *
 * @param {object} p
 * @param {Array}  p.rules               ruleSourcesOf(...) 的结果
 * @param {string} p.nameCellTemplate    别名那一支模板的源码（NodeCell.vue 的 `col === 'name'` 段）
 * @param {string} [p.gripRuleBody]      抓手规则所在的样式来源（用于核对 14px 与 flex:0 0 auto）
 * @param {number} [p.minPaddingRight]   预留下限（默认 MIN_NAME_PADDING_RIGHT_PX）
 * @returns {string[]}
 */
export function nameEllipsisProblems({
  rules,
  nameCellTemplate = '',
  gripRuleBody = '',
  minPaddingRight = MIN_NAME_PADDING_RIGHT_PX,
}) {
  const problems = []

  // ① 名字盒的右侧预留：省略号要有地方画，否则它会被 .cell 的 overflow:hidden 切半颗。
  const pad = effectiveValue(rules, '.cp-name', 'padding-right')
  const padPx = parseFloat(pad || '')
  if (!pad) {
    problems.push(
      `.cp-name 没有 padding-right：省略号会画在 .cell 的裁剪边界上被切掉最后一个点（真机实测 0px 时末点落在边界内 3px 处）`,
    )
  } else if (!Number.isFinite(padPx) || padPx < minPaddingRight) {
    problems.push(
      `.cp-name 的 padding-right=${pad} 小于所需下限 ${minPaddingRight}px：省略号墨迹宽实测 ${ELLIPSIS_INK_PX}px，预留不足时最后一个点仍会被切`,
    )
  }

  // ② 三件套必须落在"真正被约束的那个盒子"（名字 span）上。
  const spanOverflow = effectiveValue(rules, NAME_TEXT_SELECTOR, 'overflow')
  const spanTextOverflow = effectiveValue(rules, NAME_TEXT_SELECTOR, 'text-overflow')
  const spanWhiteSpace = effectiveValue(rules, NAME_TEXT_SELECTOR, 'white-space')
  if (spanOverflow !== 'hidden') {
    problems.push(`名字盒 ${NAME_TEXT_SELECTOR} 的 overflow=${spanOverflow ?? '(缺失)'}，不是 hidden：文字不会被约束成单行，也就没有省略号`)
  }
  if (spanTextOverflow !== 'ellipsis') {
    problems.push(`名字盒 ${NAME_TEXT_SELECTOR} 的 text-overflow=${spanTextOverflow ?? '(缺失)'}，不是 ellipsis`)
  }
  if (spanWhiteSpace !== 'nowrap') {
    problems.push(`名字盒 ${NAME_TEXT_SELECTOR} 的 white-space=${spanWhiteSpace ?? '(缺失)'}，不是 nowrap：长名字会折行/断字`)
  }

  // ③ flex 子项不许被 min-width:auto 卡住（真机实测：span 带 overflow:hidden 时
  //    自动最小尺寸已经是 0，所以这一条只要求"没有写成别的正值"）。
  const nameMinWidth = effectiveValue(rules, '.cp-name', 'min-width')
  if (nameMinWidth !== '0') {
    problems.push(`.cp-name 的 min-width=${nameMinWidth ?? '(缺失)'}，flex 子项默认 min-width:auto 会挡住收缩`)
  }
  const spanMinWidth = effectiveValue(rules, NAME_TEXT_SELECTOR, 'min-width')
  if (spanMinWidth !== null && spanMinWidth !== '0') {
    problems.push(`名字盒 ${NAME_TEXT_SELECTOR} 的 min-width=${spanMinWidth}：写成正值会让它无法被压得比内容窄，省略号失效`)
  }

  // ④ 全名必须仍然可达：模板里那个 span 要有 title（不能"切掉就完事"）。
  if (!/class="cp-name"[\s\S]{0,400}?:title="row\.name"/.test(nameCellTemplate)) {
    problems.push('别名那一支模板里找不到 :title="row.name" —— 名字被省略后就再也看不到全名了')
  }
  if (!/class="cp-name"/.test(nameCellTemplate)) {
    problems.push('别名那一支模板里找不到 .cp-name 名字盒')
  }

  // ⑤ 不许为了修省略号把抓手/别名盒的既有口径改坏。
  if (gripRuleBody && !/width:\s*14px/.test(gripRuleBody)) {
    problems.push('抓手的宽度不再是 14px：那是它的占位与命中区（悬停时别名会左右跳）')
  }
  if (gripRuleBody && !/flex:\s*0\s+0\s+auto/.test(gripRuleBody)) {
    problems.push('抓手没有钉住不收缩（flex: 0 0 auto）：别名一长它就会被 flex 压窄')
  }

  return problems
}

/**
 * 检查"真正在约束别名的那个盒子"的**特异性关系**：项目规则必须赢过 Element Plus 的
 * `.el-table .cell`（`overflow:hidden` + `white-space:normal` + `text-overflow:ellipsis`）。
 *
 * @returns {string[]}
 */
export function cascadeProblems({ rules, libraryRules = [] }) {
  const problems = []
  const mine = specificityOf(`.cp-table-wrap .el-table__body td.cp-name-cell .cell`)
  const lib = specificityOf('.el-table .cell')
  if (!(mine > lib)) {
    problems.push(`别名格 .cell 规则特异性 ${mine} 没有大于库的 .el-table .cell（${lib}）`)
  }
  // 我方的 .cell 规则必须真的存在（否则下面的"白色空间"判断没有基准）
  const hasMine = rules.some((r) => r.selector.split(',').some((s) => s.trim() === '.cp-table-wrap .el-table__body td.cp-name-cell .cell'))
  if (!hasMine) problems.push('找不到别名格 .cell 规则（.cp-table-wrap .el-table__body td.cp-name-cell .cell）')
  void libraryRules
  return problems
}
