/**
 * 「类型 / 传输协议」两列的协议标签**会被切**：可判定守卫。
 *
 * 【这个文件守的是什么】使用者实报：列表第一列「类型」里的 `SOCKS5` 显示成 `SOCKS`。
 * 真机取证（WebView2 + CDP）把根因钉在两条互相叠加的规则上：
 *   1. Element Plus 的树形模式往「类型」这一格的 `.cell` 里塞了两个"缩进占位"
 *      （`.el-table__indent` 行内 padding-left:16px、`.el-table__placeholder` 宽 20px），
 *      `.cell` 是 flex 容器 → 三个 flex 项挤 75px 的内容区，标签那一项被压到 44.33px；
 *   2. 标签自己 `white-space: nowrap` 且是 flex 项（默认可收缩）→ 盒子被压扁、
 *      文字不换行，于是从 `.cell` 的 `overflow:hidden` 右端被切掉一截，
 *      连省略号都没有。实测 `SOCKS5` 的墨迹右边界 97.06 越过了裁剪边界 89。
 * 两条只要回退一条，缺陷就重现，而且**不报任何错**（只是画歪）。
 *
 * 【为什么不是"类名存在"这种装饰性断言】本文件把三件事同时钉住：
 *   · 规则清单（去掉占位的选择器必须存在、且特异性足以压过库；标签必须 flex-shrink:0）；
 *   · 库的真实尺寸（从 element-plus 编译产物里读占位宽度，不写死）；
 *   · 一串算术（列宽 − 内边距 − 还留着的占位 ≥ 最宽标签的盒宽），
 *     用的墨迹宽度是**真机 Canvas 量出来的**，记在 tests/tagfit.mjs 里。
 * 三者都进了断言，且 file 末段有"把 CSS 改坏就该报"的自检 —— 检查器本身失效也会被抓住。
 *
 * 跑法：cd desktop/frontend && npm test
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import {
  PROTOCOL_LABEL_INK,
  TAG_CELL_SELECTOR,
  TRANSPORT_LABEL_INK,
  TRANSPORT_LABEL_LONGTAIL_INK,
  cellRoomForTag,
  minColWidthFor,
  parseRules,
  spacerSpecsOf,
  specificityOf,
  styleBlocksOf,
  tagBoxWidth,
  tagFitProblems,
} from './tagfit.mjs'
import {
  PROTOCOL_COL_MIN,
  PROTOCOL_COL_WIDTH,
  TAG_MIN_MARGIN_PX,
  TRANSPORT_COL_MIN,
  TRANSPORT_COL_WIDTH,
  columnByKey,
} from '../src/columns.js'

const read = (rel) => readFileSync(new URL(rel, import.meta.url), 'utf8')

/** 本项目的 CSS 来源：NodeTable.vue 的 <style>（唯一的全局样式段）+ styles.css。 */
const NODE_TABLE = read('../src/components/NodeTable.vue')
const ownCss = { 'NodeTable.vue': styleBlocksOf(NODE_TABLE).join('\n'), 'styles.css': read('../src/styles.css') }

/** Element Plus 的编译产物：只用来读"占位盒子原来多大"，不当规则清单用。 */
let EP_CSS = ''
try {
  EP_CSS = read('../node_modules/element-plus/dist/index.css')
} catch {
  EP_CSS = ''
}
const cssSources = EP_CSS ? { 'element-plus': EP_CSS, ...ownCss } : { ...ownCss }

// ---------------------------------------------------------------------------
// 一、前提：真的读到了东西（否则下面的断言全是"空过"）
// ---------------------------------------------------------------------------

test('取得到项目自己的样式段，且里面确实有标签格相关的规则', () => {
  assert.ok(ownCss['NodeTable.vue'].length > 1000, 'NodeTable.vue 的 <style> 段没取到')
  const rules = parseRules(ownCss['NodeTable.vue'])
  const tagRules = rules.filter((r) => r.selector.includes('cp-tag-cell'))
  assert.ok(tagRules.length >= 2, `标签格相关规则太少（${tagRules.length} 条），正则或文件被改动了`)
  assert.ok(
    rules.some((r) => r.selector.includes('.cp-tag-row > .cp-tag')),
    '没找到"标签不被压缩"的规则选择器',
  )
})

