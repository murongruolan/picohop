<script setup>
import { onBeforeUnmount, onErrorCaptured, onMounted, ref } from 'vue'
import { ElConfigProvider } from 'element-plus/es/components/config-provider/index'
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import NodeDialog from './components/dialogs/NodeDialog.vue'
import Notifications from './components/Notifications.vue'
import { useStore } from './store'
import { useUi } from './ui'
import api, { notify, onEvent } from './api'
import { parseEditorPayload } from './floateditor.mjs'

const store = useStore()
const ui = useUi()
const editor = ref(null)
const params = new URLSearchParams(location.search)
const session = params.get('session') || ''
ui.floatMode = true
store.editorSession = session
let disposed = false
let ready = false
let submitting = false
let refreshTimer = null
let frame = null
let refreshRequest = null
let dirty = false
const offs = []
const media = window.matchMedia('(prefers-color-scheme: dark)')

function applyTheme() {
  document.documentElement.classList.toggle('dark',
    store.theme === 'dark' || (store.theme === 'system' && media.matches))
}

function fail(error) {
  console.error('编辑窗口初始化失败', error)
  api.failFloatDialog(session).catch(() => {})
}

function refreshContext() {
  dirty = true
  if (refreshRequest) return refreshRequest
  refreshRequest = (async () => {
    let context
    while (dirty && !disposed) {
      dirty = false
      context = await store.refreshEditorContext()
      if (!disposed) applyTheme()
    }
    return context
  })().finally(() => { refreshRequest = null })
  return refreshRequest
}

function changed() {
  if (disposed || refreshTimer) return
  refreshTimer = setTimeout(() => {
    refreshTimer = null
    refreshContext().catch((error) => {
      if (!disposed) notify('error', '编辑选项刷新失败', String(error?.message || error))
    })
  }, 100)
}

async function formReady() {
  if (ready || disposed) return
  ready = true
  try {
    await api.readyFloatDialog(session)
    if (disposed) return
    document.documentElement.dataset.editorReady = 'true'
    // A visible-frame marker, not an initialization gate: hidden WebViews can
    // throttle animation frames indefinitely.
    frame = requestAnimationFrame(() => {
      api.floatPainted(session).catch(() => {})
    })
    if (params.get('devopen') === 'floatsubmit') {
      ui.closeNodeDialog({ submitted: false, via: 'float-self-test' })
    }
    if (params.get('devopen') === 'floatdrag') {
      const dialog = document.querySelector('.el-dialog.cp-dialog')
      const header = dialog?.querySelector('.el-dialog__header')
      if (!header) throw new Error('找不到编辑窗口标题栏')
      const rect = header.getBoundingClientRect()
      const x = rect.left + 60, y = rect.top + rect.height / 2
      for (const [type, target, dx, dy] of [
        ['mousedown', header, 0, 0], ['mousemove', document, 140, 70], ['mouseup', document, 140, 70],
      ]) target.dispatchEvent(new MouseEvent(type, {
        clientX: x + dx, clientY: y + dy, bubbles: true, cancelable: true,
        button: 0, buttons: type === 'mouseup' ? 0 : 1,
      }))
      const ok = !dialog.style.transform && document.documentElement.scrollWidth <= innerWidth + 1
      notify(ok ? 'success' : 'error', '浮动窗口拖动归属测试', ok ? '拖动只归窗口管' : '卡片被拖动或横向溢出', 0)
    }
  } catch (error) {
    fail(error)
  }
}

ui.onNodeDialogClosed = async (result) => {
  if (submitting || disposed) return
  submitting = true
  try {
    await api.submitFloatDialog(JSON.stringify(result || { submitted: false }), session)
  } catch (error) {
    submitting = false
    if (!disposed) notify('error', '关闭编辑窗口失败', String(error?.message || error))
  }
}

onMounted(async () => {
  try {
    if (!session || params.get('float') !== 'node') throw new Error('编辑窗口会话无效')
    // Configuration changes matter here; one-second traffic events do not.
    offs.push(onEvent('nodes', changed), onEvent('subscriptions', changed))
    offs.push(onEvent('floatCloseRequested', id => {
      if (!disposed && String(id) === session) editor.value?.requestClose()
    }))
    const context = await refreshContext()
    if (disposed) return
    applyTheme()
    const payload = parseEditorPayload(context.payload)
    ui.openNodeDialog(payload.mode, payload.node, payload.navigation)
    media.addEventListener('change', applyTheme)
  } catch (error) {
    fail(error)
  }
})

function stop() {
  if (disposed) return
  disposed = true
  clearTimeout(refreshTimer)
  if (frame != null) cancelAnimationFrame(frame)
  offs.splice(0).forEach((off) => off())
  media.removeEventListener('change', applyTheme)
  window.removeEventListener('pagehide', stop)
  ui.onNodeDialogClosed = null
}
window.addEventListener('pagehide', stop)
onBeforeUnmount(stop)
onErrorCaptured((error) => {
  if (!ready) fail(error)
})
</script>

<template>
  <ElConfigProvider :locale="zhCn" size="small" :z-index="2000">
    <NodeDialog ref="editor" @ready="formReady" />
    <Notifications />
  </ElConfigProvider>
</template>
