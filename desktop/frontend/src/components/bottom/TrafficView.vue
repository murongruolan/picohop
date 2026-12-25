<script setup>
/**
 * 流量统计：曲线（可切节点）+ 指标格 + 按节点排行。
 *
 * 曲线的画法参考了同类开源实现的做法：
 * Y 轴三档刻度、虚线网格、
 * 底部留出时间轴、**bezier 平滑**（直线段会让峰谷显得很硬）。
 * 我们用 SVG 画，并让画布尺寸跟着容器走（1:1 渲染）——
 * 用 preserveAspectRatio="none" 拉伸会把文字也拉变形。
 *
 * 文案规则（docs/BOTTOM_PANEL.md）：只放标签与值，不写说明句。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useStore } from '../../store'
import api from '../../api'
import { formatBytes } from '../../columns'

const store = useStore()

const RANGES = [
  { key: 60, label: '1 分钟' },
  { key: 600, label: '10 分钟' },
  { key: 3600, label: '1 小时' },
]
const range = ref(600)
const samples = ref([])
// 空串 = 全部节点（总量）。用户要求图能按节点切 —— 节点多的时候，
// 画成多条彩色曲线既不够颜色也不够看，用一个下拉选一条更清楚。
const pickNode = ref('')

// 正好选中一个节点时，节点下拉里多给一项「所选节点」；多选或不选时为空串，那一项就不显示。
const selectedOnlyId = computed(() => (store.selectedIds.length === 1 ? store.selectedIds[0] : ''))

// 范围越长、样本越多，就拉得越稀：为了看 1 小时的曲线每 2 秒搬 3600 个样本不值得。
const POLL_MS = { 60: 2000, 600: 3000, 3600: 10000 }
let timer = null

async function load() {
  if (document.hidden) return
  try {
    samples.value = (await api.getTrafficHistory(range.value, pickNode.value)) || []
  } catch {
    // 拉不到就保持上一帧，别把曲线清空闪一下
  }
}
function restart() {
  clearInterval(timer)
  load()
  timer = setInterval(load, POLL_MS[range.value] || 3000)
}
watch(range, restart)
watch(pickNode, load)
onMounted(restart)
onBeforeUnmount(() => clearInterval(timer))

// ------------------------------------------------------------------
// 画布尺寸：跟着容器走（1:1，文字不变形）
// ------------------------------------------------------------------
const boxEl = ref(null)
const box = ref({ w: 600, h: 150 })
let ro = null
onMounted(() => {
  ro = new ResizeObserver((entries) => {
    const r = entries[0].contentRect
    box.value = {
      w: Math.max(160, Math.round(r.width)),
      h: Math.max(80, Math.round(r.height)),
    }
  })
  if (boxEl.value) ro.observe(boxEl.value)
})
onBeforeUnmount(() => ro?.disconnect())

const PAD = { top: 8, right: 10, bottom: 18, left: 48 }

/** 轴上的短标签：1.7M / 820K / 0 */
function fmtAxis(v) {
  if (!v) return '0'
  if (v >= 1024 * 1024) return `${(v / 1024 / 1024).toFixed(1)}M`
  if (v >= 1024) return `${Math.round(v / 1024)}K`
  return `${Math.round(v)}B`
}

/** 把上限取整到好看的值（1/2/5 × 10^n），免得刻度是 1.37M 这种 */
function niceMax(v) {
  if (v <= 0) return 1
  const p = Math.pow(10, Math.floor(Math.log10(v)))
  const n = v / p
  const step = n <= 1 ? 1 : n <= 2 ? 2 : n <= 5 ? 5 : 10
  return step * p
}

/**
 * 时间标签：按**实际跨度**选格式，而不是按用户选的时长。
 *
 * 为什么：程序刚启动时只有几十秒数据，即便选了"10 分钟"，四个标签会全是同一个
 * hh:mm（自测截图里就是四个 07:08，等于没标）。跨度小于 2 分钟就用 mm:ss。
 */
function fmtClock(ms, spanMs) {
  const d = new Date(ms || 0)
  const p = (n) => String(n).padStart(2, '0')
  return spanMs < 120000
    ? `${p(d.getMinutes())}:${p(d.getSeconds())}`
    : `${p(d.getHours())}:${p(d.getMinutes())}`
}

