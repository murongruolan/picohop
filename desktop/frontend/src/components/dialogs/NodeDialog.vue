<script setup>
/**
 * 添加 / 编辑节点。
 *
 * 本地管理与远端参数分栏，窄窗回单栏；复用同一表单时必须完整复位。
 */
import { computed, nextTick, onBeforeUnmount, reactive, ref, watch } from 'vue'
import { ArrowLeft, ArrowRight, CopyDocument, Key, MagicStick } from '@element-plus/icons-vue'
import { ElMessageBox } from 'element-plus/es/components/message-box/index'
import { useStore } from '../../store'
import { useUi } from '../../ui'
import api, { notify } from '../../api'
import {
  PENDING_PORT,
  isPendingPort,
  listenPortValue,
  portRangeError,
  unassignConfirmMessage,
  unassignImpact,
} from '../../nodeport.mjs'
import {
  MANUAL_GROUP_ID,
  groupOptions as buildGroupOptions,
  groupValueToField,
  isSubNode,
  nodeGroupKey,
  validateGroupChoice,
} from '../../nodegroup'
// 换组要不要"从订阅里取出"的确认、以及保存后的落点判定，与拖动共用同一份实现
// （见 nodedrag.js）。两处各写一份的话，保存与拖动会给出不同的结果。
import { confirmSubExtraction, nodeGroupChangeNeedsExtract } from '../../nodedrag'
// 测试结果一族（realMs / speedMBps / *_At / *Failed…）由测试链路独占写，
// 编辑表单不许把它们带进 UpdateNode：见 src/nodeform.mjs 的 bug 记录。
import { prepareNewNode, stripRuntimeFields } from '../../nodeform.mjs'
import { editorFingerprint, navigationIds, validateEditor } from '../../editorflow.mjs'

const store = useStore()
const ui = useUi()
const emit = defineEmits(['ready'])

const dlg = computed(() => ui.nodeDialog)
const isEdit = computed(() => dlg.value.mode === 'edit')
const isAdd = computed(() => !isEdit.value)
const meta = computed(() => store.meta || {})

const visible = computed({
  get: () => dlg.value.open,
  set: (v) => {
    if (!v) requestClose()
  },
})

/** 空表单。字段与 config.Node 一一对应。 */
function blankForm() {
  return {
    id: '',
    name: '',
    protocol: 'socks5',
    remark: '',
    // 分组：存的是 config.Node.Group（订阅 ID，空 = 手动节点那一组）。
    // 界面上"手动组"用 MANUAL_GROUP_ID 这个哨兵表示 —— 与「前置节点」用
    // 'direct' 表示直连同一个理由：el-select 会把空字符串当成"没选"，
    // 于是永远显示占位符，用户看不出当前到底在哪一组。
    group: '',
    listenHost: '127.0.0.1',
    listenPort: 0,
    listenUsername: '',
    listenPassword: '',
    front: '',
    server: '',
    port: 0,
    username: '',
    password: '',
    uuid: '',
    alterId: 0,
    security: 'auto',
    flow: '',
    method: 'aes-128-gcm',
    upMbps: 0,
    downMbps: 0,
    obfs: '',
    tsubasaIP: '',
    tsubasaObfs: '',
    obfsPassword: '',
    pinSHA256: '',
    ports: '',
    hopInterval: '',
    transport: { network: 'tcp', path: '', host: '', serviceName: '', headerType: '' },
    tls: {
      enabled: false,
      serverName: '',
      alpn: [],
      allowInsecure: false,
      fingerprint: '',
      realityPublicKey: '',
      realityShortId: '',
      realitySpiderX: '',
      // 后量子密钥交换：mihomo 默认关（会在握手前删掉 X25519MLKEM768 key share），
      // 而一部分新版 Xray REALITY 服务端只有收到它才认握手 —— 症状是
      // `REALITY authentication failed`。默认必须与后端一致（false）。
      realitySupportMlkem768: false,
    },
    wireguard: {
      privateKey: '',
      address: '',
      peerPublicKey: '',
      presharedKey: '',
      allowedIPs: '0.0.0.0/0, ::/0',
      persistentKeepalive: 25,
      mtu: 1420,
      dnsServers: [],
    },
  }
}

const form = reactive(blankForm())
const advanced = ref([])

const portStatus = ref(null)
const portError = ref('')
const saving = ref(false)
const initializing = ref(false)
const navigating = ref(false)
const confirming = ref(false)
const errors = ref({})
const saveError = ref('')
const baseline = ref('')
const formRef = ref(null)
const formRules = Object.fromEntries([
  ['name', '请填写别名'], ['server', '请填写服务器地址'], ['port', '请填写远程端口'],
  ['uuid', '请填写 UUID'], ['password', '请填写密码'], ['method', '请选择加密方法'],
  ['wireguard.privateKey', '请填写本端私钥'], ['wireguard.peerPublicKey', '请填写对端公钥'],
  ['wireguard.address', '请填写隧道地址'],
].map(([key, message]) => [key, [{ required: true, message, trigger: 'blur' }]]))
const dirty = computed(() => !initializing.value && baseline.value !== editorFingerprint(form))
const busy = computed(() => saving.value || initializing.value || navigating.value || confirming.value)
const navigation = computed(() => navigationIds(dlg.value.navigation, store.nodes))
const currentIndex = computed(() => navigation.value.indexOf(form.id))
const previousId = computed(() => navigation.value[currentIndex.value - 1] || '')
const nextId = computed(() => currentIndex.value < 0 ? '' : navigation.value[currentIndex.value + 1] || '')
let submitted = false
let formEpoch = 0
let portCheck = 0
let randomRequest = 0
let keyRequest = 0

/** 当前协议的元信息，决定显示哪些字段。 */
const pinfo = computed(
  () => (meta.value.protocols || []).find((p) => p.value === form.protocol) || {},
)

const protocolOptions = computed(() =>
  (meta.value.protocols || []).map((p) => ({ value: p.value, label: p.label })),
)

/**
 * 可选的前置。
 *
 * 排除"自己"，也排除"前置链会绕回自己"的节点 —— 否则会配出一个环路，
 * 激活时无限递归。
 *
 * 注意这里用 'direct' 这个哨兵值表示直连，而不是空字符串：
 * el-select 会把空字符串当成"没选"，于是永远显示占位符"请选择"，
 * 用户根本看不出当前是直连。
 */
const DIRECT = 'direct'

