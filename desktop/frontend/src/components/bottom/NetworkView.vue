<script setup>
/**
 * 网络设置：本机对外暴露代理的方式（本地监听 / 鉴权策略 / 端口 / 空闲断开 / 全局节点端口）。
 *
 * 这几项原先埋在设置弹窗的「前置与网络」「运行」两页里 —— 按 docs/BOTTOM_PANEL.md
 * 第 6 步**迁到这里**（是搬家，不是复制：同一件事有两个入口，迟早改漏一处）。
 *
 * 保存走 SaveSettings；只有节点监听设置改变才会重建节点监听（见 app.SetSettings）；
 * 「全局节点端口」「分流端口」不依赖节点激活状态，由后端的状态机单独维持
 * （见 internal/app/globalport.go / rulesport.go）。
 * 文案规则：只放标签与值，解释一律进 tooltip。
 *
 * 【T2.2 的两条判断都搬去了 lanview.mjs】"哪些节点会被拦、告警怎么说、
 * 哪个端口没起来、表单脏没脏"是纯函数，放在这里就只能靠肉眼，放在 .mjs 里
 * 才能被 `node --test` 那 314 条门禁真正覆盖。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { ArrowRight, Connection, Monitor, SetUp, Share, Star } from '@element-plus/icons-vue'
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

/**
 * 吸顶工具条上保留的两格状态（T2.9-B）。
 *
 * 「全局前置」「活跃端口」已从界面删掉 —— 顶栏一直显示节点数与全局前置地址，
 * 再放两张同内容的卡只是白占一屏高度。取值仍然走 `routeOverview`（纯函数，
 * 有单测钉着），组件只挑要渲染的两格，避免另写一套口径。
 */
