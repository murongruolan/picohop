import { test } from 'node:test'
import assert from 'node:assert/strict'
import { useNativeResize } from '../src/nativeframe.mjs'

test('the Windows main view stops synthetic top-edge resize; floating views keep it', async () => {
  const listeners = new Map()
  const messages = []
  globalThis.window = {
    _wails: { environment: { OS: 'windows' }, flags: {} },
    chrome: { webview: { postMessage: (msg) => messages.push(msg) } },
    innerWidth: 960,
    innerHeight: 640,
    addEventListener: (type, listener) => listeners.set(type, listener),
    setInterval: () => 0,
    getComputedStyle: () => ({ getPropertyValue: () => '' }),
  }
  globalThis.document = {
    body: { style: { cursor: '' } },
    documentElement: { clientWidth: 960, clientHeight: 640 },
    addEventListener() {},
  }
  globalThis.MouseEvent = class { buttons = 0 }
  globalThis.HTMLElement = class {}
  globalThis.Node = class {}

  try {
    await import('../node_modules/@wailsio/runtime/dist/drag.js')
    const mouse = (type, buttons) => listeners.get(type)({
      type, buttons, button: 0, clientX: 480, clientY: 1,
      stopImmediatePropagation() {}, stopPropagation() {}, preventDefault() {},
    })

    useNativeResize(window, 'node')
    window._wails.setResizable(true)
    mouse('mousemove', 0)
    assert.equal(document.body.style.cursor, 'ns-resize')
    mouse('mousedown', 1)
    mouse('mousemove', 1)
    mouse('mouseup', 0)
    assert.deepEqual(messages, ['wails:resize:n-resize'])

    useNativeResize(window, '')
    window._wails.setResizable(true)
    mouse('mousemove', 0)
    assert.equal(document.body.style.cursor, '')
    mouse('mousedown', 1)
    mouse('mousemove', 1)
    mouse('mouseup', 0)
    assert.deepEqual(messages, ['wails:resize:n-resize'])
  } finally {
    for (const name of ['window', 'document', 'MouseEvent', 'HTMLElement', 'Node']) delete globalThis[name]
  }
})

test('a regular browser does not change the Wails runtime resize hook', () => {
  const setResizable = () => assert.fail('no native frame in a browser')
  const host = { _wails: { setResizable } }
  useNativeResize(host, '')
  assert.equal(host._wails.setResizable, setResizable)
})