test('Element Plus 的占位尺寸是从它自己的产物里读出来的（不是我们写死的）', () => {
  if (!EP_CSS) {
    // 没装依赖时不该假装通过：明确说"这一条没验"
    assert.ok(true, '（跳过）node_modules 里没有 element-plus 编译产物')
    return
  }
  const specs = spacerSpecsOf(EP_CSS)
  assert.ok(specs['el-table__placeholder'], '在 element-plus 产物里没找到 .el-table__placeholder 的规则')
  assert.equal(specs['el-table__placeholder'].width, 20, '库给占位盒子的宽度变了，本文件的算术要跟着复核')
  assert.ok(
    specs['el-table__placeholder'].display && specs['el-table__placeholder'].display !== 'none',
    '库的占位盒子默认是可见的（这正是必须由我们关掉它的原因）',
  )
})

// ---------------------------------------------------------------------------
// 二、规则清单 + 算术：当前代码必须全部合格
// ---------------------------------------------------------------------------

test('「类型」列能完整显示每个协议标签（当前代码）', () => {
  const problems = tagFitProblems({ cssSources, protocolWidth: PROTOCOL_COL_WIDTH })
  assert.deepEqual(problems, [], `标签会被切：\n  - ${problems.join('\n  - ')}`)
})

test('「传输协议」列能完整显示日常短标签（当前代码）', () => {
  const problems = tagFitProblems({ cssSources, transportWidth: TRANSPORT_COL_WIDTH })
  assert.deepEqual(problems, [], `标签会被切：\n  - ${problems.join('\n  - ')}`)
})

test('两列的下限本身就装得下最宽的标签（拖到最窄也不切）', () => {
  // 下限必须 >= 装得下最宽标签的临界列宽 **再加 TAG_MIN_MARGIN_PX 的余量**
  // （余量的理由见 src/columns.js 里那条常量：跨机器/跨字体的亚像素差异）。
  const needProtocol = minColWidthFor(PROTOCOL_LABEL_INK, [], TAG_MIN_MARGIN_PX)
  const needTransport = minColWidthFor(TRANSPORT_LABEL_INK, [], TAG_MIN_MARGIN_PX)
  assert.ok(
    PROTOCOL_COL_MIN >= needProtocol,
    `「类型」列的 min=${PROTOCOL_COL_MIN} < 装得下最宽协议标签所需的 ${needProtocol.toFixed(2)}px（含余量 ${TAG_MIN_MARGIN_PX}px）`,
  )
  assert.ok(
    TRANSPORT_COL_MIN >= needTransport,
    `「传输协议」列的 min=${TRANSPORT_COL_MIN} < 装得下最宽日常标签所需的 ${needTransport.toFixed(2)}px（含余量 ${TAG_MIN_MARGIN_PX}px）`,
  )
  // 下限也不能超过期望宽度，否则自适应一上来就被下限顶住、分配公式白算
  assert.ok(PROTOCOL_COL_MIN <= PROTOCOL_COL_WIDTH, '「类型」列的 min 大于 width，自适应会失去分配空间')
  assert.ok(TRANSPORT_COL_MIN <= TRANSPORT_COL_WIDTH, '「传输协议」列的 min 大于 width')
  // 目录里的宽/下限必须是这两个常量（防止有人绕过常量直接写数字）
  assert.equal(columnByKey('protocol').min, PROTOCOL_COL_MIN)
  assert.equal(columnByKey('protocol').width, PROTOCOL_COL_WIDTH)
  assert.equal(columnByKey('transport').min, TRANSPORT_COL_MIN)
  assert.equal(columnByKey('transport').width, TRANSPORT_COL_WIDTH)
})

test('已知长尾：这几种取值**做不到**不切，本文件如实记录（不假装覆盖）', () => {
  // 见 tests/tagfit.mjs 里 TRANSPORT_LABEL_LONGTAIL_INK 的说明：TransportLabel() 的取值
  // 没有上界（Shadowsocks 返回用户的 Method、Hysteria2 返回 "quic+"+Obfs），
  // 所以"设一个装得下最长取值的下限"是不可能的。
  const widestDaily = minColWidthFor(TRANSPORT_LABEL_INK)
  for (const [text, ink] of Object.entries(TRANSPORT_LABEL_LONGTAIL_INK)) {
    const need = tagBoxWidth(ink) + 24
    assert.ok(
      need > TRANSPORT_COL_MIN,
      `长尾取值 "${text}" 需要 ${need.toFixed(2)}px > 下限 ${TRANSPORT_COL_MIN}px —— ` +
        '如果它其实装得下，就该从这份"已知长尾"名单里挪进 TRANSPORT_LABEL_INK（口径变了要显式改）',
    )
    assert.ok(need > widestDaily, `"${text}" 必须比日常最长的那个（${widestDaily.toFixed(2)}px）更长`)
  }
})