const barCells = computed(() => (overview.value || []).filter((r) => r.key === 'mode' || r.key === 'global'))
const barIcons = { mode: Monitor, global: Star, front: Connection, rules: Share, more: SetUp }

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
    <!--
      ① 吸顶单行工具条（T2.9-B）
      主人明确"平时不会全屏用"，所以顶栏必须常在：左边是状态与直达（系统代理、
      全局节点、前置/分流/更多设置），右边钉死「保存」——滚到哪儿抬手都能点到。
      「全局前置」「活跃端口」两张卡已删：顶栏本来就常驻这两项，重复占高度。
    -->
    <div class="cp-net-bar">
      <div class="cp-bar-cells">
        <button
          v-for="row in barCells"
          :key="row.key"
          type="button"
          class="cp-bar-cell"
          :class="{ 'is-on': row.key === 'mode' && store.settings?.systemProxy }"
          :aria-pressed="row.key === 'mode' ? !!store.settings?.systemProxy : undefined"
          :title="row.hint"
          @click="onOverviewClick(row)"
        >
          <el-icon aria-hidden="true"><component :is="barIcons[row.key]" /></el-icon>
          <span class="cp-bar-label">{{ row.label }}</span>
          <span class="cp-bar-value">{{ row.value }}</span>
        </button>
        <button
          v-for="q in quickLinks"
          :key="q.key"
          type="button"
          class="cp-bar-link"
          :title="`${q.label} · ${q.text}`"
          @click="openSettingsTab(q.tab)"
        >
          <el-icon aria-hidden="true"><component :is="barIcons[q.key]" /></el-icon>
          <span class="cp-bar-link-label">{{ q.label }}</span>
          <span class="cp-bar-link-text" :class="`is-${q.kind || 'off'}`">{{ q.text }}</span>
          <el-icon class="cp-bar-arrow" aria-hidden="true"><ArrowRight /></el-icon>
        </button>
      </div>
      <div class="cp-bar-save">
        <span v-if="dirty" class="cp-dirty-badge">未保存</span>
        <el-tooltip content="保存后会重启节点让监听设置生效" placement="top" :show-after="400">
          <el-button
            size="small"
            type="primary"
            :class="{ 'is-dirty': dirty }"
            :loading="saving"
            :disabled="!dirty"
            @click="save"
          >
            保存
          </el-button>
        </el-tooltip>
      </div>
    </div>

    <!--
      ② 常规窗口就左右分栏（≥760px，不再等全屏）：左=开关/诊断/端口，右=怎么连。
      极窄窗口才折回单列。
    -->
    <div class="cp-net-body">
      <section class="cp-net-col is-controls">
        <!-- 三个开关一行紧凑排列（不再竖着堆三行占高度） -->
        <div class="cp-switch-grid">
          <div class="cp-switch-item">
            <div class="cp-switch-head">
              <span class="cp-switch-label">允许局域网</span>
              <el-tooltip
                content="打开后节点监听 0.0.0.0，局域网内其它设备也能用；默认要求这些节点先配好本地端口鉴权（用户名 + 密码），否则会拒绝启动"
                placement="top"
                :show-after="400"
              >
                <el-switch v-model="form.allowLan" size="small" />
              </el-tooltip>
            </div>
            <div class="cp-switch-note">其它设备也能连（监听 0.0.0.0）</div>
          </div>

          <div class="cp-switch-item">
            <div class="cp-switch-head">
              <span class="cp-switch-label">局域网免密</span>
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
            </div>
            <div class="cp-switch-note is-risk">{{ form.allowLan ? '局域网内无需鉴权（安全降级）' : '需先开启「允许局域网」' }}</div>
          </div>

          <div class="cp-switch-item">
            <div class="cp-switch-head">
              <span class="cp-switch-label">本机免密</span>
              <el-tooltip
                content="开启后，来自 127.0.0.1 / ::1 的连接不再校验账密；局域网其它设备仍然要账密。Windows 系统代理只能填 host:port、填不了账号密码，所以配了账密的节点会让本机系统代理直接不可用 —— 这种场景就该打开它"
                placement="top"
                :show-after="400"
              >
                <el-switch v-model="form.lanAuthExemptLoopback" size="small" />
              </el-tooltip>
            </div>
            <div class="cp-switch-note">回环（127.0.0.1）连接免校验</div>
          </div>
        </div>

        <div v-if="showLoopbackHint" class="cp-net-hint is-warn cp-loop-hint">
          有节点已配账密：本机系统代理填不了账密，会连不上。建议打开「本机回环免密」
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

        <!-- 三个数字框横向紧凑：一行放完，去掉原来的三行纵向大留白 -->
        <div class="cp-port-grid">
          <label class="cp-port-item">
            <span class="cp-port-label">起始端口</span>
            <el-input v-model="form.portStart" size="small" type="number" class="cp-port-num" />
          </label>
          <label class="cp-port-item">
            <span class="cp-port-label">空闲自动断开</span>
            <el-input v-model="form.idleTimeoutSec" size="small" type="number" class="cp-port-num">
              <template #append>秒</template>
            </el-input>
          </label>
          <label class="cp-port-item">
            <span class="cp-port-label">
              全局节点端口
              <el-tooltip
                content="设置全局节点后，不论该节点是否处于激活状态，从这个端口走都会走全局节点的流量（协议与节点端口一致：SOCKS5 + HTTP）。首次设置全局节点时会自动分配一个端口，之后换全局节点端口不变；填 0 = 关闭，空值/非法值按 0 处理"
                placement="top"
                :show-after="400"
              >
                <span class="cp-tip-icon">?</span>
              </el-tooltip>
            </span>
            <el-input
              v-model="form.globalNodePort"
              size="small"
              type="number"
              class="cp-port-num"
              placeholder="0 = 关闭"
            />
          </label>
        </div>
        <div class="cp-net-hint cp-port-hint" :class="`is-${globalPortHint.kind}`">{{ globalPortHint.text }}</div>
      </section>

      <!-- ③ 怎么连：一句话讲清架构 + 选中地址 + 端口路由表（右栏吃满宽度） -->
      <section v-if="lanInfo" class="cp-net-col is-guide">
        <div class="cp-net-guide">
          <div class="cp-guide-title">局域网怎么连</div>
          <div class="cp-guide-lean">
            本软件每个端口都是 SOCKS5 / HTTP 混合入口；局域网设备填哪个端口，流量就走对应的节点或分流规则。
          </div>

          <!-- 地址条与「复制 IP」同一行：不再各占一行吃掉高度 -->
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
          </div>
          <div class="cp-guide-tip">
            <span v-if="!hasLanAddr" class="cp-guide-warn">未检测到物理局域网地址（只找到虚拟网卡）。</span>
            <span v-if="form.allowLan">若局域网设备连不上，请检查 Windows 防火墙是否放行本程序入站端口。</span>
          </div>

          <!-- 端口路由表自己在卡片里滚：表再长也不会把整页顶下去 -->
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
      </section>
    </div>
  </div>
</template>

<style scoped>
/* 【为什么要 padding: 0】滚动容器就是 .cp-net 本身，吸顶工具条是它的直接孩子；
   任何 padding-top 都会在吸顶时漏出一条缝（内容从缝里穿过去）。内边距交给工具条与主体各自带。 */
