<script setup>
/**
 * 网络设置：本机对外暴露代理的方式（本地监听 / 鉴权策略 / 端口 / 空闲断开 / 全局节点端口）。
 *
 * 这几项原先埋在设置弹窗的「前置与网络」「运行」两页里 —— 按 docs/BOTTOM_PANEL.md
 * 第 6 步**迁到这里**（是搬家，不是复制：同一件事有两个入口，迟早改漏一处）。
 *
 * 保存走 SaveSettings，后端会整体重启节点让监听地址生效（见 app.SetSettings）；
 * 「全局节点端口」「分流端口」不依赖节点激活状态，由后端的状态机单独维持
 * （见 internal/app/globalport.go / rulesport.go）。
 * 文案规则：只放标签与值，解释一律进 tooltip。
 *
 * 【T2.2 的两条判断都搬去了 lanview.mjs】"哪些节点会被拦、告警怎么说、
 * 哪个端口没起来、表单脏没脏"是纯函数，放在这里就只能靠肉眼，放在 .mjs 里
 * 才能被 `node --test` 那 314 条门禁真正覆盖。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { ElMessageBox } from 'element-plus'
import { useStore } from '../../store'
import { useUi } from '../../ui'
import api, { notify } from '../../api'
import { normalizeGlobalNodePort } from '../../netport'
import { quickLinks as buildQuickLinks, routeOverview, rulesPortSummary } from '../../overview.mjs'
import {
  endpointBadge,
  endpointCopyItems,
  endpointPurpose,
  formFromSettings,
  isDirty,
  lanAlert as buildLanAlert,
  loopbackHintVisible,
  pickAddress,
  portDiagnostics as buildPortDiagnostics,
  settingsFromForm,
  visibleEndpoints,
} from '../../lanview.mjs'

const store = useStore()
const ui = useUi()

const form = ref(formFromSettings({}, normalizeGlobalNodePort))
const saving = ref(false)

// 全局前置的当前值（只知道"有没有配"，不重复展示密码）
const front = ref({})
const frontOk = computed(() => !!store.summary?.frontOk)

// 三个监听口的运行状态（后端算好，前端只显示）。
const gpStatus = ref(null)
const rpStatus = ref(null)

// 「怎么连」的快照（网卡 + 端口路由表）。拿不到就整块隐藏（不显示半截假信息）。
const lanInfo = ref(null)
const lanHost = ref('') // 当前选中的地址（IP 或主机名）
const copying = ref('')

function reset() {
  form.value = formFromSettings(store.settings || {}, normalizeGlobalNodePort)
}
// 设置是异步加载的（store.init 在 onMounted 里 await），所以要等它到位再填一次
watch(() => store.settings, reset, { immediate: true, deep: false })
reset()

/**
 * 「全局节点端口」那一行下面的说明（单端口视角的补充，整体诊断在下方诊断区）。
 */
const globalPortHint = computed(() => {
  const port = form.value.globalNodePort
  if (!port) return { kind: 'off', text: '0 = 关闭（不监听）' }
  const st = gpStatus.value
  if (!st || !st.enabled) return { kind: 'off', text: '0 = 关闭（不监听）' }
  if (st.running) {
    return { kind: 'ok', text: `正在监听 ${st.addr}（走这个端口 = 走全局节点，无需激活它）` }
  }
  if (st.error) return { kind: 'warn', text: st.error }
  return { kind: 'warn', text: '尚未开始监听' }
})

const alert = computed(() =>
  buildLanAlert({
    nodes: store.nodes || [],
    allowLan: form.value.allowLan,
    allowLanAnonymous: form.value.allowLanAnonymous,
  }),
)

/**
 * 三个监听口的统一诊断。
 *
 * 【为什么必须合并展示】主人踩的坑就是"节点看着没问题，实际是全局端口/
 * 分流端口静默起不来"。这三行放在一起，用户一眼能看出是哪一口坏了、为什么。
 */