const chart = computed(() => {
  const s = samples.value
  const { w, h } = box.value
  const iw = w - PAD.left - PAD.right
  const ih = h - PAD.top - PAD.bottom
  if (s.length < 2 || iw <= 20 || ih <= 20) return null

  let raw = 1
  for (const x of s) raw = Math.max(raw, x.up || 0, x.down || 0)
  const max = niceMax(raw)

  const px = (i) => PAD.left + (i / (s.length - 1)) * iw
  const py = (v) => PAD.top + ih - ((v || 0) / max) * ih

  // Catmull-Rom → 三次贝塞尔：把折线的硬角抹平（主流客户端也是这么做的）
  const smooth = (k) => {
    const pts = s.map((x, i) => [px(i), py(x[k])])
    if (pts.length < 2) return ''
    let d = `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`
    for (let i = 0; i < pts.length - 1; i++) {
      const p0 = pts[i - 1] || pts[i]
      const p1 = pts[i]
      const p2 = pts[i + 1]
      const p3 = pts[i + 2] || p2
      const c1x = p1[0] + (p2[0] - p0[0]) / 6
      const c1y = p1[1] + (p2[1] - p0[1]) / 6
      const c2x = p2[0] - (p3[0] - p1[0]) / 6
      const c2y = p2[1] - (p3[1] - p1[1]) / 6
      d +=
        ` C${c1x.toFixed(1)},${c1y.toFixed(1)}` +
        ` ${c2x.toFixed(1)},${c2y.toFixed(1)} ${p2[0].toFixed(1)},${p2[1].toFixed(1)}`
    }
    return d
  }
  const baseline = PAD.top + ih
  const area = (k) =>
    `${smooth(k)} L${(PAD.left + iw).toFixed(1)},${baseline.toFixed(1)} L${PAD.left},${baseline.toFixed(1)} Z`

  const ticks = [0, 0.5, 1].map((f) => ({ y: py(max * f), label: fmtAxis(max * f) }))

  const t0 = s[0].at || 0
  const t1 = s[s.length - 1].at || 0
  const span = Math.max(0, t1 - t0)
  const xLabels = [0, 1 / 3, 2 / 3, 1].map((f) => ({
    x: PAD.left + f * iw,
    label: fmtClock(t0 + span * f, span),
    anchor: f === 0 ? 'start' : f === 1 ? 'end' : 'middle',
  }))

  // 悬浮时要用：每个采样点的像素坐标与数值
  const points = s.map((x, i) => ({
    x: px(i),
    yUp: py(x.up || 0),
    yDown: py(x.down || 0),
    up: x.up || 0,
    down: x.down || 0,
    at: x.at || 0,
  }))

  return {
    w,
    h,
    max,
    x0: PAD.left,
    iw,
    points,
    upLine: smooth('up'),
    downLine: smooth('down'),
    upArea: area('up'),
    downArea: area('down'),
    ticks,
    xLabels,
  }
})

// ---- 鼠标悬浮：竖线 + 圆点 + 数值块（主流客户端的浮层数值是同一套做法）----
const hover = ref(-1)
const hoverAt = ref({ x: 0, y: 0 })

function onChartMove(e) {
  const c = chart.value
  if (!c || !c.points.length) return
  const rect = e.currentTarget.getBoundingClientRect()
  const mx = e.clientX - rect.left
  // 找最近的采样点（点数可能上千，按 x 距离线性扫一遍够快）
  let best = 0
  let bestD = Infinity
  for (let i = 0; i < c.points.length; i++) {
    const d = Math.abs(c.points[i].x - mx)
    if (d < bestD) {
      bestD = d
      best = i
    }
  }
  hover.value = best
  // 数值块贴着光标上方，靠近右边缘时往左收，别被裁掉
  const p = c.points[best]
  const boxW = 132
  let left = p.x + 12
  if (left + boxW > c.w) left = p.x - boxW - 12
  if (left < 2) left = 2
  hoverAt.value = { x: left, y: 6 }
}

function onChartLeave() {
  hover.value = -1
}

const hoverPoint = computed(() => {
  const c = chart.value
  if (!c || hover.value < 0 || hover.value >= c.points.length) return null
  return c.points[hover.value]
})

