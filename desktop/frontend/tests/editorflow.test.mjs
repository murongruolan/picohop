import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { editorFingerprint, editorNodeIds, navigationIds, validateEditor } from '../src/editorflow.mjs'

test('dirty comparison ignores runtime/version changes, normalizes numbers, and detects nested edits', () => {
  const a = { id: 'a', name: 'A', port: 443, listenPort: 0, tls: { enabled: true, alpn: ['h2'] } }
  const b = { ...a, port: '443', listenPort: '', active: true, realMs: 25, editToken: 'new' }
  assert.equal(editorFingerprint(a), editorFingerprint(b))
  assert.notEqual(editorFingerprint(a), editorFingerprint({ ...a, name: 'B' }))
  assert.notEqual(editorFingerprint(a), editorFingerprint({ ...a, tls: { ...a.tls, alpn: ['h3'] } }))
  assert.equal(a.port, 443)
})

test('navigation freezes rendered order, removes ambiguous/deleted ids, and never mutates input', () => {
  const rows = [{ __group: true, children: [{ id: 'b' }, { id: 'a' }] }, { __group: true, children: [] }, { id: 'c' }]
  assert.deepEqual(editorNodeIds(rows), ['b', 'a', 'c'])
  const frozen = ['b', 'a', 'c', 'c', 'gone']
  assert.deepEqual(navigationIds(frozen, [{ id: 'a' }, { id: 'b' }, { id: 'c' }, { id: 'c' }]), ['b', 'a'])
  assert.equal(frozen.length, 5)
})

test('validation is field-specific and protocol-specific, including required credentials', () => {
  const good = { name: 'A', protocol: 'socks5', server: '127.0.0.1', port: 1080, listenPort: 0 }
  assert.deepEqual(validateEditor(good, { showUsername: true, showPassword: true }), {})
  assert.deepEqual(Object.keys(validateEditor({ ...good, name: '', port: 1.5, listenPort: -1 }, {})), ['name', 'port', 'listenPort'])
  assert.equal(validateEditor(good, { showUuid: true }).uuid, '请填写 UUID')
  const hy2 = { ...good, protocol: 'hysteria2', password: 'p', tls: { enabled: true }, ports: '1000-2000,3000', hopInterval: '5-10' }
  assert.deepEqual(validateEditor(hy2, { showPassword: true, showHysteria2: true, tlsRequired: true }), {})
  assert.ok(validateEditor({ ...hy2, ports: '2000-1000', hopInterval: '0' }, { showHysteria2: true }).ports)
  assert.ok(validateEditor({ ...hy2, ports: '2000-1000', hopInterval: '0' }, { showHysteria2: true }).hopInterval)
  assert.deepEqual(validateEditor({ ...good, ports: 'bad', hopInterval: 'bad' }, {}), {})
  assert.ok(validateEditor({ ...good, wireguard: {} }, { showWireGuard: true })['wireguard.privateKey'])
})

test('field props bind to the live form and error focus waits for disabled state to clear', () => {
  const component = readFileSync(new URL('../src/components/dialogs/NodeDialog.vue', import.meta.url), 'utf8')
  assert.match(component, /<el-form\b[^>]*:model="form"/)
  assert.match(component, /saving\.value = false\s+await nextTick\(\)\s+formRef\.value\?[\s\S]*?focus\(/)
})
