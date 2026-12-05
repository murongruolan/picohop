import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { applyEditorContext, parseEditorPayload } from '../src/floateditor.mjs'

test('editor bootstrap updates only required context, not full settings', () => {
  const settings = { theme: 'light', systemProxy: true }
  const store = { settings, settingsLoaded: false }
  const context = { meta: { protocols: [{ value: 'socks5' }] }, theme: 'dark', nodes: [{ id: 'a' }], subscriptions: [{ id: 'g' }], frontDesc: 'direct' }
  assert.equal(applyEditorContext(store, context), context)
  assert.equal(store.settings, settings)
  assert.equal(store.settingsLoaded, false)
  assert.equal(store.ready, true)
  assert.equal(store.theme, 'dark')
  assert.deepEqual(store.summary, { frontDesc: 'direct' })
  assert.deepEqual(store.nodes, context.nodes)
  assert.throws(() => applyEditorContext(store, {}))
})

test('editor payload rejects invalid or stale edit data', () => {
  assert.deepEqual(parseEditorPayload('{}'), { mode: 'add', node: null, navigation: [] })
  assert.equal(parseEditorPayload('{"mode":"edit","node":{"id":"a"}}').node.id, 'a')
  for (const raw of ['null', '[]', 'broken', '{"mode":"other"}', '{"mode":"edit"}']) assert.throws(() => parseEditorPayload(raw))
})

test('editor root does not mount main components or subscribe to traffic refresh', () => {
  const root = readFileSync(new URL('../src/FloatApp.vue', import.meta.url), 'utf8')
  assert.doesNotMatch(root, /NodeTable|BottomPanel|store\.init\(|bindEvents\(|onEvent\(['"]stats/)
  assert.match(root, /<NodeDialog ref="editor" @ready="formReady"/)
  assert.match(root, /api\.readyFloatDialog\(session\)/)
  assert.match(root, /api\.submitFloatDialog\([^\n]*session\)/)
  assert.match(root, /pagehide/)
  const main = readFileSync(new URL('../src/main.js', import.meta.url), 'utf8')
  assert.match(main, /await import\('\.\/FloatApp.vue'\)/)
  const form = readFileSync(new URL('../src/components/dialogs/NodeDialog.vue', import.meta.url), 'utf8')
  assert.match(form, /await nextTick\(\)[\s\S]*?emit\('ready'\)/)
  assert.match(form, /:before-close="requestClose"/)
  assert.match(form, /if \(saving.value\) return/)
})