const rateText = (v) => `${formatBytes(v || 0)}/s`

const tiles = computed(() => {
  const s = store.summary || {}
  return [
    { k: '上传速度', v: rateText(s.upRate), cls: 'up' },
    { k: '下载速度', v: rateText(s.downRate), cls: 'down' },
    { k: '活跃连接', v: String(s.activeConn || 0) },
    { k: '今日上传', v: formatBytes(s.todayUp || 0) },
    { k: '今日下载', v: formatBytes(s.todayDown || 0) },
    { k: '内存占用', v: `${s.memMB || 0} MB` },
  ]
})

// 按节点流量排行：用今日总量（后端每秒累加，跨重启保留），取前 5 名。
const ranking = computed(() => {
  const rows = (store.nodes || [])
    .map((n) => ({
      id: n.id,
      name: n.name || '—',
      total: (n.todayUp || 0) + (n.todayDown || 0),
    }))
    .filter((r) => r.total > 0)
    .sort((a, b) => b.total - a.total)
  // 分母用"今日所有节点流量之和"：于是每条的百分比 = 它占了今天多少，三条加起来正好 100%
  //（原来是取排行榜第一名的量做分母，只表示"跟头名比有几成"，容易被当成配额或占比）。
  // 仍然只列前 5 名 —— 这是一份"今日排行"，前 5 之外的点在侧栏里也排不到前面。
  const sum = rows.reduce((s, r) => s + r.total, 0)
  return { rows: rows.slice(0, 5), max: Math.max(1, sum), sum }
})
</script>

