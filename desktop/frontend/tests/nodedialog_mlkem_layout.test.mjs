/**
 * 「支持 X25519MLKEM768」这一行（NodeDialog 的 Reality 区块）的**布局契约**。
 *
 * 【这一行的缺陷是什么】表单默认 label-width="104px"，而标签"支持 X25519MLKEM768"
 * 在 12.5px 字体下自然宽 141.05px、标签自己还带 12px 右内边距 —— 能放下的只有 92px。
 * 于是标签折成两行，第二行**溢出**到盒子下方 20px，正好压在下一节「其它」的分隔线上。
 * （几何实测见 run 记录：第二行文字矩形 bottom=442，「其它」节盒子从 top=440 开始。）
 *
 * 【为什么这条用例不去测"到底换不换行"】本仓库的测试设施是 node:test，没有 DOM，
 * 量不出文字宽度，也就无法证明"不换行" —— 那只能靠真实排版量（本轮用
 * 无头 Chromium + 构建产物 CSS 量过，两组宽度都量了）。所以这里刻意不去写一个
 * "永远为真"的装饰性断言，只钉住**不依赖排版引擎也能确定**的三件事：
 *   1. 标签文案一字不改 —— 失败提示里那句「打开 TLS → Reality 的「支持 X25519MLKEM768」」
 *      是照着这串字写的，改短/改名会让两边对不上；
 *   2. 这一行**独占整行**（span=24）—— 只要它和别的字段同处一行，可用宽度就被
 *      按列摊薄，104px 那套挤压必然回来；
 *   3. 它用的是"标签在上"的位置，而不是又退回"固定标签宽 + 横向并排"。
 *
 * 【第 3 条为什么不是"断言类名存在"】label-position="top" 在本项目里是**布局契约**：
 * 它让标签的宽度不再受"同一行还要放控件"挤压，宽度上限变成整行宽。上一版修法是
 * 把 label-width 单独放到 160px，在默认宽度下也能一行放下 —— 但浮动窗口最小宽度
 * (560px) 下这一项只有 253px，扣掉 160px 标签和 41px 开关，开关会被挤出右边界 3px。
 * 也就是说"固定标签宽"这个方案在窄窗口下必然二选一（要么折行、要么裁控件）。
 * 这条断言钉的就是"不许退回那个二选一的形态"。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const dialogPath = resolve(here, '../src/components/dialogs/NodeDialog.vue')
const source = readFileSync(dialogPath, 'utf8')

/** 把这一项（含它前面那段解释性注释）整块切出来，后续断言都在这一块里做。 */
function mlkemBlock() {
  const i = source.indexOf('支持 X25519MLKEM768')
  assert.ok(i >= 0, `NodeDialog.vue 里找不到「支持 X25519MLKEM768」这项，路径：${dialogPath}`)

  // 【切块的锚点必须是"标签在的这一项"，不能从注释往回找】
  // 这一项的头顶有一大段解释性注释，注释里也写着这串字。第一版就是从注释往回找
  // 最近的 <el-form-item>，结果切到了上一项（SpiderX）—— 于是断言全部指向了
  // 别的字段：既报出了"标签文案变成了 SpiderX"这种假故障，也会在真出问题时漏报。
  const start = source.indexOf('<el-form-item', i)
  const itemEnd = source.indexOf('</el-form-item>', i)
  assert.ok(
    start >= 0 && itemEnd > i,
    '这一项的 <el-form-item> 结构没解析出来（模板被改乱了？）',
  )
  const item = source.slice(start, itemEnd)
  // 【切块本身也要自检】切错了（例如切到上一项 SpiderX）会让下面所有断言都指向
  // 别的字段：既可能误报，也可能在真出问题时漏报。这里要求切出来的这一项里
  // 真的有开关的 v-model，否则立刻失败。
  assert.match(
    item,
    /v-model="form\.tls\.realitySupportMlkem768"/,
    '切出来的不是「支持 X25519MLKEM768」这一项（切块锚点错了），后续断言不可信',
  )
  const rowStart = source.lastIndexOf('<el-row', start)
  assert.ok(rowStart >= 0, '这一项所在的 <el-row> 没解析出来')
  return { item, row: source.slice(rowStart, itemEnd) }
}

test('「支持 X25519MLKEM768」标签文案逐字不变（失败提示里的那串字要对得上）', () => {
  const { item } = mlkemBlock()
  const m = item.match(/label="([^"]*)"/)
  assert.ok(m, '这一项没有 label 属性')
  assert.equal(
    m[1],
    '支持 X25519MLKEM768',
    '标签文案被改了：界面上的名字必须与失败提示「打开 TLS → Reality 的「支持 X25519MLKEM768」」完全一致',
  )
  // 开关的字段名也要在，否则保存时这个开关就白点了
  assert.match(item, /v-model="form\.tls\.realitySupportMlkem768"/, '开关的 v-model 字段被改了')
})

test('这一行独占整行（span=24），标签用"标签在上"而不是固定的横向标签宽', () => {
  const { item, row } = mlkemBlock()

  // 1) 独占整行：与别的字段并排时，可用宽度会被列宽摊薄，挤压必然回来
  assert.match(
    row,
    /<el-col :span="24">/,
    '这一行不再独占整行（span=24）：104px 那套"标签被挤到很窄的列里"的成因会回来',
  )

  // 2) 标签在上
  assert.match(
    item,
    /label-position="top"/,
    '这一项不再是"标签在上"：横向并排时标签宽度受同一行控件挤压，窄窗口下只能二选一（折行或裁控件）',
  )

  // 3) 不许再退回到"给这一项单独放开 label 宽度"的形态：
  //    那个形态在浮动窗口最小宽度(560px)下会把开关挤出右边界（实测越界 3px）。
  assert.doesNotMatch(
    item,
    /label-width="/,
    '这一项又用固定 label-width 了：固定宽度在窄窗口下放不下 141px 的标签，会退回折行/裁控件',
  )
})

test('开关仍挂在 tooltip 上（解释性内容留在 tooltip，正文不铺开）', () => {
  const { item } = mlkemBlock()
  assert.match(item, /<el-tooltip/, '这一项的 tooltip 没了：解释性内容不许搬到正文（本项目风格是正文克制）')
  assert.match(item, /<el-switch/, '开关本身没了')
})
