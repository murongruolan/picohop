/**
 * 列表行底色的**规则清单检查器**（纯函数，无 DOM）。
 *
 * 【为什么需要它】使用者实报的缺陷是"同一时刻有两行带底色"：
 * 鼠标压在手动节点上，他刚离开的那一行（例如 kc 分组的第一个节点）也亮着。
 * 真机取证（`CSS.getMatchedStylesForNode` + 逐 20ms 读计算样式）把原因钉到了两件事上：
 *   1. "哪一行亮"曾经由 Element Plus 的 `tr:hover > td` 交给浏览器命中测试缓存
 *      —— 改为按行身份加 `.cp-row-hover` 类，并显式把 `tr:hover > td` 的底色压成 transparent；
 *   2. 单元格上挂着 `transition: background-color .25s`（Element Plus 的
 *      `el-table--enable-row-transition`）—— **任何淡出都意味着上一行在过渡期间仍然有色**，
 *      所以必须 `transition: none`，颜色切换一帧完成。
 *
 * 这两条只要有一条被改回去，缺陷就会重现，而且**不会报任何错**（只会画歪）。
 * 所以这里把"能给表体单元格上底色的规则清单"变成可断言的清单：
 * 新增/删除/改值都会让用例红。
 */

/** 从 .vue 文件里取出 `<style>` 段的 CSS 文本（列表里只有一个全局 style 段）。 */
export function styleBlockOf(vueSource) {
  const m = String(vueSource).match(/<style[^>]*>([\s\S]*?)<\/style>/)
  return m ? m[1] : ''
}

/**
 * 去掉 CSS 注释。
 *
 * 【为什么必须先去掉】注释里引用了别处的选择器原文（例如解释里写着
 * `.el-table--enable-row-hover .el-table__body tr:hover > td.el-table__cell`），
 * 不先剥掉的话，`选择器{声明}` 的正则会**跨过注释**去配对，
 * 产出"选择器里混着半段说明文字"的假规则（第一版这么错过一次：
 * 于是能红自检里到处是假阳性，反而看不出真问题）。
 */
export function stripComments(cssText) {
  return String(cssText).replace(/\/\*[\s\S]*?\*\//g, '')
}

/**
 * 取出所有"可能给表体单元格上底色"的规则的 (选择器, 声明) 清单。
 *
 * 判据：选择器里同时出现 `el-table__body` 与 `td.el-table__cell`（含 `> td.el-table__cell`），
 * 且声明块里有 `background` / `background-color`。
 */
export function backgroundPainters(cssText) {
  const out = []
  const src = stripComments(cssText)
  const re = /([^{}]+)\{([^{}]*)\}/g
  let m
  while ((m = re.exec(src))) {
    const selector = m[1].trim()
    if (!selector || selector.startsWith('@')) continue
    if (!selector.includes('el-table__body') || !selector.includes('td.el-table__cell')) continue
    const body = m[2]
    const decl = body.match(/(?:^|;)\s*background(?:-color)?\s*:\s*([^;]+)/)
    if (!decl) continue
    for (const s of selector.split(',')) out.push({ selector: s.trim(), background: decl[1].trim() })
  }
  return out
}

/** 取出所有"给表体单元格声明 transition"的规则。 */
export function backgroundTransitions(cssText) {
  const out = []
  const src = stripComments(cssText)
  const re = /([^{}]+)\{([^{}]*)\}/g
  let m
  while ((m = re.exec(src))) {
    const selector = m[1].trim()
    if (!selector || selector.startsWith('@')) continue
    if (!selector.includes('el-table__body') || !selector.includes('td.el-table__cell')) continue
    const decl = m[2].match(/(?:^|;)\s*transition\s*:\s*([^;]+)/)
    if (decl) out.push({ selector: selector.trim(), transition: decl[1].trim() })
  }
  return out
}

/**
 * 检查这份 CSS 是否满足"任意时刻最多一行有色"的前提。
 *
 * @returns {string[]} 问题清单（空数组 = 合格）
 */
export function hoverPaintProblems(cssText) {
  const problems = []
  const painters = backgroundPainters(cssText)

  // ① 身份驱动的那唯一一条"点亮节点行"的规则必须在
  const lit = painters.find(
    (p) => p.selector === '.cp-table-wrap .el-table__body tr.cp-row-hover > td.el-table__cell',
  )
  if (!lit) problems.push('缺"按行身份点亮"的规则 tr.cp-row-hover > td.el-table__cell')
  else if (!lit.background.includes('--cp-brand-soft'))
    problems.push(`tr.cp-row-hover 的底色应取 --cp-brand-soft，实际 ${lit.background}`)

  // ② Element Plus 那条 :hover 底色必须被显式压成透明（否则又交给浏览器的命中缓存）
  const suppressor = painters.find(
    (p) => p.selector === '.cp-table-wrap .el-table__body tr:hover > td.el-table__cell',
  )
  if (!suppressor) problems.push('缺"把 tr:hover 底色压成 transparent"的抑制规则')
  else if (!/^transparent\s*!important$/i.test(suppressor.background))
    problems.push(`tr:hover 的底色必须是 transparent !important，实际 ${suppressor.background}`)

  // ③ 列出所有"能给节点行上底色"的选择器，必须**只有**这两条
  const nodeRowPainters = painters
    .filter((p) => !p.selector.includes('cp-group-row') && !p.selector.includes('cp-drop-group'))
    .map((p) => p.selector)
  const allowed = new Set([
    '.cp-table-wrap .el-table__body tr:hover > td.el-table__cell',
    '.cp-table-wrap .el-table__body tr.cp-row-hover > td.el-table__cell',
    '.cp-table-wrap .el-table__body tr.cp-row-selected > td.el-table__cell',
    '.cp-table-wrap .el-table__body tr.cp-row-selected.cp-row-hover > td.el-table__cell',
    '.cp-table-wrap .el-table__body tr.cp-row-dragging > td.el-table__cell',
  ])
  for (const s of nodeRowPainters) {
    if (!allowed.has(s)) problems.push(`多出一条能给节点行上底色的规则（会破坏"只有一行有色"）：${s}`)
  }

  // ④ 表体单元格的背景过渡必须被关掉 —— 有淡出就必然有一段时间两行同时有色
  const transitions = backgroundTransitions(cssText)
  const killer = transitions.find(
    (t) =>
      t.selector ===
      '.cp-table-wrap .el-table--enable-row-transition .el-table__body td.el-table__cell',
  )
  if (!killer) problems.push('缺"关掉表体单元格背景过渡"的规则（有淡出就会有 250ms 两行同亮）')
  else if (!/^none$/i.test(killer.transition)) problems.push(`过渡必须为 none，实际 ${killer.transition}`)
  return problems
}