<template>
  <div class="cp-traffic">
    <div class="cp-traffic-main">
      <div class="cp-traffic-head">
        <span class="cp-legend"><i class="up" />上传<b class="cp-num">{{ rateText(store.summary?.upRate) }}</b></span>
        <span class="cp-legend"><i class="down" />下载<b class="cp-num">{{ rateText(store.summary?.downRate) }}</b></span>

        <!-- 顺序按用户要求：网速（纵轴上限）→ 节点下拉 → 时间范围 -->
        <span class="cp-traffic-max cp-num" title="曲线纵轴的上限：所选时间范围内单秒采样的峰值向上取整到刻度值，不是实时速率。">{{ chart ? 'MAX: ' + formatBytes(chart.max) + '/s' : '' }}</span>

        <el-select v-model="pickNode" size="small" class="cp-node-select" placeholder="全部节点">
          <el-option label="全部节点" value="" />
          <!--
            只在"正好选中一个节点"时出现（多选或不选都不给）：这时用户十有八九就是想单看
            这个节点的曲线。值直接取那个节点的 id，走的是和其它选项完全一样的数据路径，
            下面不需要再判断一次"当前选的是谁"。
          -->
          <el-option v-if="selectedOnlyId" label="所选节点" :value="selectedOnlyId" />
          <el-option v-for="n in store.nodes" :key="n.id" :label="n.name" :value="n.id" />
        </el-select>

        <div class="cp-ranges">
          <button
            v-for="r in RANGES"
            :key="r.key"
            class="cp-range"
            :class="{ 'is-active': range === r.key }"
            @click="range = r.key"
          >
            {{ r.label }}
          </button>
        </div>
      </div>

      <div ref="boxEl" class="cp-chart" @mousemove="onChartMove" @mouseleave="onChartLeave">
        <svg v-if="chart" :width="chart.w" :height="chart.h" :viewBox="`0 0 ${chart.w} ${chart.h}`">
          <defs>
            <linearGradient id="cpTrafficUp" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stop-color="var(--cp-up)" stop-opacity="0.28" />
              <stop offset="100%" stop-color="var(--cp-up)" stop-opacity="0.02" />
            </linearGradient>
            <linearGradient id="cpTrafficDown" x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stop-color="var(--cp-down)" stop-opacity="0.28" />
              <stop offset="100%" stop-color="var(--cp-down)" stop-opacity="0.02" />
            </linearGradient>
          </defs>

          <!-- 网格 + Y 轴刻度 -->
          <g class="cp-grid">
            <line
              v-for="(tk, i) in chart.ticks"
              :key="i"
              :x1="PAD.left"
              :x2="chart.w - PAD.right"
              :y1="tk.y"
              :y2="tk.y"
            />
          </g>
          <g class="cp-axis-y">
            <text v-for="(tk, i) in chart.ticks" :key="i" :x="PAD.left - 8" :y="tk.y + 3.5">
              {{ tk.label }}
            </text>
          </g>

          <path :d="chart.downArea" fill="url(#cpTrafficDown)" stroke="none" />
          <path :d="chart.upArea" fill="url(#cpTrafficUp)" stroke="none" />
          <path :d="chart.downLine" class="cp-line down" />
          <path :d="chart.upLine" class="cp-line up" />

          <!-- 悬浮：竖线 + 两条曲线上的圆点 -->
          <g v-if="hoverPoint" class="cp-hover">
            <line
              :x1="hoverPoint.x"
              :x2="hoverPoint.x"
              :y1="PAD.top"
              :y2="chart.h - PAD.bottom"
            />
            <circle :cx="hoverPoint.x" :cy="hoverPoint.yDown" r="3" class="dot down" />
            <circle :cx="hoverPoint.x" :cy="hoverPoint.yUp" r="3" class="dot up" />
          </g>

          <!-- X 轴时间 -->
          <g class="cp-axis-x">
            <text
              v-for="(l, i) in chart.xLabels"
              :key="i"
              :x="l.x"
              :y="chart.h - 5"
              :text-anchor="l.anchor"
            >
              {{ l.label }}
            </text>
          </g>
        </svg>
        <div v-else class="cp-chart-empty">—</div>

        <!-- 悬浮数值块：用 HTML 画（文字更清晰，也不用管 SVG 缩放） -->
        <div
          v-if="hoverPoint"
          class="cp-hover-box"
          :style="{ left: hoverAt.x + 'px', top: hoverAt.y + 'px' }"
        >
          <div class="cp-hover-time">{{ fmtClock(hoverPoint.at, 0) }}</div>
          <div class="cp-hover-row"><span class="cp-up">↑</span>{{ rateText(hoverPoint.up) }}</div>
          <div class="cp-hover-row"><span class="cp-down">↓</span>{{ rateText(hoverPoint.down) }}</div>
        </div>
      </div>
    </div>

    <div class="cp-traffic-side">
      <div class="cp-tiles">
        <div v-for="t in tiles" :key="t.k" class="cp-tile">
          <span class="cp-tile-k">{{ t.k }}</span>
          <span class="cp-tile-v cp-num" :class="t.cls">{{ t.v }}</span>
        </div>
      </div>

      <div class="cp-rank">
        <div v-for="r in ranking.rows" :key="r.id" class="cp-rank-row">
          <span class="cp-rank-name">{{ r.name }}</span>
          <span class="cp-rank-bar" :title="'今日占比 ' + ((r.total / ranking.max) * 100).toFixed(1) + '%（今日全部节点合计 ' + formatBytes(ranking.sum) + '）'"><i :style="{ width: (r.total / ranking.max) * 100 + '%' }" /></span>
          <span class="cp-rank-num cp-num">{{ formatBytes(r.total) }}</span>
        </div>
        <div v-if="!ranking.rows.length" class="cp-rank-empty">—</div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.cp-traffic {
  height: 100%;
  display: flex;
  min-height: 0;
}

.cp-traffic-main {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  padding: 8px 10px;
  gap: 6px;
}

.cp-traffic-head {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 12px;
  font-size: 12px;
  color: var(--cp-text-2);
}
.cp-legend {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}
.cp-legend i {
  width: 8px;
  height: 8px;
  border-radius: 2px;
}
.cp-legend i.up {
  background: var(--cp-up);
}
.cp-legend i.down {
  background: var(--cp-down);
}
.cp-legend b {
  font-weight: 600;
  color: var(--cp-text);
}
/* 网速往左挪，给右侧的"节点下拉 + 时间范围"腾位置 */
.cp-traffic-max {
  margin-left: auto;
  color: var(--cp-text-3);
}
.cp-node-select {
  width: 132px;
}

