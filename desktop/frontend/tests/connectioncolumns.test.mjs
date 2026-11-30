import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { CONNECTION_COLUMNS, CONNECTION_WIDTHS_KEY, connectionColumnWidths, loadConnectionWidths } from '../src/connectioncolumns.js'
import { headerMinWidth } from '../src/columnfit.js'

const sum = (widths) => Object.values(widths).reduce((a, b) => a + b, 0)

test('连接表的 7 列独立记忆，兼容损坏和旧的列宽记录', () => {
  const stored = { target: 350, protocol: 1, node: '130', up: 8000, down: 123.6, oldKey: 900 }
  const actual = loadConnectionWidths({ getItem(key) {
    assert.equal(key, CONNECTION_WIDTHS_KEY)
    return JSON.stringify(stored)
  } })
  assert.deepEqual(actual, { target: 350, protocol: 56, up: 900, down: 124 })
  assert.deepEqual(loadConnectionWidths({ getItem: () => '{' }), {})
  assert.deepEqual(loadConnectionWidths({ getItem() { throw Error('storage disabled') } }), {})
})

test('连接表可固定中间及最后一列，在宽窄窗口都不会覆盖手动值', () => {
  const pinned = { node: 220, down: 125 }
  const wide = connectionColumnWidths(1050, pinned)
  const narrow = connectionColumnWidths(390, pinned)
  assert.equal(sum(wide), 1050)
  assert.ok(sum(narrow) > 390)
  assert.deepEqual(CONNECTION_COLUMNS.map((c) => c.key), ['target', 'protocol', 'node', 'srcPort', 'duration', 'up', 'down'])
  for (const widths of [wide, narrow]) {
    assert.equal(widths.node, 220)
    assert.equal(widths.down, 125)
    for (const c of CONNECTION_COLUMNS) assert.ok(widths[c.key] >= headerMinWidth(c))
  }
  const allPinned = Object.fromEntries(CONNECTION_COLUMNS.map((c) => [c.key, 140]))
  assert.deepEqual(connectionColumnWidths(1800, allPinned), allPinned)
})

test('表头、列宽定义与行数据共用同一列目录和滚动容器', () => {
  const view = readFileSync(new URL('../src/components/bottom/ConnectionsView.vue', import.meta.url), 'utf8')
  assert.match(view, /class="cp-conn-body"[\s\S]*?<table[\s\S]*?<colgroup>[\s\S]*?v-for="c in CONNECTION_COLUMNS"/)
  assert.match(view, /<thead[\s\S]*?v-for="c in CONNECTION_COLUMNS"[\s\S]*?<ColumnResizeHandle[\s\S]*?@resize="resizeColumn\(c\.key, \$event\)"/)
  assert.match(view, /<tbody>[\s\S]*?v-for="c in CONNECTION_COLUMNS"/)
})