const diagnostics = computed(() =>
  buildPortDiagnostics({
    nodes: store.nodes || [],
    allowLan: form.value.allowLan,
    allowLanAnonymous: form.value.allowLanAnonymous,
    globalPort: Number(form.value.globalNodePort) || 0,
    globalStatus: gpStatus.value,
    rulesPort: Number((store.settings || {}).rulePort) || 0,
    rulesStatus: rpStatus.value,
    rulesAuth: Boolean(
      ((store.settings || {}).ruleListenUsername || '').trim() &&
        ((store.settings || {}).ruleListenPassword || '').trim(),
    ),
    rulesLocalOnly: Boolean((store.settings || {}).rulePortLocalOnly),
  }),
)

/** 「怎么连」表里真正有意义的行（端口为 0 的不占位置）。 */
const endpoints = computed(() => visibleEndpoints((lanInfo.value && lanInfo.value.endpoints) || []))
const addresses = computed(() => (lanInfo.value && lanInfo.value.addresses) || [])
const hasLanAddr = computed(() => addresses.value.some((a) => !a.isVirtual))

/** 「当前路由总览」四格（纯函数在 overview.mjs，组件只管渲染与点击）。 */
const overview = computed(() =>
  routeOverview({
    settings: store.settings || {},
    nodes: store.nodes || [],
    summary: store.summary || {},
    lanInfo: lanInfo.value,
  }),
)

/** 顶部快捷直达栏（与总览卡的分工：卡说"现在什么样"，栏说"去哪儿改"）。 */
const quickLinks = computed(() =>
  buildQuickLinks({
    front: front.value,
    frontOk: frontOk.value,
    settings: store.settings || {},
    rulesStatus: rpStatus.value,
    ports: [
      Number(form.value.globalNodePort) || 0,
      Number((store.settings || {}).rulePort) || 0,
    ],
  }),
)

const rulesSummary = computed(() =>
  rulesPortSummary({ settings: store.settings || {}, status: rpStatus.value }),
)

const portsRef = ref(null)

/** 有节点配了账密、又没开回环免密时给一句提示：Windows 系统代理填不了账密。 */
const showLoopbackHint = computed(() =>
  loopbackHintVisible({
    allowLan: form.value.allowLan,
    lanAuthExemptLoopback: form.value.lanAuthExemptLoopback,
    nodes: store.nodes || [],
  }),
)

const dirty = computed(() => isDirty(form.value, store.settings || {}, normalizeGlobalNodePort))

async function refreshPortStatuses() {
  const [gp, rp] = await Promise.allSettled([
    api.getGlobalNodePortStatus(),
    api.getRulesPortStatus(),
  ])
  // 拿不到状态不影响设置本身：静默（按"未知"处理，不显示任何结论）
  gpStatus.value = gp.status === 'fulfilled' ? gp.value : null
  rpStatus.value = rp.status === 'fulfilled' ? rp.value : null
}

/**
 * 拉「怎么连」快照。
 *
 * 选中地址要保留（换节点不该把用户手选的网卡跳回去）；只有当前值不在新列表里
 * 或者还是空的时候，才回落到推荐地址。
 */
async function refreshLanInfo() {
  try {
    const info = await api.getLanInfo()
    lanInfo.value = info
    const list = (info && info.addresses) || []
    if (!lanHost.value || !list.some((a) => a.ip === lanHost.value)) {
      const pick = pickAddress(list)
      lanHost.value = pick ? pick.ip : '127.0.0.1'
    }
  } catch {
    lanInfo.value = null
  }
}

onMounted(() => {
  refreshPortStatuses()
  refreshLanInfo()
  loadFront()
})

// 节点停启/换端口之后，端口路由表就过期了 —— store.nodes 变一次拉一次
watch(() => (store.nodes || []).length, refreshLanInfo)
watch(() => store.nodes, refreshLanInfo, { deep: true })