const frontOptions = computed(() => {
  if (form.protocol === 'tsubasa') return [{ value: DIRECT, label: '直连（不使用前置）' }]
  const list = [
    { value: DIRECT, label: '直连（不使用前置）' },
    { value: 'global', label: `全局前置代理 · ${store.summary?.frontDesc || '未配置'}` },
  ]
  for (const n of store.nodes) {
    if (n.id === form.id) continue
    if (wouldCycle(n.id)) continue
    list.push({ value: n.id, label: `节点「${n.name}」 · 127.0.0.1:${n.listenPort}` })
  }
  return list
})

/** 界面上用 'direct'，配置里存空字符串。 */
const frontChoice = computed({
  get: () => (form.front ? form.front : DIRECT),
  set: (v) => {
    form.front = v === DIRECT ? '' : v
  },
})

// ---------------------------------------------------------------------------
// 分组
// ---------------------------------------------------------------------------

/**
 * 这个节点是不是订阅带进来的。
 *
 * 【它现在只影响提示文案，不再影响能不能选】下拉对两种节点都列出全部组：选一个别的组
 * 就是把它从订阅里取出来（与拖动同一条路径），选回自己那条订阅则等于没改。
 */
const isSub = computed(() => isSubNode(form))

/** 可选的分组：手动节点那一组 + 各条订阅（顺序与列表一致）。 */
const groupOptions = computed(() => buildGroupOptions(store.subscriptions, form))

/** 界面上用哨兵值，配置里存空字符串（与 frontChoice 同一套写法）。 */
const groupChoice = computed({
  get: () => form.group || MANUAL_GROUP_ID,
  set: (v) => {
    form.group = groupValueToField(v)
  },
})

/**
 * 这次保存会不会把节点**从订阅里取出来**。
 *
 * 判据放在 nodedrag.js（与拖动同一份）：拿"下拉的取值"与"它当前的 subId"比 ——
 * 相等就是**没改**（用户只是没动这一项），不等才是要提取。这里绝不能写成
 * "它是订阅节点就是要提取"：那会让"打开对话框、什么都不动、按保存"把一个订阅节点
 * 静默变成手动节点。
 */
const willExtract = computed(() => nodeGroupChangeNeedsExtract(form, form.group))

/**
 * 当前所在分组的说明文字，放在选择框旁边（不用长文案占地方）。
 *
 * 【为什么订阅节点仍然要有这一句】它的归属不是"用户设过的分组"而是由订阅推导的
 * （见 internal/config 的 Node.GroupKey），下拉里显示的取值就是它那条订阅 ——
 * 说清楚"这是跟着订阅来的"，用户才知道改它意味着什么。
 */
const groupHint = computed(() => {
  if (!isSub.value) return ''
  const name = String(form.subName || '').trim()
  return name ? `跟随订阅「${name}」` : '跟随订阅'
})

/** 把 candidate 当前置，是否会绕回正在编辑的这个节点。 */
const nodesById = computed(() => new Map(store.nodes.map((n) => [n.id, n])))
function wouldCycle(candidateId) {
  if (!form.id) return false
  const byId = nodesById.value
  let cur = byId.get(candidateId)
  const seen = new Set()
  while (cur) {
    if (cur.id === form.id) return true
    if (seen.has(cur.id)) return true
    seen.add(cur.id)
    const fid = cur.front && cur.front !== 'global' ? cur.front : ''
    cur = fid ? byId.get(fid) : null
  }
  return false
}

// ---------------------------------------------------------------------------
// 打开时初始化
// ---------------------------------------------------------------------------
watch([visible, () => dlg.value.node], async ([v], _old, onCleanup) => {
  onCleanup(() => { ++formEpoch; ++portCheck })
  if (!v) return
  submitted = false
  await initializeForm(dlg.value.node, true)
})

async function initializeForm(src, suggest = false) {
  const epoch = ++formEpoch
  ++portCheck
  initializing.value = true
  errors.value = {}
  saveError.value = ''
  // 【为什么要先删光再赋 blankForm】`Object.assign(form, blankForm())` 只覆盖
  // blankForm 里有的键；上一个节点带进来、blankForm 里没有的键（realMs / speedMBps
  // 这类运行时字段）会**留在表单上**，保存时被深拷贝回传，于是把上一颗节点的
  // 测速结果写给当前节点（"测了 A，之后每编辑保存一个都被填上 396/3.78"）。
  // 先删干净，再赋默认值 —— 这是那起传染 bug 的前端一半根因。
  for (const key of Object.keys(form)) delete form[key]
  Object.assign(form, blankForm())
  portStatus.value = null
  portError.value = ''
  advanced.value = []

  if (src) {
    // 深拷贝，避免直接改到 store 里的对象
    const copy = JSON.parse(JSON.stringify(isEdit.value ? src : prepareNewNode(src)))
    Object.assign(form, copy)
    // 补齐可能缺失的嵌套对象
    form.transport = Object.assign(blankForm().transport, copy.transport || {})
    form.tls = Object.assign(blankForm().tls, copy.tls || {})
    form.tls.alpn = copy.tls?.alpn || []
    form.wireguard = Object.assign(blankForm().wireguard, copy.wireguard || {})
    // 【下拉的初值必须取"显示归属"】nodegroup 的 groupKey 就是后端算好的显示归属
    // （订阅节点是它的订阅 ID，手动节点是用户设的组或空串）。为什么不直接用 copy.group：
    //   1. 列表行是 NodeView，它**没有** group 这个字段（见 internal/app 的 NodeView），
    //      于是订阅节点会以空串开局 —— 而"空串"在判据里等于「手动节点」那一组，
    //      用户打开对话框什么都不动、一按保存就会把它**悄悄提取**成手动节点；
    //   2. 老配置里订阅节点的 Group 字段可能是空的，同一个坑。
    // 放在最后赋值：上面那句 Object.assign 可能又把空串写回来。
    form.group = groupValueToField(nodeGroupKey(copy))
  }
  if (!form.transport.network) form.transport.network = 'tcp'
  if (pinfo.value.tlsRequired || (!src && pinfo.value.tlsDefault)) form.tls.enabled = true
  if (!src) form.port = pinfo.value.defaultPort || 0
  if (form.listenUsername || form.listenPassword) advanced.value = ['adv']

  // 新增时给一个默认端口
  if (!isEdit.value && suggest) {
    const originalPort = form.listenPort
    try {
      const port = await api.suggestPort(form.id)
      if (epoch !== formEpoch || !visible.value) return
      if (form.listenPort === originalPort) form.listenPort = port
    } catch {
      if (epoch !== formEpoch || !visible.value) return
      form.listenPort = 0
    }
  }
  await nextTick()
  if (epoch === formEpoch && visible.value) {
    formRef.value?.clearValidate()
    baseline.value = editorFingerprint(form)
    initializing.value = false
    emit('ready')
  }
}

