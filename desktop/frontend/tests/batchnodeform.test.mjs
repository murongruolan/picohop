import assert from 'node:assert/strict'
import { test } from 'node:test'
import { batchNodeChanges, initialBatchValues } from '../src/batchnodeform.mjs'

const fields = [
  { key: 'remark', kind: 'text', mixed: true, value: null },
  { key: 'hopInterval', kind: 'text', mixed: true, value: null },
  { key: 'upMbps', kind: 'integer', mixed: false, value: 5 },
  { key: 'tls.allowInsecure', kind: 'boolean', mixed: true, value: null },
  { key: 'tls.alpn', kind: 'tags', mixed: false, value: ['h2'] },
  { key: 'tls.realityPublicKey', kind: 'text', required: true, mixed: true, value: null },
  { key: 'obfs', kind: 'select', mixed: false, value: '', options: [{ value: '' }, { value: 'gecko' }] },
]

test('mixed values start unset and the form does not alias tag defaults', () => {
  const values = initialBatchValues(fields)
  assert.equal(values.hopInterval, undefined)
  assert.equal(values.upMbps, '5')
  assert.equal(values['tls.allowInsecure'], undefined)
  assert.equal(values.obfs, '')
  values['tls.alpn'].push('http/1.1')
  assert.deepEqual(fields.find((f) => f.key === 'tls.alpn').value, ['h2'])
  assert.deepEqual(batchNodeChanges(fields, {}, values), { changes: {}, incomplete: false })
})

test('only checked known keys are sent, including intentional empty, zero and false values', () => {
  const checked = { hopInterval: true, upMbps: true, 'tls.allowInsecure': true, obfs: true, password: true }
  const values = { ...initialBatchValues(fields), hopInterval: '', upMbps: '0', 'tls.allowInsecure': false,
    remark: 'not checked', password: 'not a field' }
  assert.deepEqual(batchNodeChanges(fields, checked, values), {
    changes: { hopInterval: '', upMbps: 0, 'tls.allowInsecure': false, obfs: '' },
    incomplete: false,
  })
  checked.hopInterval = false
  assert.ok(!Object.hasOwn(batchNodeChanges(fields, checked, values).changes, 'hopInterval'))
})

test('mixed checked fields require an explicit value, but a chosen empty list is valid', () => {
  const tags = { key: 'tls.alpn', kind: 'tags', mixed: true, value: null }
  const values = initialBatchValues([tags])
  const checked = { 'tls.alpn': true }
  assert.deepEqual(batchNodeChanges([tags], checked, values), { changes: {}, incomplete: true })
  values['tls.alpn'] = []
  assert.deepEqual(batchNodeChanges([tags], checked, values), {
    changes: { 'tls.alpn': [] }, incomplete: false,
  })
})

test('unsupported options, incomplete numbers and blank required values are rejected', () => {
  const inspect = (key, value) => batchNodeChanges(fields, { [key]: true }, { [key]: value })
  for (const value of ['', null, '0.5', '-1', '9007199254740992']) {
    assert.deepEqual(inspect('upMbps', value), { changes: {}, incomplete: true })
  }
  assert.deepEqual(inspect('obfs', 'not in choices'), { changes: {}, incomplete: true })
  assert.deepEqual(inspect('tls.realityPublicKey', '  '), { changes: {}, incomplete: true })
  const unsupported = { ...fields.at(-1), value: 'not in choices' }
  assert.equal(initialBatchValues([unsupported]).obfs, undefined)
})
