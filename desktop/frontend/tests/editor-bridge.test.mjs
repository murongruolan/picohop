import test from 'node:test'
import assert from 'node:assert/strict'
import { register } from 'node:module'
import { createPinia, setActivePinia } from 'pinia'

register(new URL('./helpers/editor-runtime-loader.mjs', import.meta.url))
globalThis.window = { chrome: { webview: { postMessage() {} } } }
const storage = new Map()
globalThis.localStorage = {
  getItem: key => storage.get(key) ?? null,
  setItem: (key, value) => storage.set(key, String(value)),
  removeItem: key => storage.delete(key),
}
const { default: api, subscribeAll } = await import('../src/api.js')
const { useStore } = await import('../src/store.js')
const { notifications, dismiss } = await import('../src/notify.js')
const { calls, respond, emit } = await import('./fixtures/editor-runtime.mjs')

test('real editor bindings always send the explicit window session', async () => {
  calls.length = 0
  respond(() => undefined)
  await api.getFloatContext('42')
  await api.readyFloatDialog('42')
  await api.setFloatSaving('42', true)
  await api.floatPainted('42')
  await api.submitFloatDialog('{"submitted":false}', '42')
  await api.failFloatDialog('42')
  assert.deepEqual(calls, [
    { name: 'main.API.GetFloatContext', args: ['42'] },
    { name: 'main.API.ReadyFloatDialog', args: ['42'] },
    { name: 'main.API.SetFloatSaving', args: ['42', true] },
    { name: 'main.API.FloatPainted', args: ['42'] },
    { name: 'main.API.SubmitFloatDialog', args: ['42', '{"submitted":false}'] },
    { name: 'main.API.FailFloatDialog', args: ['42'] },
  ])
})

test('backend notification dispatch uses a local notify binding and unsubscribes', () => {
  const received = []
  const off = subscribeAll({ notify: (...args) => received.push(args) })
  try {
    emit('cp:notify', 'success\0保存成功\0已保存节点')
    assert.equal(notifications.at(-1).title, '保存成功')
    assert.equal(notifications.at(-1).body, '已保存节点')
    assert.deepEqual(received, [['success', '保存成功', '已保存节点']])
    off()
    emit('cp:notify', 'error\0should not appear')
    assert.equal(received.length, 1)
  } finally {
    off()
    for (const item of [...notifications]) dismiss(item.id)
  }
})

test('all create bindings strip source identity but edit bindings preserve it', async () => {
  calls.length = 0
  respond(() => undefined)
  const node = { id: 'existing', name: 'new', active: true, createdAt: 'old', subId: 'sub', latencyMs: 12, server: '127.0.0.1', port: 1080, editToken: 'version', targetGroup: '', confirmUnassign: true }
  await api.addNode(node)
  await api.updateNode(node)
  assert.deepEqual(calls, [
    { name: 'main.API.AddNode', args: [{ name: 'new', server: '127.0.0.1', port: 1080 }] },
    { name: 'main.API.UpdateNode', args: [node] },
  ])
  assert.equal(node.id, 'existing')
  assert.equal(node.active, true)
})

test('real editor bridge preserves version and transaction metadata, and propagates conflicts', async () => {
  calls.length = 0
  const node = { id: 'n', name: 'node', editToken: 'version' }
  respond(name => name.endsWith('.GetNode') ? node : Promise.reject(new Error('节点配置或归属已变化')))
  const edit = await api.getNode('n')
  edit.targetGroup = ''
  edit.confirmUnassign = true
  await assert.rejects(api.updateNode(edit), /已变化/)
  assert.deepEqual(calls, [
    { name: 'main.API.GetNode', args: ['n'] },
    { name: 'main.API.UpdateNode', args: [{ id: 'n', name: 'node', editToken: 'version', targetGroup: '', confirmUnassign: true }] },
  ])
  assert.equal(edit.name, 'node')
})

test('editor store deduplicates context requests and can recover after failure', async () => {
  setActivePinia(createPinia())
  const store = useStore()
  store.editorSession = '42'
  store.settings = { systemProxy: true }
  calls.length = 0
  let reject
  respond(() => new Promise((_resolve, fail) => { reject = fail }))
  const a = store.refreshEditorContext()
  const b = store.refresh()
  assert.equal(calls.length, 1)
  const rejectedA = assert.rejects(a, /temporary/)
  const rejectedB = assert.rejects(b, /temporary/)
  reject(new Error('temporary'))
  await Promise.all([rejectedA, rejectedB])
  respond(() => ({ payload: '{}', meta: { protocols: [{ value: 'socks5' }] }, nodes: [{ id: 'a' }] }))
  await store.refreshEditorContext()
  assert.equal(calls.length, 2)
  assert.ok(calls.every(call => call.name === 'main.API.GetFloatContext'))
  assert.deepEqual(store.settings, { systemProxy: true })
  assert.equal(store.settingsLoaded, false)
  assert.equal(store.nodes[0].id, 'a')
  store.editorSession = ''
  await assert.rejects(store.refreshEditorContext(), /会话无效/)
})
