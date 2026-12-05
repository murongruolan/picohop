export function applyEditorContext(store, context) {
  if (!context?.meta?.protocols?.length) throw new Error('编辑窗口缺少协议定义')
  store.meta = context.meta
  store.nodes = context.nodes || []
  store.subscriptions = context.subscriptions || []
  store.summary = { frontDesc: context.frontDesc || '' }
  store.theme = context.theme || 'system'
  store.ready = true
  // Do not set settingsLoaded: the editor never loads or saves full settings.
  return context
}

export function parseEditorPayload(raw) {
  const payload = JSON.parse(raw || '{}')
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
    throw new Error('编辑窗口初始数据无效')
  }
  const mode = payload.mode || 'add'
  if (!['add', 'edit'].includes(mode) || (mode === 'edit' && !payload.node?.id)) {
    throw new Error('编辑节点数据已失效，请重新打开')
  }
  const navigation = Array.isArray(payload.navigation)
    ? [...new Set(payload.navigation.filter(id => typeof id === 'string' && id))] : []
  return { mode, node: payload.node || null, navigation }
}