/** 复制：纯文本走 copyText；带凭据的串让后端拼好再走敏感复制（密码不落 DOM）。 */
async function copyEndpoint(ep, item) {
  const key = `${ep.kind}:${ep.id || ep.port}:${item.key}`
  copying.value = key
  try {
    let text = item.text
    if (item.needsBackend) {
      text = await api.lanEndpointURL(ep.kind, ep.id || '', lanHost.value, item.scheme)
    }
    if (ep.hasAuth && item.needsBackend) {
      await api.copySensitiveText(text)
      notify('success', '已复制', '含账密的连接串，60 秒后自动清除剪贴板')
    } else {
      await api.copyText(text)
      notify('success', '已复制', text)
    }
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  } finally {
    copying.value = ''
  }
}

async function copyHost() {
  try {
    await api.copyText(lanHost.value)
    notify('success', '已复制', lanHost.value)
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
}

// ---- T2.4：总览卡与快捷直达 ----

/** 打开设置弹窗并停在指定页签（页签名由 overview.settingsTab 归一化）。 */
function openSettingsTab(tab) {
  ui.settingsInitialTab = tab
  ui.settingsDialog = true
}

/** 「系统代理」那格：点一下就是开关（这是总览卡上唯一有副作用的格子）。 */
async function toggleSystemProxy() {
  const on = !(store.settings || {}).systemProxy
  try {
    await api.setSystemProxyMode(on)
    store.settings = { ...(store.settings || {}), systemProxy: on }
    notify('success', on ? '全局代理已开启' : '全局代理已关闭', '')
    refreshLanInfo()
  } catch (e) {
    notify('error', '切换系统代理失败', String(e?.message || e))
  }
}

/** 「全局节点」那格：在节点列表里选中它（换/取消要走列表右键，那里才有入口）。 */
function selectGlobalNodeRow() {
  const id = (store.settings || {}).globalNodeId
  if (!id) {
    notify('info', '还没有全局节点', '在节点列表右键「设为全局节点」')
    return
  }
  // 单选它：与用户在列表里手点一次等价（store 里没有 selectOnly，只有 selectRow，
  // 而 selectRow 的第二参是"有没有按 Ctrl/Shift"，不传就是纯单选）
  const node = (store.nodes || []).find((n) => n.id === id)
  if (node) store.selectRow(node, null)
  notify('info', '已选中全局节点', '在列表里右键可更换或取消')
}

function scrollPorts() {
  const el = portsRef.value
  if (el && typeof el.scrollIntoView === 'function') el.scrollIntoView({ behavior: 'smooth', block: 'center' })
}

/** 总览卡四格的点击分发（纯函数只给 action 名字）。 */
function onOverviewClick(row) {
  switch (row.action) {
    case 'toggleSysProxy':
      toggleSystemProxy()
      break
    case 'selectNode':
      selectGlobalNodeRow()
      break
    case 'openFront':
      openSettingsTab('front')
      break
    case 'scrollPorts':
      scrollPorts()
      break
    default:
      break
  }
}

async function loadFront() {
  try {
    front.value = (await api.getFront()) || {}
  } catch {
    front.value = {}
  }
}

/**
 * 「允许局域网免密访问」是一次**安全降级**，必须让用户看见代价再点。
 * 取消时保持原值（开关弹回），不做任何隐式默认。
 */
async function onAnonymousChange(next) {
  if (!next) {
    form.value.allowLanAnonymous = false
    return
  }
  try {
    await ElMessageBox.confirm(
      '开启后，没有配置用户名密码的节点会允许局域网内任何人直接使用（无鉴权），流量与额度都算你的。仅建议在完全可信的网络里临时使用。',
      '允许局域网免密访问',
      { type: 'warning', confirmButtonText: '仍然开启', cancelButtonText: '取消' },
    )
    form.value.allowLanAnonymous = true
  } catch {
    // 取消：保持关闭
  }
}

async function save() {
  saving.value = true
  try {
    const next = settingsFromForm(form.value, store.settings || {}, normalizeGlobalNodePort)
    await api.saveSettings(next)
    store.settings = next
    notify('success', '网络设置已保存', '')
    // 状态机是异步对齐的（起监听要建链路），稍等一下再问它的结论。
    // 不这样做的话，刚点完保存就会看到上一轮的结论（例如"还没开始监听"）。
    setTimeout(() => {
      refreshPortStatuses()
      refreshLanInfo()
    }, 400)
  } catch (e) {
    notify('error', '保存失败', String(e?.message || e), 0)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="cp-net">
    <!-- ① 当前路由总览：四格一眼看清"现在出口是什么"（T2.4） -->
    <div class="cp-overview">
      <div
        v-for="row in overview"
        :key="row.key"
        class="cp-ov-cell"
        :class="`is-${row.action}`"
        :title="row.hint"
        @click="onOverviewClick(row)"
      >
        <div class="cp-ov-label">{{ row.label }}</div>
        <div class="cp-ov-value">{{ row.value }}</div>
      </div>
    </div>

    <!-- ② 快捷直达：去哪儿改（与上面的总览卡分工） -->
    <div class="cp-quick">
      <button v-for="q in quickLinks" :key="q.key" class="cp-quick-btn" @click="openSettingsTab(q.tab)">
        <span class="cp-quick-label">{{ q.label }}</span>
        <span class="cp-quick-text" :class="`is-${q.kind || 'off'}`">{{ q.text }}</span>
      </button>
    </div>

    <!-- ③ 怎么连：一句话讲清架构 + 选中地址 + 端口路由表 -->
    <div v-if="lanInfo" class="cp-net-guide">
      <div class="cp-guide-title">局域网怎么连</div>
      <div class="cp-guide-lean">
        本软件每个端口都是 SOCKS5 / HTTP 混合入口；局域网设备填哪个端口，流量就走对应的节点或分流规则。
      </div>

      <div class="cp-guide-addr">
        <span class="cp-guide-addr-label">填这个地址</span>
        <el-select v-model="lanHost" size="small" class="cp-guide-addr-pick" filterable>
          <el-option
            v-for="a in addresses"
            :key="a.ip"
            :label="`${a.ip}（${a.iface}${a.isVirtual ? ' · 虚拟网卡' : ''}${a.recommended ? ' · 推荐' : ''}）`"
            :value="a.ip"
          >
            <span :class="{ 'is-dim': a.isVirtual }">{{ a.ip }}</span>
            <span class="cp-opt-tail">{{ a.iface }}{{ a.isVirtual ? ' · 虚拟' : '' }}</span>
          </el-option>
        </el-select>
        <el-button size="small" plain @click="copyHost">复制 IP</el-button>
        <span v-if="!hasLanAddr" class="cp-guide-warn">未检测到物理局域网地址（只找到虚拟网卡）</span>
      </div>
      <div v-if="form.allowLan" class="cp-guide-tip">
        若局域网设备连不上，请检查 Windows 防火墙是否放行本程序入站端口。
      </div>

      <div ref="portsRef" class="cp-guide-table">
        <div class="cp-guide-th">
          <span class="cp-col-port">端口</span>
          <span class="cp-col-use">用途 / 出口</span>
          <span class="cp-col-scope">可达范围与鉴权</span>
          <span class="cp-col-act">复制</span>
        </div>
        <div v-if="!endpoints.length" class="cp-guide-empty">
          还没有可用端口：请先在上方列表激活节点，或启用全局节点端口 / 分流端口。
        </div>
        <div v-for="ep in endpoints" :key="`${ep.kind}:${ep.id || ep.port}`" class="cp-guide-tr">
          <span class="cp-col-port">{{ ep.port }}</span>
          <span class="cp-col-use" :title="endpointPurpose(ep)">{{ endpointPurpose(ep) }}</span>
          <span class="cp-col-scope">
            <span class="cp-badge" :class="`is-${endpointBadge(ep, lanInfo).kind}`">
              {{ endpointBadge(ep, lanInfo).text }}
            </span>
          </span>
          <span class="cp-col-act">
            <el-button
              v-for="item in endpointCopyItems(ep, lanHost)"
              :key="item.key"
              size="small"
              link
              type="primary"
              :loading="copying === `${ep.kind}:${ep.id || ep.port}:${item.key}`"
              :disabled="!ep.running"
              @click="copyEndpoint(ep, item)"
            >
              {{ item.label }}
            </el-button>
          </span>
        </div>
      </div>
    </div>

    <div class="cp-net-form">
      <div class="cp-net-row">
        <span class="cp-net-label">允许局域网</span>
        <el-tooltip
          content="打开后节点监听 0.0.0.0，局域网内其它设备也能用；默认要求这些节点先配好本地端口鉴权（用户名 + 密码），否则会拒绝启动"
          placement="top"
          :show-after="400"
        >
          <el-switch v-model="form.allowLan" size="small" />
        </el-tooltip>
      </div>

      <div class="cp-net-row cp-net-subrow">
        <span class="cp-net-label">局域网免密</span>
        <el-tooltip
          content="打开后不再强制「局域网访问必须配账密」：没配鉴权的节点也能启动并对外服务。已配账密的节点仍然照旧校验。这是一次显式的安全降级"
          placement="top"
          :show-after="400"
        >
          <el-switch
            :model-value="form.allowLanAnonymous"
            :disabled="!form.allowLan"
            size="small"
            @change="onAnonymousChange"
          />
        </el-tooltip>
        <span class="cp-net-inline-hint">允许局域网免密访问（无需鉴权）</span>
      </div>

      <div class="cp-net-row cp-net-subrow">
        <span class="cp-net-label">本机免密</span>
        <el-tooltip
          content="开启后，来自 127.0.0.1 / ::1 的连接不再校验账密；局域网其它设备仍然要账密。Windows 系统代理只能填 host:port、填不了账号密码，所以配了账密的节点会让本机系统代理直接不可用 —— 这种场景就该打开它"
          placement="top"
          :show-after="400"
        >
          <el-switch v-model="form.lanAuthExemptLoopback" size="small" />
        </el-tooltip>
        <span class="cp-net-inline-hint">本机回环（127.0.0.1）免密</span>
      </div>
      <div v-if="showLoopbackHint" class="cp-net-row cp-net-hintrow">
        <span class="cp-net-label" />
        <span class="cp-net-hint is-warn">
          有节点已配账密：本机系统代理填不了账密，会连不上。建议打开「本机回环免密」
        </span>
      </div>

      <el-alert
        v-if="alert"
        :type="alert.kind === 'ok' ? 'success' : alert.kind === 'danger' ? 'error' : 'warning'"
        :closable="false"
        show-icon
        :title="alert.title"
        :description="alert.desc"
        class="cp-net-alert"
      />

      <!-- 三个监听口的统一诊断：谁没起来、为什么，一眼可见 -->
      <div class="cp-net-diag">
        <div class="cp-net-diag-title">监听状态</div>
        <div v-for="row in diagnostics" :key="row.key" class="cp-diag-row">
          <span class="cp-diag-dot" :class="`is-${row.kind}`" />
          <span class="cp-diag-label">{{ row.label }}</span>
          <span class="cp-diag-text" :class="`is-${row.kind}`">{{ row.text }}</span>
        </div>
      </div>

      <div class="cp-net-row">
        <span class="cp-net-label">起始端口</span>
        <el-input v-model="form.portStart" size="small" type="number" class="cp-net-num" />
      </div>

      <div class="cp-net-row">
        <span class="cp-net-label">空闲自动断开</span>
        <el-input v-model="form.idleTimeoutSec" size="small" type="number" class="cp-net-num">
          <template #append>秒</template>
        </el-input>
      </div>

      <!-- 全局节点端口：给「全局节点」单独开的一个固定口，与它是否被激活无关 -->
      <div class="cp-net-row">
        <span class="cp-net-label">全局节点端口</span>
        <el-input
          v-model="form.globalNodePort"
          size="small"
          type="number"
          class="cp-net-num"
          placeholder="0 = 关闭"
        />
        <el-tooltip
          content="设置全局节点后，不论该节点是否处于激活状态，从这个端口走都会走全局节点的流量（协议与节点端口一致：SOCKS5 + HTTP）。首次设置全局节点时会自动分配一个端口，之后换全局节点端口不变；填 0 = 关闭，空值/非法值按 0 处理"
          placement="top"
          :show-after="400"
        >
          <span class="cp-tip-icon">?</span>
        </el-tooltip>
      </div>
      <div class="cp-net-row cp-net-hintrow">
        <span class="cp-net-label" />
        <span class="cp-net-hint" :class="`is-${globalPortHint.kind}`">{{ globalPortHint.text }}</span>
      </div>

      <div class="cp-net-row">
        <el-button size="small" type="primary" plain :loading="saving" :disabled="!dirty" @click="save">
          保存
        </el-button>
        <el-tooltip content="保存后会重启节点让监听设置生效" placement="top" :show-after="400">
          <span class="cp-dim">?</span>
        </el-tooltip>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cp-net {
  height: 100%;
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-height: 0;
  padding: 8px 10px;
  overflow: auto;
}
/* ---- 当前路由总览（T2.4） ---- */
.cp-overview {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
.cp-ov-cell {
  flex: 1 1 150px;
  min-width: 140px;
  border: 1px solid var(--cp-border, rgb(255 255 255 / 8%));
  border-radius: 6px;
  padding: 5px 9px;
  background: rgb(255 255 255 / 2%);
  cursor: pointer;
  transition: border-color 0.15s;
}
.cp-ov-cell:hover {
  border-color: var(--cp-brand, rgb(255 255 255 / 24%));
}
.cp-ov-label {
  font-size: 11.5px;
  color: var(--cp-text-3);
}
.cp-ov-value {
  font-size: 12.5px;
  color: var(--cp-text-1, var(--cp-text-2));
  margin-top: 2px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* ---- 快捷直达栏 ---- */
.cp-quick {
  display: flex;
  gap: 6px;
  flex-wrap: wrap;
}
.cp-quick-btn {
  display: flex;
  align-items: baseline;
  gap: 6px;
  border: 1px solid var(--cp-border, rgb(255 255 255 / 8%));
  background: transparent;
  border-radius: 5px;
  padding: 3px 8px;
  cursor: pointer;
  color: var(--cp-text-2);
  font-size: 12px;
}
.cp-quick-btn:hover {
  border-color: var(--cp-brand, rgb(255 255 255 / 24%));
}
.cp-quick-label {
  color: var(--cp-text-2);
}
.cp-quick-text {
  color: var(--cp-text-3);
  font-size: 11.5px;
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-quick-text.is-ok {
  color: var(--cp-success);
}
.cp-quick-text.is-warn {
  color: var(--cp-danger);
}
/* ---- 「怎么连」指南（T2.3） ---- */
.cp-net-guide {
  display: flex;
  flex-direction: column;
  gap: 6px;
  border: 1px solid var(--cp-border, rgb(255 255 255 / 8%));
  border-radius: 6px;
  padding: 8px 10px;
  background: rgb(255 255 255 / 2%);
  max-width: 720px;
}
.cp-guide-title {
  font-size: 12.5px;
  color: var(--cp-text-1, var(--cp-text-2));
  font-weight: 500;
}
.cp-guide-lean {
  font-size: 12px;
  color: var(--cp-text-3);
  line-height: 1.6;
}
.cp-guide-addr {
  display: flex;
  align-items: center;
  gap: 8px;
}
.cp-guide-addr-label {
  flex: 0 0 60px;
  font-size: 12px;
  color: var(--cp-text-2);
}
.cp-guide-addr-pick {
  width: 320px;
}
.cp-guide-tip,
.cp-guide-warn {
  font-size: 11.5px;
  color: var(--cp-text-3);
}
.cp-guide-warn {
  color: var(--cp-danger);
}
.cp-opt-tail {
  float: right;
  color: var(--cp-text-3);
  font-size: 11.5px;
}
.cp-opt-tail.is-dim,
.is-dim {
  color: var(--cp-text-3);
}
.cp-guide-table {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin-top: 2px;
}
.cp-guide-th,
.cp-guide-tr {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 12px;
}
.cp-guide-th {
  color: var(--cp-text-3);
  border-bottom: 1px solid var(--cp-border, rgb(255 255 255 / 8%));
  padding-bottom: 3px;
}
.cp-guide-tr {
  padding: 3px 0;
  border-bottom: 1px dashed rgb(255 255 255 / 5%);
}
.cp-guide-empty {
  font-size: 12px;
  color: var(--cp-text-3);
  padding: 6px 0;
}
.cp-col-port {
  flex: 0 0 52px;
  font-variant-numeric: tabular-nums;
  color: var(--cp-text-1, var(--cp-text-2));
}
.cp-col-use {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--cp-text-2);
}
.cp-col-scope {
  flex: 0 0 150px;
}
.cp-col-act {
  flex: 0 0 150px;
  display: flex;
  gap: 2px;
  justify-content: flex-end;
}
.cp-badge {
  display: inline-block;
  padding: 0 6px;
  border-radius: 9px;
  font-size: 11.5px;
  line-height: 18px;
  border: 1px solid rgb(255 255 255 / 12%);
  color: var(--cp-text-3);
  max-width: 150px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-badge.is-ok {
  color: var(--cp-success);
  border-color: rgb(103 194 58 / 40%);
}
.cp-badge.is-warn {
  color: var(--cp-danger);
  border-color: rgb(245 108 108 / 45%);
}
.cp-badge.is-off {
  color: var(--cp-text-3);
  border-style: dashed;
}
.cp-net-form {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 320px;
  max-width: 520px;
}
.cp-net-row {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12.5px;
  color: var(--cp-text-2);
}
.cp-net-subrow {
  margin-top: -4px;
  padding-left: 0;
}
.cp-net-label {
  flex: 0 0 96px;
  color: var(--cp-text-2);
}
.cp-net-inline-hint {
  font-size: 12px;
  color: var(--cp-text-3);
}
.cp-net-num {
  width: 140px;
}
.cp-net-hintrow {
  margin-top: -2px;
}
.cp-net-hint {
  font-size: 12px;
  color: var(--cp-text-3);
}
.cp-net-hint.is-ok {
  color: var(--cp-success);
}
.cp-net-hint.is-warn {
  color: var(--cp-danger);
}
.cp-net-alert {
  margin: 0;
}
/* 【为什么要给 max-height + 滚动】节点名一多，告警正文会把整个设置区撑爆、
   把下面的端口/保存按钮挤出可视区 —— 主人报的"内容太长被截断"就是这个。
   这里让正文自己滚，标题与三行诊断始终可见。 */
.cp-net-alert :deep(.el-alert__content) {
  max-height: 150px;
  overflow-y: auto;
  padding-right: 4px;
}
.cp-net-alert :deep(.el-alert__description) {
  white-space: pre-wrap;
  word-break: break-word;
}
.cp-net-diag {
  border: 1px solid var(--cp-border, rgb(255 255 255 / 8%));
  border-radius: 6px;
  padding: 6px 8px;
  display: flex;
  flex-direction: column;
  gap: 4px;
  background: rgb(255 255 255 / 2%);
}
.cp-net-diag-title {
  font-size: 12px;
  color: var(--cp-text-3);
  margin-bottom: 2px;
}
.cp-diag-row {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  font-size: 12px;
}
.cp-diag-label {
  flex: 0 0 84px;
  color: var(--cp-text-2);
}
.cp-diag-text {
  min-width: 0;
  word-break: break-word;
  color: var(--cp-text-3);
}
.cp-diag-text.is-ok {
  color: var(--cp-success);
}
.cp-diag-text.is-warn {
  color: var(--cp-danger);
}
.cp-diag-dot {
  flex: 0 0 6px;
  width: 6px;
  height: 6px;
  margin-top: 5px;
  border-radius: 50%;
  background: var(--cp-text-3);
}
.cp-diag-dot.is-ok {
  background: var(--cp-success);
}
.cp-diag-dot.is-warn {
  background: var(--cp-danger);
}
.cp-diag-dot.is-info {
  background: var(--cp-warning, #e6a23c);
}
</style>
