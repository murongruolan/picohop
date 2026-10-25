<script setup>
/**
 * 单个单元格的渲染。
 *
 * 单独抽出来，是为了让表格组件只管"摆位置"，而"每列显示成什么样"
 * 集中在这里 —— 否则一大串 v-if 会把表格模板淹没。
 */
import { computed } from 'vue'
import { Loading } from '@element-plus/icons-vue'
import {
  formatBytes,
  formatMs,
  formatSpeed,
  formatWhen,
  formatFullTime,
} from '../columns'
import { useStore } from '../store'
import api, { notify } from '../api'
// 「延迟」列显示的是哪一次测试的结果（真连接 or TCP）——这个判定与排序共用一份，
// 否则会出现「箭头说升序、屏幕上的数字却不是升序」。见 nodesort.js。
import { latestLatency } from '../nodesort'

const props = defineProps({
  row: { type: Object, required: true },
  col: { type: String, required: true },
})

const store = useStore()

/**
 * 这个节点正在被测试（且是对应这一列的那种测试）。
 *
 * 【判据为什么放在 store 里】它决定"单元格显示转圈还是显示数值"，而这件事的
 * 时序正是"多选测试要等全部测完才更新"那个缺陷所在（见 store.onTestDone）。
 * 放在 store 里以后，模板与测试用的是同一份判据，不会各写一遍再走偏。
 */
function testingFor(kind) {
  return store.isRowTesting(props.row.id, kind)
}

const stateClass = computed(() => {
  if (props.row.state === 'running') return 'is-run'
  if (props.row.state === 'error') return 'is-err'
  return 'is-idle'
})

const stateLabel = computed(() => {
  if (props.row.state === 'running') return '已激活'
  if (props.row.state === 'error') return '错误'
  return props.row.active ? '待启动' : '未激活'
})

/**
 * "上次成功值（已过期）"的提示语。
 *
 * 【为什么要专门说一句】测试失败时后端**不再**把旧数值写成 0（审查 #19），
 * 于是这个数字是"以前测出来的"而不是"这次测出来的"。不解释的话，用户会以为
 * 它是刚刚的结果 —— 那还不如显示空。所以变灰 + 悬停说明来源时间。
 */
function staleNote(what, at) {
  const when = at ? `（${formatWhen(at)}）` : ''
  return `最近一次${what}没有测出数值，这里是上次成功的结果${when}`
}

/**
 * 延迟列的悬停说明：把"最近一次延迟测试失败"的**原因**带出来。
 *
 * 【为什么要专门写这一个】速度列早就有原因了（见 speedFailureNote），延迟列却
 * 一直只有"失败"两个字 + 一句"最近一次延迟测试失败"。而实测取证里最常见的
 * 恰恰是延迟这一路失败、速度根本没机会测（TCP 通、真连接连不上 —— 那才是
 * "这个节点到底能不能用"的关键证据）。原因由后端分类好随 NodeView 带出来
 * （连接被拒绝 / 超时 / TLS 握手失败（节点对 HTTPS 不可用）/ 连接被中断…），
 * 悬停就能看到；row.latencyError 可能为空（后端没给原因），这时退回原来的通用提示。
 */
function latencyFailureNote(row, hasValue) {
  if (!row.latencyError) return staleNote('延迟测试', row.latencyAt)
  const reason = `最近一次延迟测试失败：${row.latencyError}`
  if (!hasValue || !row.latencyAt) return reason
  return `${reason}；上面的数字是上次成功测出的结果（${formatWhen(row.latencyAt)}）`
}

/**
 * 速度列的悬停说明：把"最近一次测速失败"的**原因**带出来。
 *
 * 【为什么要专门写这一个】后端失败时不再把旧值清零（审查 #19），所以这一格里
 * 显示的数字是"上次成功的结果"；而解释它来源的那句话以前只说"没有测出数值"，
 * 真正的原因（HTTP 403 / 超时 / 域名解析失败 / TLS 握手失败 / 连接被中断 /
 * 地址只返回了几十字节）只写在后端日志文件里 —— 用户只看到"失败"两个字，
 * 没有任何可行动的信息。403 尤其容易被误读：它恰恰说明链路是通的，只是
 * **这个测速地址**被对端拒绝了。
 *
 * hasValue 为真表示这一格显示的是上次成功的值，需要额外说明这个数字的来源时间
 * （与延迟列同一套三态语义）。row.speedError 可能为空（后端没给原因），这时
 * 退回原来那句通用提示。
 */