.cp-net {
  height: 100%;
  display: flex;
  flex-direction: column;
  gap: 0;
  min-height: 0;
  padding: 0;
  overflow: auto;
}
/* ---- 吸顶单行工具条（T2.9-B） ---- */
/* 保存按钮钉在右侧，滚到哪儿都抬手可点。 */
.cp-net-bar {
  position: sticky;
  top: 0;
  z-index: 3;
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
  flex: 0 0 auto;
  padding: 6px 10px;
  background: var(--cp-panel-2);
  border-bottom: 1px solid var(--cp-border);
}
.cp-bar-cells {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 1 1 auto;
  min-width: 0;
  flex-wrap: wrap;
}
.cp-bar-cell,
.cp-bar-link {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  border: 1px solid var(--cp-border);
  background: var(--cp-panel);
  border-radius: var(--cp-radius-sm);
  min-height: 26px;
  padding: 0 7px;
  cursor: pointer;
  color: var(--cp-text-2);
  font: inherit;
  font-size: 11.5px;
  max-width: 260px;
  transition: background-color .15s, border-color .15s;
}
.cp-bar-cell:hover,
.cp-bar-link:hover {
  background: var(--cp-brand-soft);
  border-color: var(--cp-brand);
}
.cp-bar-cell:focus-visible,
.cp-bar-link:focus-visible {
  outline: 2px solid var(--cp-brand);
  outline-offset: 1px;
}
.cp-bar-cell.is-on {
  background: var(--cp-brand-soft);
  border-color: var(--cp-brand);
}
.cp-bar-cell .el-icon,
.cp-bar-link .el-icon {
  flex: 0 0 auto;
  font-size: 13px;
}
.cp-bar-link .cp-bar-arrow {
  font-size: 10px;
}
.cp-bar-label,
.cp-bar-link-label {
  color: var(--cp-text);
  font-weight: 600;
  flex: 0 0 auto;
}
.cp-bar-value,
.cp-bar-link-text {
  color: var(--cp-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-bar-cell.is-on .el-icon,
.cp-bar-link-text.is-ok {
  color: color-mix(in srgb, var(--cp-success), var(--cp-text) 35%);
}
.cp-bar-link-text.is-warn {
  color: color-mix(in srgb, var(--cp-danger), var(--cp-text) 25%);
}
@media (prefers-reduced-motion: reduce) {
  .cp-bar-cell,
  .cp-bar-link {
    transition: none;
  }
}
.cp-bar-save {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 0 0 auto;
  margin-left: auto;
}
/* 有未保存改动才亮：常态低调（disabled），脏态描边+角标，一眼知道"还没存" */
.cp-bar-save .el-button.is-dirty {
  box-shadow: 0 0 0 2px rgb(64 158 255 / 35%);
}
.cp-dirty-badge {
  font-size: 11px;
  line-height: 16px;
  padding: 0 6px;
  border-radius: 9px;
  color: var(--cp-warning, #e6a23c);
  border: 1px solid rgb(230 162 60 / 45%);
}

/* ---- 双栏主体（T2.9-B） ---- */
/* 常规桌面窗口（≥760px）就左右分栏，不再等全屏；更窄才折回单列。 */
.cp-net-body {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 10px;
  padding: 8px 10px 12px;
  align-items: start;
  min-height: 0;
}
@media (min-width: 760px) {
  .cp-net-body {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1.05fr);
  }
}
.cp-net-col {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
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
  min-width: 0;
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
  flex: 1 1 auto;
  min-width: 180px;
  max-width: 420px;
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
  /* 表自己滚：端口一多也不会把整页顶下去（表头随手一起滚，行数不多时无感） */
  overflow-y: auto;
  max-height: 46vh;
  min-height: 0;
}
.cp-guide-th,
.cp-guide-tr {
  flex: 0 0 auto;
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
/* ---- 三开关一行 / 三数字框一行（紧凑版式） ---- */
.cp-switch-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 6px 12px;
}
.cp-switch-item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.cp-switch-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.cp-switch-label {
  font-size: 12.5px;
  color: var(--cp-text-2);
}
.cp-switch-note {
  font-size: 11.5px;
  color: var(--cp-text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-switch-note.is-risk {
  color: var(--cp-warning, #e6a23c);
}
.cp-port-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 6px 12px;
}
.cp-port-item {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}
.cp-port-label {
  font-size: 12px;
  color: var(--cp-text-2);
}
.cp-port-num {
  width: 100%;
}
.cp-tip-icon {
  color: var(--cp-text-3);
  cursor: help;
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
.cp-loop-hint {
  color: var(--cp-warning, #e6a23c);
}
.cp-port-hint {
  margin-top: -4px;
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
