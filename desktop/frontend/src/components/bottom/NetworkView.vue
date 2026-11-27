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
import api, { notify } from '../../api'
import { GLOBAL_NODE_PORT_OFF, normalizeGlobalNodePort } from '../../netport'
import {
  formFromSettings,
  isDirty,
  lanAlert as buildLanAlert,
  loopbackHintVisible,
  portDiagnostics as buildPortDiagnostics,
  settingsFromForm,
} from '../../lanview.mjs'

const store = useStore()

const form = ref(formFromSettings({}, normalizeGlobalNodePort))
const saving = ref(false)

// 三个监听口的运行状态（后端算好，前端只显示）。
const gpStatus = ref(null)
const rpStatus = ref(null)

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
  }),
)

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
onMounted(refreshPortStatuses)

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
    setTimeout(refreshPortStatuses, 400)
  } catch (e) {
    notify('error', '保存失败', String(e?.message || e), 0)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="cp-net">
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
  min-height: 0;
  padding: 8px 10px;
  overflow: auto;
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