function speedFailureNote(row, hasValue) {
  if (!row.speedError) return staleNote('测速', row.speedAt)
  const reason = `最近一次测速失败：${row.speedError}`
  if (!hasValue || !row.speedAt) return reason
  return `${reason}；上面的数字是上次成功测出的结果（${formatWhen(row.speedAt)}）`
}

/**
 * 延迟分档着色。
 *
 * 【为什么分界线是 500ms、而且只有两档】使用者拿另一家客户端实测同一批节点做对照：
 * 那边 480ms 还是绿的，我们这里却是橙的。查了那家的实现（全仓库唯一一处着色逻辑）：
 *   <=0 → 红（失败/未测）、<=500 → 绿、>500 → 暖红
 * 也就是**没有中间档**，绿的上界是 500。我们原来是 300/800 三档，所以对不上。
 *
 * 我们对齐成两档；唯独"没测出/失败"我们显示灰色与 "—"（不染红），
 * 这一点保留（见下面延迟列的三态处理）：那是"没有结论"，不是"慢"。
 * 注意 .cp-lat-mid 仍然被"测试失败"那种状态用着，别一起删掉。
 */
function latencyClass(v) {
  if (!v || v <= 0) return 'cp-dim'
  return v <= 500 ? 'cp-lat-good' : 'cp-lat-bad'
}

