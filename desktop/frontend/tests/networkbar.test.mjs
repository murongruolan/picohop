/**
 * T2.9-B：「网络设置」去重 + 吸顶工具条 + 常规窗口双栏的结构判据。
 *
 * 【为什么这些判据要存在】主人实机截图里那两个毛病（"全挤在左侧窄竖条"、"总览卡
 * 和顶栏重复"）都不是逻辑错，而是模板/样式错 —— 纯函数测不出来，只能盯结构。
 * 而结构一旦被后续改动悄悄改回去，界面上是"看起来还行但白板又回来了"，
 * 所以这里把"哪几块必须在、哪几块必须不在"钉死。
 */
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'

const src = readFileSync(new URL('../src/components/bottom/NetworkView.vue', import.meta.url), 'utf8')

/** 剥注释：注释里解释"为什么删掉某张卡"会带着旧类名/旧文案，不剥就会把自己判红。 */
function stripComments(s) {
  return s
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/(^|[^:])\/\/[^\n]*/g, '$1')
}

const code = stripComments(src)

/** 取某段模板/样式的片段（从 startMarker 到 endMarker，含两端）。 */
function slice(from, to) {
  const i = code.indexOf(from)
  assert.ok(i >= 0, `找不到起点：${from}`)
  const j = to ? code.indexOf(to, i) : -1
  return j > i ? code.slice(i, j) : code.slice(i)
}

/** 模板片段：注意模板里还有嵌套的 `<template #append>秒</template>`，所以取最后一个闭合标签。 */
function templateBlock() {
  const i = code.indexOf('<template>')
  const j = code.lastIndexOf('</template>')
  assert.ok(i >= 0 && j > i)
  return code.slice(i, j)
}

test('重复卡片必须删掉：模板里不再渲染「全局前置」「活跃端口」两格', () => {
  assert.doesNotMatch(code, /v-for="row in overview"/, '旧的四格总览不能再直接铺满模板')
  assert.match(code, /const barCells = computed\(/, '状态格改由 barCells 收口')
  const line = code.split('\n').find((l) => l.includes('const barCells = computed'))
  assert.ok(line, '状态格改由 barCells 收口')
  assert.match(line, /'mode'/, '系统代理要保留')
  assert.match(line, /'global'/, '全局节点要保留')
  assert.doesNotMatch(line, /'front'|'ports'/, '前置/活跃端口不得再出现在工具条上')
})

test('吸顶单行工具条：sticky 在滚动容器直接孩子上，且容器不能有上内边距', () => {
  const bar = slice('.cp-net-bar {', '.cp-bar-cells')
  assert.match(bar, /position: sticky/)
  assert.match(bar, /top: 0/)
  assert.match(bar, /z-index: 3/)
  const net = slice('.cp-net {', '.cp-net-bar {')
  assert.match(net, /overflow: auto/, '滚动容器是 .cp-net 自己')
  assert.match(net, /padding: 0/, '有 padding-top 就会在吸顶时漏缝')
})

test('网络设置工具条跟随浅色/深色面板，不回退到硬编码黑底', () => {
  const theme = readFileSync(new URL('../src/styles.css', import.meta.url), 'utf8')
  const bar = slice('.cp-net-bar {', '.cp-bar-cells')
  assert.match(bar, /background: var\(--cp-panel-2\)/)
  assert.equal((theme.match(/--cp-panel-2:/g) || []).length, 2)
  assert.match(code, /\.cp-bar-link:focus-visible/)
})

test('保存按钮在右上角：bar-save 里有 save，最底部旧保存行已撤', () => {
  const bar = slice('class="cp-net-bar"', 'class="cp-net-body"')
  const save = bar.slice(bar.indexOf('class="cp-bar-save"'))
  assert.match(save, /@click="save"/, '保存按钮必须在工具条的保存区里')
  assert.ok(save.includes(':disabled="!dirty"'), '未改动时禁用')
  assert.ok(save.includes(':loading="saving"'), '保存中带 loading')
  assert.match(save, /v-if="dirty"[\s\S]{0,80}未保存/, '脏态要有醒目角标')
  assert.doesNotMatch(code, /class="cp-net-form"/, '旧的底部窄条表单块必须整块删掉')
  const tpl = templateBlock()
  assert.equal((tpl.match(/@click="save"/g) || []).length, 1, '保存入口只能有一个')
})

test('常规窗口就双栏：≥760px 两列，窄了才折回单列', () => {
  const body = slice('.cp-net-body {', '.cp-net-col {')
  assert.match(body, /grid-template-columns: minmax\(0, 1fr\)/, '默认单列')
  assert.match(body, /@media \(min-width: 760px\)/, '760px 是主人给的常规窗口阈值')
  assert.match(body, /grid-template-columns: minmax\(0, 1fr\) minmax\(0, 1\.05fr\)/, '左右两栏')
  const tpl = templateBlock()
  assert.match(tpl, /class="cp-net-col is-controls"/)
  assert.match(tpl, /class="cp-net-col is-guide"/, '「怎么连」必须在右栏')
})

test('左栏紧凑：三个开关一行 + 三个数字框一行', () => {
  const tpl = templateBlock()
  assert.match(tpl, /class="cp-switch-grid"/)
  assert.match(tpl, /class="cp-port-grid"/)
  assert.equal((tpl.match(/class="cp-switch-item"/g) || []).length, 3, '允许局域网 / 局域网免密 / 本机免密')
  assert.equal((tpl.match(/class="cp-port-item"/g) || []).length, 3, '起始端口 / 空闲断开 / 全局节点端口')
  const grid = slice('.cp-switch-grid {', '.cp-switch-item {')
  assert.match(grid, /grid-template-columns: repeat\(auto-fit, minmax\(150px, 1fr\)\)/, '横向铺开而不是竖排')
})

test('右栏吃满：指南卡不再限宽，端口表自己在卡片里滚', () => {
  const guide = slice('.cp-net-guide {', '.cp-guide-title {')
  assert.doesNotMatch(guide, /max-width: 720px/, '限宽就会在宽屏留白')
  const table = slice('.cp-guide-table {', '.cp-guide-th,')
  assert.match(table, /overflow-y: auto/)
  assert.match(table, /max-height/)
  const pick = slice('.cp-guide-addr-pick {', '.cp-guide-tip')
  assert.match(pick, /flex: 1 1 auto/, '地址选择条要弹性填满')
  const tpl = slice('class="cp-guide-addr"', 'class="cp-guide-table"')
  assert.match(tpl, /复制 IP/, '复制按钮与地址条同一行')
})
