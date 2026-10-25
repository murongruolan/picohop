<script setup>
/**
 * 网络设置：本机对外暴露代理的方式（本地监听 / 端口 / 空闲断开 / 全局节点端口）。
 *
 * 这几项原先埋在设置弹窗的「前置与网络」「运行」两页里 —— 按 docs/BOTTOM_PANEL.md
 * 第 6 步**迁到这里**（是搬家，不是复制：同一件事有两个入口，迟早改漏一处）。
 *
 * 保存走 SaveSettings，后端会整体重启节点让监听地址生效（见 app.SetSettings）；
 * 「全局节点端口」那一条不依赖节点激活状态，由后端的状态机单独维持
 * （见 internal/app/globalport.go）。
 * 文案规则：只放标签与值，解释一律进 tooltip。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { useStore } from '../../store'
import api, { notify } from '../../api'
import { GLOBAL_NODE_PORT_OFF, normalizeGlobalNodePort } from '../../netport'

const store = useStore()

const form = ref({ allowLan: false, portStart: 10810, idleTimeoutSec: 300, globalNodePort: GLOBAL_NODE_PORT_OFF })
const saving = ref(false)

// 「全局节点端口」当前的运行状态 / 为什么没在监听（后端算好，前端只显示）。
const gpStatus = ref(null)

function reset() {
  const s = store.settings || {}
  form.value = {
    allowLan: !!s.allowLan,
    portStart: s.portStart || 10810,
    idleTimeoutSec: s.idleTimeoutSec || 300,
    // 空/非法一律按 0（关闭）处理：0 在这里是有意义的值，不是"没设过"。
    globalNodePort: normalizeGlobalNodePort(s.globalNodePort),
  }
}
// 设置是异步加载的（store.init 在 onMounted 里 await），所以要等它到位再填一次
watch(() => store.settings, reset, { immediate: true, deep: false })
reset()

async function refreshGlobalPortStatus() {
  try {
    gpStatus.value = await api.getGlobalNodePortStatus()
  } catch {
    // 拿不到状态不影响设置本身：静默（下面按"未知"处理，不显示任何结论）
    gpStatus.value = null
  }
}
onMounted(refreshGlobalPortStatus)

/**
 * 「全局节点端口」那一行下面的说明。
 *
 * 【为什么把结论分成三档】用户填完端口、点保存之后真正会问的是
 * "现在到底通不通、没通是为什么" —— 那三档正好对应三种可行动的处境。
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

const dirty = computed(() => {
  const s = store.settings || {}
  return (
    form.value.allowLan !== !!s.allowLan ||
    Number(form.value.portStart) !== (s.portStart || 10810) ||
    Number(form.value.idleTimeoutSec) !== (s.idleTimeoutSec || 300) ||
    normalizeGlobalNodePort(form.value.globalNodePort) !== normalizeGlobalNodePort(s.globalNodePort)
  )
})

/**
 * 没配齐「本地端口鉴权」（用户名 + 密码）的节点名。
 *
 * 【为什么设置页要自己点名】审查 #22：打开「允许局域网」= 监听 0.0.0.0，
 * 此时没有凭据就等于给整条局域网开匿名开放代理，所以后端（proxy.NewServer）
 * 会**拒绝启动**这类节点。与其让用户一个个去点激活看报错，不如在这里
 * 提前把要改的节点列出来 —— 判据 listenAuth 由后端算好（config.Node.HasListenAuth），
 * 前端只负责显示，不重复实现规则。
 */
const noAuthNames = computed(() =>
  (store.nodes || []).filter((n) => !n.listenAuth).map((n) => n.name),
)

const lanAlert = computed(() => {
  if (!noAuthNames.value.length) {
    return {
      type: 'warning',
      title: '局域网内其它设备可以使用这台机器上网',
      desc: '全部节点都已配齐本地端口鉴权（用户名 + 密码），对方需要在代理设置里填上才能用。',
    }
  }
  return {
    type: 'error',
    title: '局域网内任何人都能匿名借这台机器上网',
    desc:
      `以下节点没有配齐本地端口鉴权（用户名和密码都要填），打开「允许局域网」后会被拒绝启动：` +
      `${noAuthNames.value.join('、')}。` +
      `请到「编辑节点 → 高级 → 本地端口鉴权」补上，或关掉这个开关。`,
  }
})

async function save() {
  saving.value = true
  try {
    const next = {
      ...store.settings,
      allowLan: form.value.allowLan,
      portStart: Number(form.value.portStart) || 10810,
      idleTimeoutSec: Number(form.value.idleTimeoutSec) || 300,
      // 保存前再收口一次：空/非法一律按 0（关闭），与读回来时的规则同一处。
      globalNodePort: normalizeGlobalNodePort(form.value.globalNodePort),
    }
    await api.saveSettings(next)
    store.settings = next
    notify('success', '网络设置已保存', '')
    // 状态机是异步对齐的（起监听要建链路），稍等一下再问它的结论。
    // 不这样做的话，刚点完保存就会看到上一轮的结论（例如"还没开始监听"）。
    setTimeout(refreshGlobalPortStatus, 400)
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
          content="打开后节点监听 0.0.0.0，局域网内其它设备也能用；这些节点必须先配好本地端口鉴权（用户名 + 密码），否则会拒绝启动"
          placement="top"
          :show-after="400"
        >
          <el-switch v-model="form.allowLan" size="small" />
        </el-tooltip>
      </div>

      <el-alert
        v-if="form.allowLan"
        :type="lanAlert.type"
        :closable="false"
        show-icon
        :title="lanAlert.title"
        :description="lanAlert.desc"
        class="cp-net-alert"
      />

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
  max-width: 460px;
}
.cp-net-row {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12.5px;
  color: var(--cp-text-2);
}
.cp-net-label {
  flex: 0 0 96px;
  color: var(--cp-text-2);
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
</style>