onBeforeUnmount(() => { ++formEpoch; ++portCheck; ++randomRequest; ++keyRequest })

// 切换协议时补默认值（例如把 TLS 默认打开），不去覆盖用户已经填的内容
watch(
  () => form.protocol,
  (p) => {
    if (initializing.value) return
    const info = (meta.value.protocols || []).find((x) => x.value === p)
    if (!info) return
    if (info.tlsRequired || (info.tlsDefault && !form.tls.enabled && !form.server)) {
      form.tls.enabled = true
    }
    if (!form.port) form.port = info.defaultPort || 0
    if (!form.transport.network) form.transport.network = 'tcp'
  },
)

// ---------------------------------------------------------------------------
// 端口
// ---------------------------------------------------------------------------
async function checkPort() {
  const check = ++portCheck
  const epoch = formEpoch
  const rawPort = form.listenPort
  portError.value = ''
  // 「未分配」不是错误：留空 / 0 都是合法状态（保存后不占用端口、也起不来）。
  // 这里必须**先**判它，否则下面的占用检测会把 0 送去做一次无意义的探测。
  if (isPendingPort(form.listenPort)) {
    portStatus.value = null
    return
  }
  const p = listenPortValue(form.listenPort)
  const rangeErr = portRangeError(p)
  if (rangeErr) {
    portStatus.value = null
    portError.value = rangeErr
    return
  }
  try {
    const st = await api.checkPort(p, form.id)
    if (check !== portCheck || epoch !== formEpoch || rawPort !== form.listenPort) return
    portStatus.value = st
    if (!st.free) portError.value = st.message || '端口不可用'
  } catch (e) {
    if (check !== portCheck || epoch !== formEpoch || rawPort !== form.listenPort) return
    portStatus.value = null
    portError.value = String(e?.message || e)
  }
}

/** 「置为未分配」快捷按钮：一键清成 0（运行态的拦截在保存时统一做，这里只改表单）。 */
function markPortPending() {
  form.listenPort = 0
  portError.value = ''
  portStatus.value = null
}

/** 当前表单是不是"未分配"（模板里用它决定显示哪种提示）。 */
const portPending = computed(() => isPendingPort(form.listenPort))

/**
 * 随机端口。
 *
 * 后端会"随机 → 检测占用 → 占用就重随机"，最多 5 次；
 * 抽不到空闲端口时返回那句固定的提示文案。
 * 前端只在确认空闲之后才覆盖输入框。
 */
async function randomPort() {
  const epoch = formEpoch
  const request = ++randomRequest
  const originalPort = form.listenPort
  portError.value = ''
  try {
    const p = await api.randomPort(form.id)
    if (epoch !== formEpoch || request !== randomRequest || originalPort !== form.listenPort || !visible.value) return
    form.listenPort = p
    await checkPort()
  } catch (e) {
    if (epoch !== formEpoch || request !== randomRequest || !visible.value) return
    const msg = String(e?.message || e)
    portError.value = msg
    notify('warning', '随机端口失败', msg)
  }
}

// ---------------------------------------------------------------------------
// WireGuard 密钥
// ---------------------------------------------------------------------------
async function genKeys() {
  const epoch = formEpoch
  const request = ++keyRequest
  const originalKey = form.wireguard.privateKey
  try {
    const k = await api.genWireGuardKey()
    if (epoch !== formEpoch || request !== keyRequest || form.protocol !== 'wireguard' || originalKey !== form.wireguard.privateKey || !visible.value) return
    form.wireguard.privateKey = k.privateKey || ''
    form.wireguard.peerPublicKey = form.wireguard.peerPublicKey || ''
    // 公钥是要交给服务端登记的公开信息，不是凭据，所以照旧走普通复制、不安排清理；
    // 私钥（下面的 copyText）才是必须清的。
    await api.copyText(k.publicKey || '')
    notify(
      'success',
      '已生成密钥对',
      `本端公钥已复制到剪贴板，交给服务端登记：${k.publicKey}`,
    )
  } catch (e) {
    if (epoch !== formEpoch || request !== keyRequest || !visible.value) return
    notify('error', '生成失败', String(e?.message || e))
  }
}