async function copyPort() {
  try {
    await api.copyText(`127.0.0.1:${props.row.listenPort}`)
    notify('success', '已复制本地代理地址', `127.0.0.1:${props.row.listenPort}`)
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
}
</script>

<template>
  <!-- 状态 -->
  <template v-if="col === 'state'">
    <span class="cp-dot" :class="stateClass" />
    <span :class="{ 'cp-dim': row.state !== 'running' }">{{ stateLabel }}</span>
  </template>

  <!-- 类型 -->
  <template v-else-if="col === 'protocol'">
    <span class="cp-tag-row"><span class="cp-tag is-brand">{{ row.protocolLabel }}</span></span>
  </template>

  <!-- 别名：前面带状态点，这里也承担"测试中"的指示 -->
  <template v-else-if="col === 'name'">
    <span class="cp-name">
      <span class="cp-dot" :class="stateClass" />
      <span :title="row.name">{{ row.name }}</span>
      <!-- 全局节点标记：列表里只能有一个，红底白字（用户要求，和主流客户端一样） -->
      <span v-if="store.settings?.globalNodeId === row.id" class="cp-tag-global">全局</span>
      <el-icon v-if="testingFor('tcp') || testingFor('real')" class="cp-spin" style="margin-left: 6px">
        <Loading />
      </el-icon>
    </span>
  </template>

  <!-- 本地端口：点一下就复制地址 -->
  <template v-else-if="col === 'listenPort'">
    <!--
      订阅节点默认不占端口（一次导入可能上千个，不可能一人一个），这时显示
      「未分配」而不是会误导人的 0；点它就是"启用" —— 后端 App.Activate 会先分配
      一个空闲端口再启动（见那里的注释）。
    -->
    <el-tooltip
      v-if="row.portPending"
      content="这个订阅节点还没分配本地端口，点击启用"
      placement="top"
      :show-after="400"
    >
      <span class="cp-linklike cp-unassigned" @click.stop="store.enableSubscriptionNode(row)">
        未分配
      </span>
    </el-tooltip>
    <el-tooltip v-else content="点击复制 127.0.0.1:端口" placement="top" :show-after="500">
      <span class="cp-mono cp-num cp-linklike" @click.stop="copyPort()">
        {{ row.listenPort }}
      </span>
    </el-tooltip>
  </template>

  <template v-else-if="col === 'server'">
    <span class="cp-mono cp-ellipsis" :title="row.server">{{ row.server }}</span>
  </template>

  <template v-else-if="col === 'port'">
    <span class="cp-mono cp-num">{{ row.port }}</span>
  </template>

  <template v-else-if="col === 'transport'">
    <span class="cp-tag-row"><span class="cp-tag">{{ row.transport }}</span></span>
  </template>

  <!-- 延迟 -->
  <!-- 三态：没测过（—）/ 有效（正常着色）/ 上次成功值（变灰 + 悬停说明来源时间） -->
  <template v-else-if="col === 'latency'">
    <el-icon v-if="testingFor('tcp') || testingFor('real')" class="cp-spin"><Loading /></el-icon>
    <el-tooltip
      v-else-if="latestLatency(row)"
      :disabled="!row.latencyFailed"
      :content="latencyFailureNote(row, true)"
      placement="top"
      :show-after="300"
    >
      <span
        class="cp-num"
        :class="row.latencyFailed ? 'cp-stale' : latencyClass(latestLatency(row))"
      >
        {{ formatMs(latestLatency(row)) }}
      </span>
    </el-tooltip>
    <!--
      测过但没测出数值、且从来没成功过：是"失败"，不是"没测过"。
      原因（连接被拒绝 / 超时 / TLS 握手失败 / 连接被中断…）由后端分类好随
      NodeView 带出来，悬停可见；只有"失败"两个字的话，用户既不知道发生了什么，
      也不知道该改什么 —— 而这正是他判断"这个节点到底能不能用"的唯一线索。
    -->
    <el-tooltip
      v-else-if="row.latencyFailed"
      :content="latencyFailureNote(row, false)"
      placement="top"
      :show-after="300"
    >
      <span class="cp-lat-mid">失败</span>
    </el-tooltip>
    <span v-else class="cp-dim">—</span>
  </template>

  <template v-else-if="col === 'real'">
    <el-icon v-if="testingFor('real')" class="cp-spin"><Loading /></el-icon>
    <el-tooltip
      v-else-if="row.realMs"
      :disabled="!row.latencyFailed"
      :content="staleNote('延迟测试', row.latencyAt)"
      placement="top"
      :show-after="300"
    >
      <span class="cp-num" :class="row.latencyFailed ? 'cp-stale' : latencyClass(row.realMs)">
        {{ formatMs(row.realMs) }}
      </span>
    </el-tooltip>
    <span v-else class="cp-dim">—</span>
  </template>

  <template v-else-if="col === 'speed'">
    <el-icon v-if="testingFor('speed')" class="cp-spin"><Loading /></el-icon>
    <el-tooltip
      v-else-if="row.speedMbps"
      :disabled="!row.speedFailed"
      :content="speedFailureNote(row, true)"
      placement="top"
      :show-after="300"
    >
      <span class="cp-num" :class="row.speedFailed ? 'cp-stale' : 'cp-lat-good'">
        {{ formatSpeed(row.speedMbps) }}
      </span>
    </el-tooltip>
    <!--
      测过但没测出数值、且从来没成功过：是"失败"，不是"没测过"。
      原因（HTTP 403 / 超时 / 域名解析失败…）由后端随 NodeView 带出来，悬停可见；
      只有"失败"两个字的话，用户既不知道发生了什么，也不知道该改什么。
    -->
    <el-tooltip
      v-else-if="row.speedFailed"
      :content="speedFailureNote(row, false)"
      placement="top"
      :show-after="300"
    >
      <span class="cp-lat-mid">失败</span>
    </el-tooltip>
    <span v-else class="cp-dim">—</span>
  </template>

  <template v-else-if="col === 'exitIp'">
    <el-icon v-if="testingFor('exit')" class="cp-spin"><Loading /></el-icon>
    <span v-else-if="row.exitIp" class="cp-mono">{{ row.exitIp }}</span>
    <span v-else class="cp-dim">—</span>
  </template>

  <template v-else-if="col === 'today'">
    <el-tooltip
      v-if="row.todayTotal"
      :content="`上传 ${formatBytes(row.todayUp)} · 下载 ${formatBytes(row.todayDown)}`"
      placement="top"
      :show-after="300"
    >
      <span class="cp-num">{{ formatBytes(row.todayTotal) }}</span>
    </el-tooltip>
    <span v-else class="cp-dim">0 KB</span>
  </template>

  <template v-else-if="col === 'lastUsed'">
    <el-tooltip v-if="row.lastUsed" :content="formatFullTime(row.lastUsed)" placement="top" :show-after="300">
      <span class="cp-dim cp-num">{{ formatWhen(row.lastUsed) }}</span>
    </el-tooltip>
    <span v-else class="cp-dim">从未使用</span>
  </template>

  <template v-else-if="col === 'createdAt'">
    <span class="cp-dim cp-num">{{ formatFullTime(row.createdAt) }}</span>
  </template>

  <template v-else-if="col === 'remark'">
    <span v-if="row.remark" class="cp-ellipsis" :title="row.remark">{{ row.remark }}</span>
    <span v-else class="cp-dim">—</span>
  </template>

  <template v-else-if="col === 'front'">
    <span class="cp-ellipsis cp-dim" style="font-size: 12px" :title="row.frontLabel">
      {{ row.frontLabel }}
    </span>
  </template>

  <template v-else-if="col === 'tls'">
    <span v-if="row.tlsEnabled" class="cp-lat-good">TLS</span>
    <span v-else class="cp-dim">—</span>
  </template>

  <template v-else-if="col === 'activeConn'">
    <span class="cp-num" :class="{ 'cp-dim': !row.activeConn }">{{ row.activeConn || 0 }}</span>
  </template>

  <template v-else-if="col === 'totalConn'">
    <span class="cp-num cp-dim">{{ row.totalConn || 0 }}</span>
  </template>

  <template v-else>
    <span class="cp-dim">—</span>
  </template>
</template>

<style scoped>
/*
 * 标签单元格：与别名列的 .cp-name 同一套做法 —— 用 flex 让内容真正垂直居中。
 *
 * 【为什么不能只给标签写 vertical-align: middle】inline-block 默认按基线对齐，标签盒
 * 会沿行盒基线往下坠；实测（像素级量过）「类型」列的协议标签比同一行的别名文字低 8~9px，
 * 看着就像贴着行下边框。别名列之所以一直是对的，正是因为它有 .cp-name 这个 flex 容器。
 */
.cp-tag-row {
  display: flex;
  align-items: center;
  min-width: 0;
}
.cp-linklike {
  cursor: pointer;
  border-bottom: 1px dashed transparent;
}
.cp-linklike:hover {
  color: var(--cp-brand);
  border-bottom-color: var(--cp-brand);
}
/* 「未分配」：订阅节点还没启用时的状态 —— 既不是错误也不是空值。
   压暗 + 虚线下划线表示"可以点"，免得被当成真实的端口号。 */
.cp-unassigned {
  color: var(--cp-text-3);
  cursor: pointer;
  border-bottom: 1px dashed var(--cp-text-3);
}
.cp-unassigned:hover {
  color: var(--cp-brand);
  border-bottom-color: var(--cp-brand);
}
.cp-lat-good {
  color: var(--cp-success);
}
.cp-lat-mid {
  color: var(--cp-warning);
}
.cp-lat-bad {
  color: var(--cp-danger);
}
/* "上次成功值"：变灰表示它不是这次测出来的（悬停有来源时间），
   但底下留一条虚线下划线，免得被当成"没有数据"。 */
.cp-stale {
  color: var(--cp-text-3);
  border-bottom: 1px dashed var(--cp-text-3);
  cursor: help;
}
.cp-spin {
  animation: cp-rotate 1s linear infinite;
  color: var(--cp-brand);
}
@keyframes cp-rotate {
  to {
    transform: rotate(360deg);
  }
}
</style>
