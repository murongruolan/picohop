<script setup>
/**
 * 连接：活动 / 已关闭，过滤、关闭全部、连接表。
 *
 * 数据来自我们自己的 handler（连接生命周期事件），不是 sing-box 的 内核自带的 RESTful API ——
 * 原因见 internal/proxy/connlog.go 的注释：我们的 sing-box 绕过了路由器，
 * 它的连接列表里永远不会有东西。
 *
 * 文案规则（docs/BOTTOM_PANEL.md）：只放标签与值，不写说明句。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import api, { notify } from '../../api'
import { formatBytes, MAX_COL_WIDTH } from '../../columns'
import { headerMinWidth } from '../../columnfit'
import {
  CONNECTION_COLUMNS, CONNECTION_WIDTHS_KEY, connectionColumnWidths, loadConnectionWidths,
} from '../../connectioncolumns'
import ColumnResizeHandle from '../ColumnResizeHandle.vue'

const tab = ref('active') // active / closed
const filter = ref('')
const rows = ref([])
const busy = ref(false)
const body = ref(null)
const bodyWidth = ref(0)
const pinned = ref(loadConnectionWidths(localStorage))
const widths = computed(() => connectionColumnWidths(bodyWidth.value, pinned.value))
const tableWidth = computed(() => Object.values(widths.value).reduce((sum, width) => sum + width, 0))
let resizeObserver

function resizeColumn(key, width) {
  pinned.value = { ...pinned.value, [key]: width }
  try {
    localStorage.setItem(CONNECTION_WIDTHS_KEY, JSON.stringify(pinned.value))
  } catch {
    // The current view still honors widths when storage is disabled.
  }
}

async function load() {
  if (document.hidden) return
  try {
    rows.value = (await api.getConnections()) || []
  } catch {
    /* 拉不到保持上一帧 */
  }
}

// 只在视图可见时轮询；连接变化很快，1 秒足够
let timer = null
function restart() {
  clearInterval(timer)
  load()
  timer = setInterval(load, 1000)
}
onMounted(() => {
  restart()
  const el = body.value
  const measure = () => { bodyWidth.value = el.clientWidth }
  resizeObserver = new ResizeObserver(measure)
  resizeObserver.observe(el)
  measure()
})
onBeforeUnmount(() => {
  clearInterval(timer)
  resizeObserver?.disconnect()
})

const activeCount = computed(() => rows.value.filter((r) => r.state === 'active').length)
const closedCount = computed(() => rows.value.filter((r) => r.state === 'closed').length)

const shown = computed(() => {
  const q = filter.value.trim().toLowerCase()
  return rows.value
    .filter((r) => r.state === tab.value)
    .filter((r) => {
      if (!q) return true
      return (
        (r.target || '').toLowerCase().includes(q) ||
        (r.node || '').toLowerCase().includes(q) ||
        (r.protocol || '').toLowerCase().includes(q) ||
        String(r.srcPort || '').includes(q)
      )
    })
    .sort((a, b) => b.startAt - a.startAt)
})

function fmtDuration(ms) {
  if (!ms || ms < 0) return '—'
  const s = Math.floor(ms / 1000)
  if (s < 60) return `${(ms / 1000).toFixed(1)}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m${String(s % 60).padStart(2, '0')}s`
  return `${Math.floor(m / 60)}h${String(m % 60).padStart(2, '0')}m`
}

function displayValue(row, key) {
  if (key === 'duration') return fmtDuration(row.duration)
  if (key === 'up' || key === 'down') return formatBytes(row[key] || 0)
  return row[key] || '—'
}

async function closeAll() {
  busy.value = true
  try {
    const n = await api.closeAllConnections()
    notify('success', '连接', `已关闭 ${n} 条`)
    await load()
  } catch (e) {
    notify('error', '关闭连接失败', String(e?.message || e), 0)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="cp-conn">
    <div class="cp-conn-bar">
      <div class="cp-conn-tabs">
        <button class="cp-conn-tab" :class="{ 'is-active': tab === 'active' }" @click="tab = 'active'">
          活跃 <b>{{ activeCount }}</b>
        </button>
        <button class="cp-conn-tab" :class="{ 'is-active': tab === 'closed' }" @click="tab = 'closed'">
          已关闭 <b>{{ closedCount }}</b>
        </button>
      </div>
      <el-input v-model="filter" size="small" class="cp-conn-filter" placeholder="过滤" clearable />
      <el-button size="small" :loading="busy" :disabled="!activeCount" @click="closeAll">关闭全部</el-button>
    </div>

    <div ref="body" class="cp-conn-body" data-column-resize-table>
      <table class="cp-conn-table" :style="{ width: `${tableWidth}px` }" aria-label="连接列表">
        <colgroup>
          <col v-for="c in CONNECTION_COLUMNS" :key="c.key" :style="{ width: `${widths[c.key]}px` }" />
        </colgroup>
        <thead class="cp-conn-head">
          <tr>
            <th v-for="c in CONNECTION_COLUMNS" :key="c.key" scope="col" :class="{ 'cp-c-num': c.numeric }">
              {{ c.label }}
              <ColumnResizeHandle
                :label="c.label"
                :width="widths[c.key]"
                :min="headerMinWidth(c)"
                :max="MAX_COL_WIDTH"
                @resize="resizeColumn(c.key, $event)"
              />
            </th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="!shown.length"><td class="cp-conn-empty" :colspan="CONNECTION_COLUMNS.length">—</td></tr>
          <tr v-for="r in shown" :key="r.id" class="cp-conn-row">
            <td v-for="c in CONNECTION_COLUMNS" :key="c.key" :class="{ 'cp-c-num cp-num': c.numeric }"
              :title="displayValue(r, c.key)">{{ displayValue(r, c.key) }}</td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>
</template>

<style scoped>
.cp-conn {
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 0;
  padding: 8px 10px;
  gap: 6px;
}

.cp-conn-bar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 10px;
}
.cp-conn-tabs {
  display: flex;
  gap: 2px;
}
.cp-conn-tab {
  height: 24px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--cp-radius-sm);
  background: transparent;
  color: var(--cp-text-2);
  font-size: 12.5px;
  cursor: default;
}
.cp-conn-tab:hover {
  background: var(--cp-brand-soft);
  color: var(--cp-brand);
}
.cp-conn-tab.is-active {
  background: var(--cp-brand-soft);
  color: var(--cp-brand);
  font-weight: 600;
}
.cp-conn-filter {
  flex: 0 1 220px;
  min-width: 120px;
}

.cp-conn-table {
  table-layout: fixed;
  border-spacing: 0;
  font-size: 12px;
}
.cp-conn-head {
  position: sticky;
  top: 0;
  z-index: 2;
  background: var(--cp-panel);
  color: var(--cp-text-3);
}
.cp-conn-table :is(th, td) {
  padding: 0 12px 0 4px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.cp-conn-head th {
  position: relative;
  height: 24px;
  text-align: left;
  font-weight: 500;
  border-bottom: 1px solid var(--cp-border);
  border-right: 1px solid var(--cp-border);
}
.cp-conn-body {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  scrollbar-gutter: stable;
}
.cp-conn-row {
  height: 22px;
  color: var(--cp-text-2);
}
.cp-conn-row:hover {
  background: var(--cp-brand-soft);
}
.cp-conn-empty {
  color: var(--cp-text-3);
  font-size: 12px;
  padding-top: 4px;
}

.cp-conn-table .cp-c-num {
  text-align: right;
}
</style>