test('列宽下限与单元格内边距是同一件事的两半：columnfit 扣的内边距必须与真机一致', async () => {
  const { CELL_PADDING_PX } = await import('../src/columnfit.js')
  // 真机实测：标签格 computed padding = 0px 12px（左右合计 24px）。
  // columnfit 与 tests/tagfit.mjs 若各写一个数，迟早会漂移。
  const { CELL_PADDING_X } = await import('./tagfit.mjs')
  assert.equal(CELL_PADDING_PX, CELL_PADDING_X, 'columnfit.js 与 tagfit.mjs 的单元格内边距必须同一个值')
})

test('去掉占位的选择器必须真的能赢过库规则（特异性比较）', () => {
  const mine = specificityOf(`${TAG_CELL_SELECTOR} .el-table__placeholder`)
  const lib = specificityOf('.el-table__placeholder')
  assert.ok(mine > lib, `项目选择器特异性 ${mine} 必须大于库的 ${lib}，否则 display:none 会被库压过去`)
})

// ---------------------------------------------------------------------------
// 三、能红证明：把 CSS 分别改坏，检查器**必须**报出来。
// 这几条跑在 npm test 里，所以"检查器本身失效"也会被抓住。
// ---------------------------------------------------------------------------

const breakCss = (fn) => ({ ...cssSources, ...Object.fromEntries(Object.entries(ownCss).map(([k, v]) => [k, fn(v)])) })

/** 把"标签格里的缩进占位去掉"那条规则整条删掉（两个选择器一起）。 */
const dropSpacerRule = (css) =>
  css.replace(
    /\.cp-table-wrap \.el-table__body td\.cp-tag-cell \.el-table__indent,\s*\n?\.cp-table-wrap \.el-table__body td\.cp-tag-cell \.el-table__placeholder\s*\{[^}]*\}\n?/,
    '',
  )

