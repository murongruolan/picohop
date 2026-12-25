import { prepareNewNode } from './nodeform.mjs'

const numericKeys = new Set(['port', 'listenPort', 'alterId', 'upMbps', 'downMbps', 'persistentKeepalive', 'mtu'])

// Compare editable values only; traffic events and renewed edit tokens are not edits.
export function editorFingerprint(form) {
  function canonical(value, key) {
    if (numericKeys.has(key) && Number.isFinite(Number(value))) return Number(value)
    if (Array.isArray(value)) return value.map(v => canonical(v, ''))
    if (!value || typeof value !== 'object') return value
    return Object.fromEntries(Object.keys(value).sort().map(k => [k, canonical(value[k], k)]))
  }
  return JSON.stringify(canonical(prepareNewNode(form), ''))
}

export function editorNodeIds(rows) {
  return (rows || []).flatMap(row => row.__group ? editorNodeIds(row.children) : row.id ? [row.id] : [])
}

export function navigationIds(frozen, nodes) {
  const counts = new Map()
  for (const n of nodes || []) counts.set(n.id, (counts.get(n.id) || 0) + 1)
  return [...new Set(frozen || [])].filter(id => counts.get(id) === 1)
}

const text = v => String(v ?? '').trim()
const integer = (v, min, max = Number.MAX_SAFE_INTEGER) => Number.isSafeInteger(Number(v)) && Number(v) >= min && Number(v) <= max
function validRange(value, max) {
  const parts = text(value).split('-').map(text)
  return parts.length <= 2 && parts.every(p => /^\+?\d+$/.test(p) && integer(p, 1, max)) && (parts.length === 1 || Number(parts[0]) <= Number(parts[1]))
}

export function validateEditor(form, info) {
  const errors = {}
  if (!text(form.name)) errors.name = '请填写别名'
  if (!text(form.server)) errors.server = '请填写服务器地址'
  if (!integer(form.port, 1, 65535)) errors.port = '应为 1-65535 之间的整数'
  if (Number(form.listenPort) !== 0 && !integer(form.listenPort, 1024, 65535)) errors.listenPort = '应为 1024-65535 之间的整数，或留空 / 填 0'
  if (info.showUuid && !text(form.uuid)) errors.uuid = '请填写 UUID'
  if (info.showPassword && !info.showUsername && !form.password) errors.password = '请填写密码'
  if (info.showMethod && !text(form.method)) errors.method = '请选择加密方法'
  if (info.tlsRequired && !form.tls?.enabled) errors['tls.enabled'] = '该协议必须启用 TLS'
  if (form.protocol === 'tsubasa') {
    if (form.front) errors.front = 'Tsubasa 仅支持直连，请取消前置'
    if (form.tsubasaIP && !/^(?:\d{1,3}\.){3}\d{1,3}\/(?:[0-9]|[12]\d|3[0-2])$/.test(form.tsubasaIP)) errors.tsubasaIP = '请填写 IPv4 CIDR'
  }
  if (info.showHysteria2) {
    if (text(form.obfs) && !form.obfsPassword) errors.obfsPassword = '启用混淆后必须填写混淆密码'
    const ports = text(form.ports)
    if (ports) {
      const parts = ports.split(/[,/]/).filter(p => p !== '')
      if (!parts.length || parts.length > 28 || !parts.every(p => validRange(p, 65535))) errors.ports = '最多 28 段端口或递增区间，例如 1000-2000,3000'
    }
    if (text(form.hopInterval) && !validRange(form.hopInterval)) errors.hopInterval = '填写正整数秒或递增区间，例如 15 或 5-10'
  }
  if (info.showWireGuard) {
    if (!text(form.wireguard?.privateKey)) errors['wireguard.privateKey'] = '请填写本端私钥'
    if (!text(form.wireguard?.peerPublicKey)) errors['wireguard.peerPublicKey'] = '请填写对端公钥'
    if (!text(form.wireguard?.address) || text(form.wireguard.address).split('/').length !== 2) errors['wireguard.address'] = '填写 CIDR 隧道地址，例如 10.7.0.2/32'
  }
  return errors
}
