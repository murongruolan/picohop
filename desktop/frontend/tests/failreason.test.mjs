/**
 * NodeCell.vue：两个"失败"都要有得悬停，而且原因来自后端。
 *
 * 【为什么用读源码而不是挂载组件】这个仓库的前端测试都是"把组件源码当文本读"
 * 的路子（见 nodesort.test.mjs / test_done_visible.test.mjs），
 * 没有 jsdom 与 @vue/test-utils。要钉死的也正是"模板里到底挂了什么" ——
 * 它比"挂载后某段文字长什么样"更接近这个改动的本质：原因是后端算的，
 * 界面只负责把它带到悬停里。
 *
 * 缺陷原貌：界面上「延迟」与「速度」两列失败时都只有"失败"两个字。
 * 速度列后来能悬停看到原因（row.speedError），延迟列一直只有一句
 * "最近一次延迟测试失败" —— 而延迟失败往往才是判断"这个节点到底能不能用"
 * 的关键（TCP 通、真连接不通）。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const cell = readFileSync(resolve(here, '../src/components/NodeCell.vue'), 'utf8')

test('延迟列的失败原因来自后端的 latencyError，且悬停会显示它', () => {
  assert.match(
    cell,
    /function latencyFailureNote\(row, hasValue\)/,
    '缺少延迟列的悬停说明函数：那样用户看到的又是光秃秃的「失败」两个字',
  )
  assert.match(
    cell,
    /最近一次延迟测试失败：\$\{row\.latencyError\}/,
    '延迟列的悬停里必须带上 row.latencyError（后端分类好的原因）',
  )
  // 没有原因时要退回原来那句通用提示，而不是显示 "undefined"。
  assert.match(
    cell,
    /if \(!row\.latencyError\) return staleNote/,
    'latencyError 为空时必须退回通用提示（否则悬停会显示 undefined）',
  )
  // 模板里两处（有旧值时 / 从来没成功过时）都要用上它。
  const used = cell.match(/latencyFailureNote\(row, (true|false)\)/g) || []
  assert.ok(
    used.length >= 2,
    `模板里应当在「有旧值」与「从未成功」两种情形都用 latencyFailureNote，实际用了 ${used.length} 次`,
  )
})

test('测速列的失败原因仍然带上后端分类', () => {
  assert.match(
    cell,
    /最近一次测速失败：\$\{row\.speedError\}/,
    '测速列的悬停里必须带上 row.speedError（后端分类好的原因）',
  )
  assert.match(
    cell,
    /if \(!row\.speedError\) return staleNote/,
    'speedError 为空时必须退回通用提示',
  )
})