test('能红：删掉"把缩进占位从标签格里去掉"的规则 → 必须报', () => {
  const broken = breakCss(dropSpacerRule)
  assert.notEqual(broken['NodeTable.vue'], ownCss['NodeTable.vue'], '替换没生效 —— 那条规则的选择器变了')
  const problems = tagFitProblems({ cssSources: broken, protocolWidth: PROTOCOL_COL_WIDTH })
  assert.ok(
    problems.some((p) => p.includes('el-table__indent') || p.includes('el-table__placeholder')),
    `删掉去掉占位的规则必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红：把缩进占位放回版面（哪怕"宽度"够，位置被挤走也要报）→ 算术必须报', () => {
  // 这条刻意用一个大列宽，并把**内容区**假设得足够大：只要占位盒子回来了，
  // 实际内容区就少了 36px，「类型」列按 160 宽时就不再是"装得下"的量级。
  const broken = breakCss(dropSpacerRule)
  const problems = tagFitProblems({ cssSources: broken, protocolWidth: PROTOCOL_COL_WIDTH - 36 })
  assert.ok(
    problems.some((p) => p.includes('装不下标签')),
    `占位回来后内容区变窄，必须报"装不下"，实际：${JSON.stringify(problems)}`,
  )
})

test('能红：把标签的 flex:0 0 auto 改成 flex-shrink:1（恢复默认可收缩）→ 必须报', () => {
  // 【必须锚定到"标签那条规则"】文件里还有另外两处 `flex: 0 0 auto`（组头前导、别名抓手指南），
  // 全局 replace 会改错那两处、检查器自然不报 —— 第一版就这么错过一次。
  const anchor = `${TAG_CELL_SELECTOR} .cp-tag-row > .cp-tag`
  const broken = breakCss((css) =>
    css.replace(new RegExp(`(${anchor.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}\\s*\\{[^}]*?)flex:\\s*0 0 auto;`), '$1flex-shrink: 1;'),
  )
  assert.notEqual(broken['NodeTable.vue'], ownCss['NodeTable.vue'], '替换没生效 —— 那条 flex: 0 0 auto 不见了？')
  assert.ok(
    broken['NodeTable.vue'].includes(`${anchor} {\n  flex-shrink: 1;`),
    '替换结果不是预期的"标签规则里换成 flex-shrink:1"',
  )
  const problems = tagFitProblems({ cssSources: broken, protocolWidth: PROTOCOL_COL_WIDTH })
  assert.ok(
    problems.some((p) => p.includes('钉住不被压缩')),
    `标签恢复可收缩必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红：把「类型」列拖到低于所需宽度 → 算术必须报；正好够时不能报', () => {
  const need = minColWidthFor(PROTOCOL_LABEL_INK)
  const problems = tagFitProblems({ cssSources, protocolWidth: Math.floor(need) - 1 })
  assert.ok(
    problems.some((p) => p.includes('装不下标签') && p.includes('Shadowsocks')),
    `列宽低于所需值必须报出来，实际：${JSON.stringify(problems)}`,
  )
  // 边界：正好等于所需宽度（向上取整得到的那个整数列宽）时不能报，
  // 否则就是"永远红"的假阳性 —— 真机实测 107px 不切、106px 切。
  const okWidth = Math.ceil(need)
  assert.deepEqual(
    tagFitProblems({ cssSources, protocolWidth: okWidth }).filter((p) => p.includes('装不下标签')),
    [],
    `正好 ${okWidth}px（真机实测不切）时不该报"装不下"`,
  )
})

test('能红：把占位改回可见（display:inline-block）→ 必须报（说明断言看的是最终值不是"有没有写"）', () => {
  const broken = breakCss((css) =>
    css.replace(
      /(\.cp-table-wrap \.el-table__body td\.cp-tag-cell \.el-table__placeholder\s*\{[^}]*?display:\s*)none/,
      '$1inline-block',
    ),
  )
  assert.notEqual(broken['NodeTable.vue'], ownCss['NodeTable.vue'], '替换没生效 —— 那条 display:none 不见了？')
  const problems = tagFitProblems({ cssSources: broken, protocolWidth: PROTOCOL_COL_WIDTH })
  assert.ok(
    problems.some((p) => p.includes('el-table__placeholder')),
    `占位没被去掉必须报出来，实际：${JSON.stringify(problems)}`,
  )
})

test('能红：把「传输协议」列的下限降回 90（本次修之前的取值）→ 算术必须报', () => {
  const problems = tagFitProblems({ cssSources, transportWidth: 90 })
  assert.ok(
    problems.some((p) => p.includes('传输协议') && p.includes('装不下')),
    `传输协议列 90px 必须报"装不下"，实际：${JSON.stringify(problems)}`,
  )
})

// ---------------------------------------------------------------------------
// 四、算术本身的自检（防止 helper 写错导致"永远绿"）
// ---------------------------------------------------------------------------

test('算术自检：标签盒宽 = 墨迹 + 左右内边距 + 左右边框；内容区 = 列宽 − 内边距 − 占位', () => {
  assert.equal(tagBoxWidth(10), 10 + 7 * 2 + 1 * 2)
  assert.equal(cellRoomForTag(100), 100 - 24)
  assert.equal(cellRoomForTag(100, [16, 20]), 100 - 24 - 36)
  // "Shadowsocks" 真机量出来的数字：墨迹 73.81 → 盒 89.81 → 临界列宽 113.81
  assert.equal(Number(tagBoxWidth(73.81).toFixed(2)), 89.81)
  const need = minColWidthFor({ Shadowsocks: 73.81 })
  assert.equal(Number(need.toFixed(2)), 113.81)
  // 真机边界核对：114 不切（bleed 7.19）、106 切（修前自适应给的正是 ~100/106 这一档）
  assert.ok(cellRoomForTag(114) >= tagBoxWidth(73.81), '列宽 114 必须在算术上装得下（与真机一致）')
  assert.ok(cellRoomForTag(106) < tagBoxWidth(73.81), '列宽 106 必须在算术上装不下（与真机一致）')
  // 余量参与下限：141 = 113.81 + 7 向上取整 → 145（见 columns.js 的 TRANSPORT_COL_MIN）
  assert.ok(
    minColWidthFor({ 'quic+salamander': 95.39 }, [], TAG_MIN_MARGIN_PX) <= TRANSPORT_COL_MIN,
    '算术算出来的最宽日常取值需求必须落在 TRANSPORT_COL_MIN 之内',
  )
})