// 复制**凭据**（UUID / WireGuard 私钥）：走敏感复制，后端到点自动清剪贴板。
// 非敏感内容（上面的公钥、别处的日志/端口）不要走这里。
async function copyText(t, label) {
  try {
    const secs = await api.copySensitiveText(t || '')
    notify('success', `已复制${label}`, `${secs} 秒后会自动从剪贴板清除`)
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
}

// ---------------------------------------------------------------------------
// 保存
// ---------------------------------------------------------------------------
async function allowDiscard(action) {
  if (!dirty.value) return true
  confirming.value = true
  try {
    await ElMessageBox.confirm(`「${form.name || '新节点'}」有未保存的修改，${action}将丢弃这些修改。`, '尚未保存', {
      type: 'warning', confirmButtonText: '丢弃修改', cancelButtonText: '继续编辑', appendTo: 'body',
      closeOnClickModal: false,
    })
    return true
  } catch {
    return false
  } finally {
    confirming.value = false
  }
}

async function requestClose() {
  if (busy.value) return
  if (await allowDiscard('关闭')) ui.closeNodeDialog({ submitted })
}
defineExpose({ requestClose })

async function navigateTo(id) {
  if (!id || busy.value) return
  navigating.value = true
  try {
    if (!await allowDiscard('切换节点')) return
    // Fetch before resetting: a deleted/ambiguous target must not erase inputs.
    const node = await api.getNode(id)
    if (node?.id !== id) throw new Error('目标节点已失效')
    await initializeForm(node)
  } catch (e) {
    notify('error', '切换节点失败', String(e?.message || e))
  } finally {
    navigating.value = false
  }
}

async function showErrors(value) {
  errors.value = value
  await nextTick()
  const first = formRef.value?.$el.querySelector('.is-error')
  first?.scrollIntoView({ block: 'center', behavior: 'smooth' })
}

async function save(intent = 'close') {
  if (saving.value) return
  if (busy.value) return
  saving.value = true
  saveError.value = ''
  let committed = false
  try {
    if (ui.floatMode) {
      await api.setFloatSaving(store.editorSession, true)
      await store.refreshEditorContext()
    }
    const saved = await saveForm()
    if (!saved) return
    committed = true
    submitted = true
    if (intent === 'close') {
      ui.closeNodeDialog({ submitted, edit: isEdit.value, name: saved.name })
    } else if (isEdit.value) {
      await initializeForm(saved)
      notify('success', '已应用修改', '可以继续编辑，或切换到其它节点')
    } else {
      // Never derive a new form from the saved record: identity and credentials
      // must not leak across repeated creation in the same window.
      await initializeForm(null, true)
      notify('success', '已添加节点', `「${saved.name}」已保存，可以继续添加`)
    }
  } catch (e) {
    saveError.value = String(e?.message || e)
    if (committed) saveError.value = `节点已保存，但表单更新失败，请关闭后重新打开：${saveError.value}`
    if (/本地端口/.test(saveError.value)) await showErrors({ listenPort: saveError.value })
    else if (/目标分组/.test(saveError.value)) await showErrors({ group: saveError.value })
    notify('error', committed ? '节点已保存，表单更新失败' : isEdit.value ? '保存失败' : '添加失败', saveError.value)
  } finally {
    if (ui.floatMode) await api.setFloatSaving(store.editorSession, false).catch(() => {})
    saving.value = false
    await nextTick()
    formRef.value?.$el.querySelector('.is-error input,.is-error button,.is-error [tabindex="0"]')?.focus({ preventScroll: true })
  }
}

async function saveForm() {
  const invalid = validateEditor(form, pinfo.value)
  if (Object.keys(invalid).length) {
    await showErrors(invalid)
    return
  }
  errors.value = {}
  // 本地端口：未分配（留空 / 0）是合法终态，只有真正分配了才校验范围与占用。
  const listenPort = listenPortValue(form.listenPort)
  const rangeErr = portRangeError(listenPort)
  if (rangeErr) {
    await showErrors({ listenPort: rangeErr })
    return
  }
  if (listenPort !== PENDING_PORT) {
    await checkPort()
    const st = portStatus.value
    if (portError.value || (st && !st.free)) {
      await showErrors({ listenPort: portError.value || st.message || '本地端口被占用' })
      return
    }
  }

  // 分组在界面上用哨兵值表示"手动组"，下拉里没选时也算手动组（与 groupChoice 的取值一致）。
  // 校验用**目标取值**：拿 form.group 直接校验的话，"没选任何一项"的空串会被判成非法值。
  const targetGroup = form.group || MANUAL_GROUP_ID
  // 【第一步就先问清楚，而且只问一次】选一个别的组 = 把订阅节点从订阅里取出来；
  // 取消的话**什么都不保存**（连别名、端口这些字段都不写）—— 用户取消一次不可逆的
  // 意图变更之后，配置必须与他打开对话框之前一模一样。
  //
  // 用 form.group 而不是 targetGroup：这个判据必须问"这次要不要提取"，
  // 手动组在两种写法（'__manual' / 空串）下都不是任何订阅 ID，结论一样。
  const extracts = !isAdd.value && !!form.subId && nodeGroupChangeNeedsExtract(form, form.group)
  if (extracts) {
    const ok = await confirmSubExtraction({
      nodes: [form],
      ids: [form.id],
      targetGroup,
      targetLabel: store.groupLabelOf(targetGroup),
    })
    if (!ok) return // 用户取消：什么都不保存，也不关对话框
  }

  // 【运行态的统一提醒】把"正在跑的节点"改成未分配端口，是**会断流**的操作：
  // 它自己要先停，以它为链式前置的下游也得一起停（否则下游会指向一个没人监听的
  // 端口，静默超时）。所以这里拦一次，把下游名字都列出来再让用户决定。
  // 只拦"编辑 + 未分配 + 当前 active"：新增节点还不存在运行态，未运行节点置未分配
  // 本来就是日常操作，不该被打扰。
  let confirmUnassign = false
  if (isEdit.value && listenPort === PENDING_PORT) {
    const current = (store.nodes || []).find((n) => n.id === form.id) || {}
    const impact = unassignImpact({ node: current, nodes: store.nodes || [] })
    if (impact.needsConfirm) {
      try {
        await ElMessageBox.confirm(
          unassignConfirmMessage({ subject: `节点「${current.name || form.name}」`, dependents: impact.dependents }),
          '该节点正在运行',
          {
            type: 'warning',
            confirmButtonText: '停用并置为未分配',
            cancelButtonText: '取消',
            // 浮窗（?float=node）里 ElMessageBox 默认会挂到 body，浮窗本身是个无边框窗口，
            // 挂 body 没问题；这里显式写出来是为了不让它继承对话框的 append-to-body 层级。
            appendTo: 'body',
          },
        )
      } catch {
        return // 取消：留在编辑框，一个字段都不写
      }
      confirmUnassign = true
    }
  }

  // 【发送前先摘掉运行时字段】form 里可能还粘着上一个节点的测速结果（见上面的
  // 复位说明）；即便复位补全了，这里再摘一道，保证"编辑什么时候都不改测试结果"。
  const payload = stripRuntimeFields(JSON.parse(JSON.stringify(form)))
  // Editing, ownership changes and confirmed unassign commit together after
  // the backend checks the edit version. Never stop or move a stale form first.
  payload.group = isSub.value && !extracts ? '' : groupValueToField(form.group)
  if (isEdit.value) {
    payload.targetGroup = groupValueToField(form.group)
    payload.confirmUnassign = confirmUnassign
  }
  // 校验放在真正要落盘的取值上。
  if (isSub.value && !extracts) {
    // 订阅节点原地不动：分组不受这次保存影响，没什么可校验的
  } else {
    const err = validateGroupChoice(payload.group || MANUAL_GROUP_ID, groupOptions.value)
    if (err) {
      await showErrors({ group: err })
      return
    }
  }
  payload.listenPort = listenPort
  payload.port = Number(payload.port)
  payload.alterId = Number(payload.alterId) || 0
  payload.upMbps = Number(payload.upMbps) || 0
  payload.downMbps = Number(payload.downMbps) || 0
  payload.wireguard.persistentKeepalive = Number(payload.wireguard.persistentKeepalive) || 0
  payload.wireguard.mtu = Number(payload.wireguard.mtu) || 0
  if (payload.protocol !== 'wireguard') payload.wireguard = null

  return isEdit.value ? await api.updateNode(payload) : await api.addNode(payload)
}


const alpnPresets = ['http/1.1', 'h2', 'h3']
const obfsOptions = [
  { value: '', label: '不使用混淆' },
  { value: 'salamander', label: 'salamander' },
  { value: 'gecko', label: 'gecko' },
]
const flowOptions = [
  { value: '', label: '不使用（推荐）' },
  { value: 'xtls-rprx-vision', label: 'xtls-rprx-vision' },
]
</script>

<template>
  <el-dialog
    v-model="visible"
    class="cp-dialog cp-node-dialog"
    :title="isEdit ? '编辑节点' : '添加节点'"
    width="1060px"
    top="4vh"
    :draggable="!ui.floatMode"
    :close-on-click-modal="false"
    :before-close="requestClose"
    :close-on-press-escape="!busy"
    :show-close="!busy"
    append-to-body
  >
    <div class="cp-editor-toolbar">
      <span class="cp-editor-name" :title="form.name">{{ form.name || '新节点' }}</span>
      <span class="cp-editor-state" role="status">{{ saving ? '正在保存…' : dirty ? '有未保存的修改' : '未修改' }}</span>
      <div v-if="isEdit && navigation.length > 1" class="cp-editor-nav" aria-label="切换编辑节点">
        <el-button :icon="ArrowLeft" :disabled="busy || !previousId" @click="navigateTo(previousId)">上一个</el-button>
        <span class="cp-dim">{{ currentIndex < 0 ? '—' : currentIndex + 1 }} / {{ navigation.length }}</span>
        <el-button :disabled="busy || !nextId" @click="navigateTo(nextId)">下一个<el-icon><ArrowRight /></el-icon></el-button>
      </div>
    </div>
    <div v-if="saveError" class="cp-editor-error" role="alert">{{ saveError }}</div>
    <el-form ref="formRef" :model="form" :rules="formRules" :validate-on-rule-change="false" class="cp-form cp-editor-layout" label-position="top" :disabled="busy" @submit.prevent>
      <section class="cp-editor-local" aria-label="本地与管理">
      <div class="cp-section">本地与管理</div>

      <el-row :gutter="14">
        <el-col :span="12">
          <el-form-item label="别名" prop="name" :error="errors.name" required>
            <el-input v-model="form.name" placeholder="给这个节点起个名字" maxlength="60" />
          </el-form-item>
        </el-col>
        <el-col :span="12">
          <el-form-item label="类型" required>
            <el-select v-model="form.protocol" style="width: 100%">
              <el-option
                v-for="p in protocolOptions"
                :key="p.value"
                :label="p.label"
                :value="p.value"
              />
            </el-select>
          </el-form-item>
        </el-col>
      </el-row>

      <!-- 分组：手动节点与订阅节点都列出**全部**组。订阅节点选一个别的组 = 把它从订阅里
           取出来（与拖动同一条路径，保存前会弹一次确认）；选回它自己那条订阅则等于没改。
           与「前置节点」同一套写法：哨兵值 + 一个 ? 悬浮说明，不占正文篇幅。 -->
      <el-form-item label="分组" prop="group" :error="errors.group">
        <!-- 【这类名不能叫 cp-group-row】列表里分组头那一行 `<tr class="cp-group-row">`
             （见 NodeTable.vue 的 rowClass）已经占用了这个名字，而 styles.css 里那条
             规则是 `display: flex` —— 一旦被它命中，表格行就不再是 table-row，
             整行会被当成 flex 容器：`<td colspan=N>` 被收缩到内容宽度（实测 100px，
             而表格可用宽度 1164px），组头不再是横贯整行的一条连续带。 -->
        <div class="cp-group-field">
          <el-select v-model="groupChoice" class="cp-editor-group-select">
            <el-option v-for="o in groupOptions" :key="o.value" :label="o.label" :value="o.value" />
          </el-select>
          <el-tooltip
            content="手动节点：选哪一组就显示在哪一组（仍是手动节点，订阅刷新不会动它）。订阅节点：选回它自己那条订阅 = 什么都没改；选别的组（含「手动节点」）= 把它从订阅里取出来变成手动节点，保存前会先问一次 —— 取出之后订阅刷新不再更新它，而且机场那边同样的节点不会自己再回来"
            placement="top"
            :show-after="400"
          >
            <span class="cp-tip-icon cp-editor-field-help">?</span>
          </el-tooltip>
          <!-- 订阅节点：选回自己那条订阅 = 没改，说清"这一项为什么是它那条订阅"；
               选了别的组就换成一条警告，让用户在按保存之前就看见这次会取出（保存前还会再问一次） -->
          <span v-if="willExtract" class="cp-dim" style="font-size: 11.5px; color: var(--cp-warning)">
            保存后会从订阅里取出
          </span>
          <span v-else-if="isSub" class="cp-dim" style="font-size: 11.5px">{{ groupHint }}</span>
        </div>
      </el-form-item>

      <!-- 端口：刻意排在协议参数之前。可以留空/填 0 =「未分配」（不占端口、未激活时起不来） -->
      <el-form-item label="本地代理端口" prop="listenPort" :error="errors.listenPort">
        <div class="cp-port-row">
          <el-input
            v-model="form.listenPort"
            style="width: 178px"
            type="number"
            :placeholder="isAdd ? '留空 = 自动分配' : '留空 = 未分配'"
            @blur="checkPort"
          >
            <template #prepend>127.0.0.1:</template>
          </el-input>
          <el-button :icon="MagicStick" @click="randomPort">随机</el-button>
          <el-button @click="markPortPending">{{ isAdd ? '自动分配' : '置为未分配' }}</el-button>
          <span v-if="portPending" class="cp-pending-text">{{ isAdd ? '保存时自动分配可用端口' : '未分配（保存后暂不占用端口）' }}</span>
          <span v-else-if="portError" class="cp-error-text">{{ portError }}</span>
          <span v-else-if="portStatus && portStatus.free" class="cp-ok-text">端口可用</span>
        </div>
      </el-form-item>

      <el-form-item label="前置节点" prop="front" :error="errors.front">
        <el-select v-model="frontChoice" style="width: 100%" filterable>
          <el-option
            v-for="o in frontOptions"
            :key="o.value"
            :label="o.label"
            :value="o.value"
          />
        </el-select>
        <el-tooltip
            content="不选＝直连；选「全局前置代理」走设置里的前置；选某个节点＝经它的本地端口转发（形成链路：前置节点 → 本节点）"
            placement="top"
            :show-after="400"
          >
            <span class="cp-tip-icon cp-editor-field-help">?</span>
          </el-tooltip>
        </el-form-item>

      <el-form-item label="备注">
        <el-input v-model="form.remark" type="textarea" :rows="2" resize="vertical" placeholder="可选，方便以后认出来" maxlength="200" />
      </el-form-item>
      <el-collapse v-model="advanced">
        <el-collapse-item name="adv">
          <template #title>
            本地端口鉴权
            <span v-if="form.listenUsername || form.listenPassword" class="cp-editor-configured">已配置</span>
            <el-tooltip content="默认仅本机免鉴权；允许局域网时请配置完整的用户名和密码" placement="top" :show-after="400">
              <span class="cp-tip-icon">?</span>
            </el-tooltip>
          </template>
          <el-form-item label="用户名">
            <el-input v-model="form.listenUsername" placeholder="默认为空" />
          </el-form-item>
          <el-form-item label="密码">
            <el-input v-model="form.listenPassword" type="password" show-password placeholder="默认为空" />
          </el-form-item>
        </el-collapse-item>
      </el-collapse>
      </section>
      <section class="cp-editor-remote" aria-label="服务器与协议">
      <div class="cp-section">服务器</div>
      <el-row :gutter="14">
        <el-col :span="16">
          <el-form-item :label="form.protocol === 'wireguard' ? '服务端地址' : '服务器地址'" prop="server" :error="errors.server" required>
            <el-input v-model="form.server" placeholder="域名或 IP" />
          </el-form-item>
        </el-col>
        <el-col :span="8">
          <el-form-item :label="form.protocol === 'wireguard' ? 'Endpoint 端口' : '远程端口'" prop="port" :error="errors.port" required>
            <!--
              用 :model-value 而不是 v-model：远程端口为 0 时要显示占位符而不是"0"，
              否则用户会以为已经填好了。
            -->
            <el-input
              :model-value="form.port === 0 ? '' : form.port"
              type="number"
              :placeholder="String(pinfo.defaultPort || 443)"
              @update:model-value="(v) => (form.port = v === '' || v === null ? 0 : Number(v))"
            />
          </el-form-item>
        </el-col>
      </el-row>

      <!-- ------------------------------------------------------------ -->
      <template v-if="pinfo.showUsername">
        <el-row :gutter="14">
          <el-col :span="12">
            <el-form-item label="用户名">
              <el-input v-model="form.username" placeholder="可选" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="密码">
              <el-input v-model="form.password" type="password" show-password placeholder="可选" />
            </el-form-item>
          </el-col>
        </el-row>
      </template>

      <!-- VMess / VLESS -->
      <template v-if="pinfo.showUuid || pinfo.showFlow">
        <el-form-item v-if="pinfo.showUuid" label="UUID" prop="uuid" :error="errors.uuid" required>
          <el-input v-model="form.uuid" placeholder="xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx">
            <template #append>
              <el-button :icon="CopyDocument" @click="copyText(form.uuid, 'UUID')" />
            </template>
          </el-input>
        </el-form-item>
        <el-row :gutter="14">
          <el-col v-if="pinfo.showAlterId" :span="12">
            <el-form-item label="AlterId">
              <el-input v-model="form.alterId" type="number" placeholder="0" />
            </el-form-item>
          </el-col>
          <el-col v-if="pinfo.showSecurity" :span="12">
            <el-form-item label="加密方式">
              <el-select v-model="form.security" style="width: 100%">
                <el-option
                  v-for="s in meta.vmessSecurities || []"
                  :key="s"
                  :label="s"
                  :value="s"
                />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col v-if="pinfo.showFlow" :span="12">
            <el-form-item label="流控 Flow">
              <el-select v-model="form.flow" style="width: 100%">
                <el-option v-for="f in flowOptions" :key="f.value" :label="f.label" :value="f.value" />
              </el-select>
            </el-form-item>
          </el-col>
        </el-row>
      </template>

      <!-- Shadowsocks -->
      <el-row v-if="pinfo.showMethod" :gutter="14">
        <el-col :span="12">
          <el-form-item label="加密方法" prop="method" :error="errors.method" required>
            <el-select v-model="form.method" style="width: 100%" filterable allow-create>
              <el-option
                v-for="m in meta.shadowsocksMethods || []"
                :key="m"
                :label="m"
                :value="m"
              />
            </el-select>
          </el-form-item>
        </el-col>
        <el-col :span="12">
          <el-form-item label="密码" prop="password" :error="errors.password" required>
            <el-input v-model="form.password" type="password" show-password />
          </el-form-item>
        </el-col>
      </el-row>

      <!-- Trojan / Hysteria2 密码（socks5/http 的密码已经在上面那一行里了） -->
      <el-form-item
        v-if="!pinfo.showMethod && !pinfo.showUsername && pinfo.showPassword"
        label="密码"
        prop="password"
        :error="errors.password"
        required
      >
        <el-input v-model="form.password" type="password" show-password />
      </el-form-item>

      <template v-if="form.protocol === 'tsubasa'">
        <el-form-item label="内部地址" prop="tsubasaIP" :error="errors.tsubasaIP">
          <el-input v-model.trim="form.tsubasaIP" placeholder="10.9.0.0/24（可选）" />
        </el-form-item>
        <el-form-item label="混淆前缀">
          <el-select v-model="form.tsubasaObfs" placeholder="tls（默认）">
            <el-option label="tls" value="tls" />
            <el-option label="none" value="none" />
          </el-select>
        </el-form-item>
        <div class="cp-hint">使用 yamabiko.exe 本地代理，仅支持直连前置，不创建 TUN 网卡。</div>
      </template>
      <template v-if="pinfo.showHysteria2">
        <div class="cp-section">Hysteria2 · 端口跳跃</div>
        <el-row :gutter="14">
          <el-col :span="16">
            <el-form-item label="端口跳跃" prop="ports" :error="errors.ports">
              <el-input v-model="form.ports" placeholder="1000-2000,3000" />
              <div class="cp-hint">留空只用远程端口；填写后从端口集合中选择</div>
            </el-form-item>
          </el-col>
          <el-col :span="8">
            <el-form-item label="跳跃间隔" prop="hopInterval" :error="errors.hopInterval">
              <el-input v-model="form.hopInterval" placeholder="默认 30 秒" />
              <div class="cp-hint">秒数或区间，如 5-10</div>
            </el-form-item>
          </el-col>
        </el-row>
      </template>
      <!-- ------------------------------------------------------------ -->
      <template v-if="pinfo.showTransport">
        <div class="cp-section">传输层</div>
        <el-row :gutter="14">
          <el-col :span="8">
            <el-form-item label="网络">
              <el-select v-model="form.transport.network" style="width: 100%">
                <el-option
                  v-for="n in meta.transportNetworks || []"
                  :key="n"
                  :label="n"
                  :value="n"
                />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col v-if="form.transport.network === 'grpc'" :span="16">
            <el-form-item label="服务名">
              <el-input v-model="form.transport.serviceName" placeholder="gRPC serviceName" />
            </el-form-item>
          </el-col>
          <template v-else>
            <el-col :span="8">
              <el-form-item label="路径">
                <el-input v-model="form.transport.path" placeholder="/path" />
              </el-form-item>
            </el-col>
            <el-col :span="8">
              <el-form-item label="Host">
                <el-input v-model="form.transport.host" placeholder="伪装域名" />
              </el-form-item>
            </el-col>
          </template>
        </el-row>
      </template>

      <!-- ------------------------------------------------------------ -->
      <template v-if="pinfo.showTls">
        <div class="cp-section">TLS</div>
        <el-row :gutter="14">
          <el-col :span="8">
            <el-form-item label="启用 TLS" prop="tls.enabled" :error="errors['tls.enabled']">
              <el-switch v-model="form.tls.enabled" :disabled="pinfo.tlsRequired" />
            </el-form-item>
          </el-col>
          <el-col :span="16">
            <el-form-item label="SNI">
              <el-input v-model="form.tls.serverName" placeholder="留空则用服务器地址" />
            </el-form-item>
          </el-col>
        </el-row>
        <el-row :gutter="14">
          <el-col :span="8">
            <el-form-item label="指纹">
              <el-select v-model="form.tls.fingerprint" style="width: 100%" clearable placeholder="不使用">
                <el-option
                  v-for="f in meta.utlsFingerprints || []"
                  :key="f"
                  :label="f"
                  :value="f"
                />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col :span="10">
            <el-form-item label="ALPN">
              <el-select
                v-model="form.tls.alpn"
                style="width: 100%"
                multiple
                filterable
                allow-create
                default-first-option
                placeholder="可选"
              >
                <el-option v-for="a in alpnPresets" :key="a" :label="a" :value="a" />
              </el-select>
            </el-form-item>
          </el-col>
          <el-col :span="6">
            <el-form-item label="跳过校验">
              <el-tooltip content="允许不安全证书（自签证书时需要）" placement="top">
                <el-switch v-model="form.tls.allowInsecure" />
              </el-tooltip>
            </el-form-item>
          </el-col>
        </el-row>

        <!-- Reality -->
        <template v-if="pinfo.showReality">
          <div class="cp-section">
            Reality
            <el-tooltip
              content="填了公钥即为 Reality：必须启用 TLS，建议「指纹」设为 chrome"
              placement="top"
              :show-after="400"
            >
              <span class="cp-tip-icon">?</span>
            </el-tooltip>
          </div>
          <el-row :gutter="14">
            <el-col :span="12">
              <el-form-item label="公钥 pbk">
                <el-input v-model="form.tls.realityPublicKey" placeholder="服务端的 publicKey" />
              </el-form-item>
            </el-col>
            <el-col :span="6">
              <el-form-item label="ShortId">
                <el-input v-model="form.tls.realityShortId" placeholder="sid" />
              </el-form-item>
            </el-col>
            <el-col :span="6">
              <el-form-item label="SpiderX">
                <el-input v-model="form.tls.realitySpiderX" placeholder="仅用于导出" />
              </el-form-item>
            </el-col>
          </el-row>
          <el-row :gutter="14">
            <!-- 【这一行做成"整行 + 标签在上、开关在右"】
                标签是"支持 X25519MLKEM768"，12.5px 下自然宽 141.05px，而表单默认
                label-width="104px"、标签又自带 12px 右内边距 —— 能放下的只有 92px，
                于是折成两行；第二行不受盒子约束地溢出到盒子下方 20px，
                正好压在下一节「其它」的分隔线上（实测：第二行文字矩形 bottom=442，
                而「其它」节的盒子从 top=440 开始；节盒子体内就是那条 ::after 分隔线）。

                【为什么不是"把 label-width 单独放宽"】试过，两个宽度都量过：
                放宽到 160px 在默认宽度(820px 窗口)下确实一行放下了，但在浮动窗口
                的最小宽度(560px)下这一项的可用内宽只有 253px，标签 160px 之后
                开关（宽 41px）的右边界会越过该项右边界 3px —— 换行修好了，
                却换来"开关被裁掉一半"。**标签横着放，在窄窗口下必然二选一。**
                标签放到上方之后这个取舍就消失了：标签宽度不再受"同一行还要放控件"
                的挤压，窗口再窄也不会折行，控件也始终在自己的行里有完整宽度。 -->
            <el-col :span="24">
              <el-form-item
                class="cp-mlkem-toggle"
                label="支持 X25519MLKEM768"
                label-position="top"
              >
                <el-tooltip
                  content="打开后握手会带上后量子密钥交换。一部分新版 Xray REALITY 服务端只有收到它才认握手，而关着的时候报的是一句「REALITY authentication failed」。默认关（与 mihomo 一致，对只认旧握手的服务端最安全）：连不上时打开它再测一次，还不行就说明问题在公钥/ShortId/SNI。"
                  placement="top"
                  :show-after="400"
                >
                  <el-switch v-model="form.tls.realitySupportMlkem768" />
                </el-tooltip>
              </el-form-item>
            </el-col>
          </el-row>
        </template>
      </template>

      <!-- ------------------------------------------------------------ -->
      <template v-if="pinfo.showHysteria2">
        <div class="cp-section">Hysteria2 · 带宽与混淆</div>
        <el-row :gutter="14">
          <el-col :span="8">
            <el-form-item label="上行 Mbps">
              <el-input v-model="form.upMbps" type="number" placeholder="0 = 不限" />
            </el-form-item>
          </el-col>
          <el-col :span="8">
            <el-form-item label="下行 Mbps">
              <el-input v-model="form.downMbps" type="number" placeholder="0 = 不限" />
            </el-form-item>
          </el-col>
          <el-col :span="8">
            <el-form-item label="混淆">
              <el-select v-model="form.obfs" style="width: 100%">
                <el-option v-for="o in obfsOptions" :key="o.value" :label="o.label" :value="o.value" />
              </el-select>
            </el-form-item>
          </el-col>
        </el-row>
        <el-row :gutter="14">
          <el-col :span="12">
            <el-form-item label="混淆密码" prop="obfsPassword" :error="errors.obfsPassword">
              <el-input
                v-model="form.obfsPassword"
                type="password"
                show-password
                :disabled="!form.obfs"
              />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="PinSHA256">
              <el-input v-model="form.pinSHA256" placeholder="证书公钥固定（可选）" />
            </el-form-item>
          </el-col>
        </el-row>
      </template>

      <!-- ------------------------------------------------------------ -->
      <template v-if="pinfo.showWireGuard">
        <div class="cp-section">
          WireGuard
          <el-tooltip
            content="纯用户态实现：不改系统路由表、不需要管理员权限。前置节点若是 SOCKS5，外层 UDP 经它的 UDP ASSOCIATE 送出"
            placement="top"
            :show-after="400"
          >
            <span class="cp-tip-icon">?</span>
          </el-tooltip><el-button link type="primary" size="small" :icon="Key" @click="genKeys">
            生成密钥对
          </el-button>
        </div>
        <el-form-item label="本端私钥" prop="wireguard.privateKey" :error="errors['wireguard.privateKey']" required>
          <el-input v-model="form.wireguard.privateKey" placeholder="base64 私钥">
            <template #append>
              <el-button :icon="CopyDocument" @click="copyText(form.wireguard.privateKey, '私钥')" />
            </template>
          </el-input>
        </el-form-item>
        <el-row :gutter="14">
          <el-col :span="12">
            <el-form-item label="对端公钥" prop="wireguard.peerPublicKey" :error="errors['wireguard.peerPublicKey']" required>
              <el-input v-model="form.wireguard.peerPublicKey" placeholder="服务端公钥" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="预共享密钥">
              <el-input v-model="form.wireguard.presharedKey" placeholder="可选" />
            </el-form-item>
          </el-col>
        </el-row>
        <el-row :gutter="14">
          <el-col :span="12">
            <el-form-item label="隧道地址" prop="wireguard.address" :error="errors['wireguard.address']" required>
              <el-input v-model="form.wireguard.address" placeholder="10.7.0.2/32" />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="AllowedIPs">
              <el-input v-model="form.wireguard.allowedIPs" placeholder="0.0.0.0/0, ::/0" />
            </el-form-item>
          </el-col>
        </el-row>
        <el-row :gutter="14">
          <el-col :span="8">
            <el-form-item label="Keepalive">
              <el-input v-model="form.wireguard.persistentKeepalive" type="number" placeholder="25" />
            </el-form-item>
          </el-col>
          <el-col :span="8">
            <el-form-item label="MTU">
              <el-input v-model="form.wireguard.mtu" type="number" placeholder="1420" />
            </el-form-item>
          </el-col>
        </el-row>
      </template>

      </section>
    </el-form>

    <template #footer>
      <el-button :disabled="busy" @click="requestClose">{{ isEdit ? '关闭' : '取消' }}</el-button>
      <el-button :disabled="busy" @click="save('continue')">{{ isEdit ? '应用' : '添加并继续' }}</el-button>
      <el-button type="primary" :disabled="busy && !saving" :loading="saving" @click="save('close')">
        {{ isEdit ? '保存并关闭' : '添加并关闭' }}
      </el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.cp-editor-toolbar {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 18px;
  min-width: 0;
  flex-wrap: wrap;
}
.cp-editor-name {
  max-width: 260px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
  color: var(--cp-text);
}
.cp-editor-state {
  color: var(--cp-text-3);
  font-size: 11.5px;
}
.cp-editor-nav {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: 8px;
}
.cp-editor-nav .el-button + .el-button { margin-left: 0; }
.cp-editor-error {
  color: var(--cp-danger);
  margin: 0 0 14px;
  overflow-wrap: anywhere;
}
.cp-editor-layout {
  display: grid;
  grid-template-columns: 290px minmax(0, 1fr);
  align-items: start;
  gap: 26px;
}
.cp-editor-local, .cp-editor-remote { min-width: 0; }
.cp-editor-local :deep(.el-col) { flex: 0 0 100%; max-width: 100%; }
.cp-editor-local :deep(.el-form-item__content) { min-width: 0; }
.cp-editor-group-select { width: 100%; }
.cp-editor-local .cp-group-field { position: relative; }
.cp-editor-field-help { position: absolute; top: -25px; right: 0; }
.cp-editor-local .cp-group-field, .cp-editor-local .cp-port-row { flex-wrap: wrap; }
.cp-editor-local .cp-port-row :deep(.el-input) { flex: 1 1 178px; }
.cp-editor-local .cp-port-row .el-button { margin-left: 0; }
.cp-editor-local :deep(.el-select) { min-width: 0; }
.cp-editor-local .cp-group-field > .cp-dim { flex-basis: 100%; }
.cp-editor-configured { color: var(--cp-accent); margin-left: 8px; font-size: 11px; }
.cp-editor-layout :deep(.el-form-item__error) { position: static; width: 100%; line-height: 1.5; }
.cp-editor-layout :deep(.el-form-item__label) { line-height: 20px; height: auto; margin-bottom: 5px; }
@media (max-width: 859px) {
  .cp-editor-layout { grid-template-columns: minmax(0, 1fr); gap: 16px; }
  .cp-editor-local :deep(.el-col) { flex: 0 0 50%; max-width: 50%; }
  .cp-editor-local .cp-editor-group-select { width: 100%; }
  .cp-editor-name { max-width: 170px; }
  .cp-editor-nav { margin-left: 0; }
}
/* ---------------------------------------------------------------------------
 * 「支持 X25519MLKEM768」这一行：标签在上、开关在右。
 *
 * 【为什么必须给工具类，而不是靠 label-position="top" 一个属性】label-position
 * 只管到"标签变成一行"，两个位置细节还会各自出错：
 *   1. 开关紧贴左边。EP 的内容区是文档流里的块，开关落在最左端，看起来像"这一行
 *      什么都没对齐"；用 margin-left:auto（配合 display:block，让 auto 外边距真的
 *      生效 —— 行内元素上的 auto 外边距会被忽略）把它推到右端，才与上方那些右对齐的
 *      输入框在同一条视觉竖线上。
 *   2. 标签的宽度是 fit-content —— 它的上限就是所在行宽。窄窗口下假如它仍被压得
 *      放不下，就会重新折行，于是又变成"压到下一节"。所以标签这里显式 nowrap：
 *      放不下时宁可整串溢出，也不再折行压线 —— 「不换行、不压到下一节」是硬要求。
 * 这两个值都是布局契约，写在组件自己的 scoped 样式里（不进全局 styles.css：
 * 全局的 .cp-form 是所有对话框共用的，加进去会顺手改到别的对话框）。
 *
 * 【为什么不用 flex 居中/靠右】第一版写的是给内容区 display:flex +
 * justify-content:flex-end。结果 flex 容器的 align-items 默认是 stretch，把标签
 * 从 fit-content 拉伸成了整行宽（实测 170→804px），标签那一行的高度与间距跟着变。
 * 块级 + auto 外边距没有这个副作用。
 * --------------------------------------------------------------------------- */
.cp-mlkem-toggle :deep(.el-form-item__content) {
  display: block;
}
.cp-mlkem-toggle :deep(.el-switch) {
  /* 块级 + margin-left:auto 才能把开关推到右端；width:fit-content 是必须的 ——
     块级化之后 width 默认是 auto（充满整行），开关会被拉成一条横贯整行的控件，
     既不好看也丢了它原本的 40x20 尺寸。 */
  display: block;
  width: fit-content;
  margin-left: auto;
}
.cp-mlkem-toggle :deep(.el-form-item__label) {
  white-space: nowrap;
}
</style>