.cp-ranges {
  display: flex;
  gap: 2px;
}
.cp-range {
  height: 22px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--cp-radius-sm);
  background: transparent;
  color: var(--cp-text-2);
  font-size: 12px;
  cursor: default;
}
.cp-range:hover {
  background: var(--cp-brand-soft);
  color: var(--cp-brand);
}
.cp-range.is-active {
  background: var(--cp-brand-soft);
  color: var(--cp-brand);
  font-weight: 600;
}

.cp-chart {
  position: relative;
  flex: 1 1 auto;
  min-height: 0;
  border: 1px solid var(--cp-border);
  border-radius: var(--cp-radius-sm);
  background: var(--cp-bg);
  overflow: hidden;
}
.cp-chart svg {
  display: block;
}
/* 网格要看得清（用户："背景的线条不是很清楚"）：原来的 --cp-border 在亮色下
   几乎和底色一样淡，改成用文字色 + 透明度，两种主题下都够清楚 */
.cp-grid line {
  stroke: var(--cp-text-3);
  stroke-opacity: 0.45;
  stroke-width: 1;
  stroke-dasharray: 4 4;
}
/* 0 那条基线画实线，给曲线一个明确的落脚点 */
.cp-grid line:last-child {
  stroke-opacity: 0.7;
  stroke-dasharray: none;
}
.cp-axis-y text {
  fill: var(--cp-text-3);
  font-size: 10.5px;
  text-anchor: end;
}
.cp-axis-x text {
  fill: var(--cp-text-3);
  font-size: 10.5px;
}
.cp-line {
  fill: none;
  stroke-width: 1.8;
  stroke-linejoin: round;
  stroke-linecap: round;
}
.cp-line.up {
  stroke: var(--cp-up);
}
.cp-line.down {
  stroke: var(--cp-down);
}
/* ---- 悬浮 ---- */
.cp-hover line {
  stroke: var(--cp-text-3);
  stroke-opacity: 0.8;
  stroke-width: 1;
  stroke-dasharray: 3 3;
}
.cp-hover .dot {
  stroke: var(--cp-panel);
  stroke-width: 1.5;
}
.cp-hover .dot.up {
  fill: var(--cp-up);
}
.cp-hover .dot.down {
  fill: var(--cp-down);
}
.cp-hover-box {
  position: absolute;
  min-width: 118px;
  padding: 5px 8px;
  border: 1px solid var(--cp-border);
  border-radius: var(--cp-radius-sm);
  background: var(--cp-panel);
  box-shadow: var(--cp-shadow);
  font-size: 11.5px;
  line-height: 1.6;
  color: var(--cp-text);
  pointer-events: none;
  z-index: 2;
}
.cp-hover-time {
  color: var(--cp-text-3);
}
.cp-hover-row {
  display: flex;
  align-items: center;
  gap: 4px;
}

.cp-chart-empty {
  height: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--cp-text-3);
}

.cp-traffic-side {
  flex: 0 0 33%;
  min-width: 260px;
  max-width: 420px;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 10px 8px 0;
  overflow: auto;
}

.cp-tiles {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 6px;
}
.cp-tile {
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 4px 8px;
  border: 1px solid var(--cp-border);
  border-radius: var(--cp-radius-sm);
  background: var(--cp-bg);
}
.cp-tile-k {
  font-size: 11.5px;
  color: var(--cp-text-3);
}
.cp-tile-v {
  font-size: 14px;
  font-weight: 600;
  color: var(--cp-text);
}
.cp-tile-v.up {
  color: var(--cp-up);
}
.cp-tile-v.down {
  color: var(--cp-down);
}

.cp-rank {
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.cp-rank-row {
  display: flex;
  align-items: center;
  gap: 8px;
  height: 18px;
  font-size: 12px;
  color: var(--cp-text-2);
}
.cp-rank-name {
  flex: 0 0 88px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-rank-bar {
  flex: 1 1 auto;
  height: 6px;
  border-radius: 3px;
  background: var(--cp-brand-soft);
  overflow: hidden;
}
.cp-rank-bar i {
  display: block;
  height: 100%;
  background: var(--cp-brand);
}
.cp-rank-num {
  flex: 0 0 auto;
  color: var(--cp-text);
}
.cp-rank-empty {
  color: var(--cp-text-3);
  font-size: 12px;
}
</style>
