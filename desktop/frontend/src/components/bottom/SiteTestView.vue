<script setup>
/**
 * 网站测试：左侧网站卡片（单个/全部/自定义），右侧「我的 IP 信息」。
 *
 * 数据来源：
 *   - 站点测试走各节点的本地监听端口（和浏览器走的是同一条路），
 *     后端返回的是"站点 × 节点"的结果 —— 所以列表与矩阵是同一份数据的两种展示；
 *   - IP 信息查的是**本机直连 IP**（后端显式绕过代理），不是节点出口 IP。
 *
 * 文案规则（docs/BOTTOM_PANEL.md）：只放标签与值，不写说明句。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Refresh } from '@element-plus/icons-vue'
import { useStore } from '../../store'
import { useUi } from '../../ui'
import api, { notify } from '../../api'
import { pollIntervalMs, shouldPollIPInfo, skeletonRowIds, IPINFO_SKELETON_ROWS } from '../../ipinfo.js'

const store = useStore()
const ui = useUi()

/** 直达设置页「测试」：测速/超时/并发这些参数都长在那里。 */
function openTestSettings() {
  ui.settingsInitialTab = 'test'
  ui.settingsDialog = true
}

const DEFAULT_SITES = [
  { name: 'Apple', url: 'https://www.apple.com' },
  { name: 'GitHub', url: 'https://www.github.com' },
  { name: 'Google', url: 'https://www.google.com' },
  { name: 'YouTube', url: 'https://www.youtube.com' },
]

const LS_SITES = 'cp_site_test_sites'
const LS_MATRIX = 'cp_site_test_matrix'

function loadSites() {
  try {
    const raw = localStorage.getItem(LS_SITES)
    if (raw) {
      const arr = JSON.parse(raw)
      if (Array.isArray(arr) && arr.length) return arr
    }
  } catch {
    /* 坏数据就当没存过 */
  }
  return DEFAULT_SITES.slice()
}

const sites = ref(loadSites())
const results = ref([])
const testing = ref(false)
const matrix = ref(localStorage.getItem(LS_MATRIX) === '1')
const addName = ref('')
const addURL = ref('')

const running = computed(() => (store.nodes || []).filter((n) => n.state === 'running'))
const pickNode = ref('')
watch(
  running,
  (list) => {
    if (!pickNode.value && list.length) pickNode.value = list[0].id
  },
  { immediate: true },
)

async function run(nodeIDs) {
  if (testing.value) return
  testing.value = true
  try {
    const ids = nodeIDs || (matrix.value ? running.value.map((n) => n.id) : [pickNode.value].filter(Boolean))
    if (!ids.length) {
      notify('warning', '网站测试', '没有正在运行的节点')
      return
    }
    results.value = (await api.testSites(sites.value.map((s) => s.url), ids)) || []
  } catch (e) {
    notify('error', '网站测试失败', String(e?.message || e), 0)
  } finally {
    testing.value = false
  }
}

// 某个站点在某个节点上的结果
// 开关由 el-switch 自己改 v-model，这里只负责持久化与清掉旧结果。
// （曾经在 @change 里再翻转一次，与 v-model 抵消 —— 开关看着会弹回去。）
watch(matrix, (v) => {
  localStorage.setItem(LS_MATRIX, v ? '1' : '0')
  results.value = []
})

function resultOf(url, nodeId) {
  return results.value.find((r) => r.url === url && r.nodeId === nodeId)
}

function addSite() {
  const name = addName.value.trim()
  let url = addURL.value.trim()
  if (!name || !url) return
  if (!/^https?:\/\//i.test(url)) url = 'https://' + url
  if (sites.value.some((s) => s.url === url)) {
    notify('warning', '网站测试', '这个站点已经在列表里了')
    return
  }
  sites.value = sites.value.concat([{ name, url, custom: true }])
  localStorage.setItem(LS_SITES, JSON.stringify(sites.value))
  addName.value = ''
  addURL.value = ''
}

function removeSite(url) {
  sites.value = sites.value.filter((s) => s.url !== url)
  localStorage.setItem(LS_SITES, JSON.stringify(sites.value))
  results.value = results.value.filter((r) => r.url !== url)
}

// ------------------------------------------------------------------
// 我的 IP 信息
// ------------------------------------------------------------------
const info = ref(null)
const loadingInfo = ref(false)
const masked = ref(true)
const REFRESH_SEC = 300
const countdown = ref(REFRESH_SEC)
let tick = null

async function loadInfo() {
  if (loadingInfo.value) return
  loadingInfo.value = true
  try {
    info.value = await api.getIPInfo()
  } catch (e) {
    info.value = { err: String(e?.message || e) }
  } finally {
    loadingInfo.value = false
    countdown.value = REFRESH_SEC
  }
}

// 渐进拉取：后端是"立刻返回此刻的最佳答案 + 后台取证"（见 ipinfo_cache.go），
// 而这里原有的节奏是挂载时一次、之后每 300 秒一次 —— 首次进入面板时后端那轮
// 还没跑完，界面就会空在那里直到下一次 300 秒倒计时。
// 【为什么必须动前端】后端只有拉取式接口、这个面板不订阅任何事件，没有"推"的通道：
// 不补这几次短轮询，中间态（第一个源已到、详情还在路上）永远没机会显示。
//
// 【为什么不写"固定几次"】上一版是固定 6 次 × 1 秒 ≈ 6 秒窗口，于是
// "最慢的那个源在 6 秒后才回来"时界面就停在中间态上，直到 300 秒倒计时 ——
// 用户在真机上看到的就是"我的 IP 信息一直加载不出来"。
// 现在改成"拉到有可用结果（或明确失败）才停"，并设总时长上限防无限轮询：
// 判定规则全部在 src/ipinfo.js 里（纯函数、有单测），这里只负责循环与赋值。
async function loadInfoProgressive() {
  const mountAt = Date.now()
  let attempts = 0
  for (;;) {
    const wait = pollIntervalMs(attempts)
    if (wait > 0) await new Promise((r) => setTimeout(r, wait))
    attempts += 1
    if (!shouldPollIPInfo({ info: info.value, elapsedMs: Date.now() - mountAt, attempts })) return
    await loadInfo()
  }
}

// 国名本地化：用 Intl.DisplayNames 把 ISO 码转成中文国名 ——
// 这样就不必在代码里硬编码一张"国家码 → 国名"的映射表（那种表一定会过期）。
const countryName = computed(() => {
  const code = info.value?.country
  if (!code) return ''
  try {
    return new Intl.DisplayNames(['zh-CN'], { type: 'region' }).of(code) || code
  } catch {
    return code
  }
})

const maskedIP = computed(() => {
  const ip = info.value?.ip || ''
  if (!masked.value) return ip || '—'
  if (!ip) return '—'
  if (ip.includes(':')) return ip.split(':').slice(0, 2).join(':') + ':••••'
  const p = ip.split('.')
  return p.length === 4 ? `${p[0]}.${p[1]}.•••.•••` : '••••••'
})

// 骨架屏：这一块现在该显示真值还是占位条，判定全在 ipinfo.js（纯函数 + 单测），
// 这里只负责把它投影成模板数据 —— 条件留在模板里就没法被用例钉住了。
//
// 【为什么是一张 computed 的表】skel 是"这一刻该有骨架条的那些行"（条数、顺序、宽度
// 档位都按 IPINFO_SKELETON_ROWS）。混合态里模板要逐行问"这一行是不是骨架"，
// 于是先按 id 建好这张表再查：不管问几遍，"谁该是骨架"只随快照重算一次，
// 而且每次都带着顺序 —— 界面上骨架的先后与真值的先后是同一份定义。
const skel = computed(() => {
  const ids = skeletonRowIds(info.value)
  return IPINFO_SKELETON_ROWS.filter((r) => ids.includes(r.id))
})
/** 该行现在是不是骨架条？是就返回它的宽度档位（short/mid/long），否则 null = 显示真值。 */
function skelBand(id) {
  return skel.value.find((r) => r.id === id)?.band || null
}

onMounted(() => {
  loadInfo()
  loadInfoProgressive()
  tick = setInterval(() => {
    countdown.value -= 1
    if (countdown.value <= 0) loadInfo()
  }, 1000)
})
onBeforeUnmount(() => clearInterval(tick))
</script>

<template>
  <div class="cp-sites">
    <div class="cp-sites-main">
      <div class="cp-sites-bar">
        <el-select v-model="pickNode" size="small" style="width: 160px" :disabled="matrix">
          <el-option v-for="n in running" :key="n.id" :label="n.name" :value="n.id" />
        </el-select>
        <el-switch v-model="matrix" size="small" active-text="矩阵" />
        <el-button size="small" type="primary" plain :loading="testing" @click="run()">全部测试</el-button>
        <!-- 测得不满意想调超时/并发/测速闸门时，不必再自己去找设置入口（T2.4） -->
        <el-button size="small" @click="openTestSettings">测试参数</el-button>
        <span class="cp-dim">{{ results.length ? `${results.length} 条结果` : '' }}</span>
      </div>

      <!-- 矩阵：行=站点，列=节点 -->
      <div v-if="matrix" class="cp-matrix">
        <div class="cp-matrix-row cp-matrix-head">
          <span class="cp-matrix-cell">站点</span>
          <span v-for="n in running" :key="n.id" class="cp-matrix-cell cp-ellipsis">{{ n.name }}</span>
        </div>
        <div v-for="s in sites" :key="s.url" class="cp-matrix-row">
          <span class="cp-matrix-cell cp-ellipsis">{{ s.name }}</span>
          <span
            v-for="n in running"
            :key="n.id"
            class="cp-matrix-cell cp-num"
            :class="{
              ok: resultOf(s.url, n.id)?.ok,
              bad: resultOf(s.url, n.id) && !resultOf(s.url, n.id).ok,
            }"
          >
            {{ resultOf(s.url, n.id) ? (resultOf(s.url, n.id).ok ? resultOf(s.url, n.id).ms + 'ms' : '×') : '—' }}
          </span>
        </div>
      </div>

      <!-- 列表：每个站点一张卡片 -->
      <div v-else class="cp-cards">
        <div v-for="s in sites" :key="s.url" class="cp-card">
          <div class="cp-card-name cp-ellipsis">{{ s.name }}</div>
          <div class="cp-card-url cp-ellipsis">{{ s.url.replace(/^https?:\/\//, '') }}</div>
          <div class="cp-card-foot">
            <span
              class="cp-card-res cp-num"
              :class="{ ok: resultOf(s.url, pickNode)?.ok, bad: resultOf(s.url, pickNode) && !resultOf(s.url, pickNode).ok }"
            >
              <template v-if="resultOf(s.url, pickNode)">
                {{ resultOf(s.url, pickNode).ok ? resultOf(s.url, pickNode).ms + ' ms' : resultOf(s.url, pickNode).err || '失败' }}
              </template>
              <template v-else>—</template>
            </span>
            <el-button size="small" text @click="run([pickNode])">测试</el-button>
            <el-button v-if="s.custom" size="small" text @click="removeSite(s.url)">删除</el-button>
          </div>
        </div>

        <div class="cp-card cp-card-add">
          <el-input v-model="addName" size="small" placeholder="名称" />
          <el-input v-model="addURL" size="small" placeholder="网址" @keyup.enter="addSite" />
          <el-button size="small" text @click="addSite">添加</el-button>
        </div>
      </div>
    </div>

    <div class="cp-ipinfo">
      <div class="cp-ip-head">
        <span class="cp-ip-title">我的 IP 信息</span>
        <el-tooltip content="刷新" placement="top" :show-after="400">
          <el-button size="small" text :icon="Refresh" :loading="loadingInfo" @click="loadInfo" />
        </el-tooltip>
      </div>

      <div v-if="info?.err" class="cp-ip-err">{{ info.err }}</div>

      <!-- 骨架屏：条数、顺序、每条的档位（宽窄）都由 ipinfo.js 的 IPINFO_SKELETON_ROWS 决定。
           判断这一行该不该是骨架条用的是 skelBand(id)（同一套规则），而不是在模板里另写条件 ——
           条件一旦散进模板就只能靠肉眼验收，而"何时骨架、何时真值、何时错误"正是这次要能测试的部分。 -->
      <template v-if="skel.length">
        <div v-for="row in skel" :key="row.id" class="cp-ip-line">
          <span v-if="row.label" class="cp-ip-label">{{ row.label }}</span>
          <span class="cp-skel" :class="`cp-skel-${row.band}`"></span>
        </div>
      </template>

      <template v-else-if="info">
        <div class="cp-ip-line">
          <!-- 国家那一行：旗标格与国名各自占位，宽度贴近真值；有 IP 时它们继续骨架。 -->
          <span v-if="skelBand('country')" class="cp-country cp-skel" :class="`cp-skel-${skelBand('country')}`"></span>
          <span v-else class="cp-country">{{ info.country || '—' }}</span>
          <span v-if="skelBand('countryName')" class="cp-skel" :class="`cp-skel-${skelBand('countryName')}`"></span>
          <span v-else class="cp-ellipsis">{{ countryName || '—' }}</span>
        </div>
        <div class="cp-ip-line">
          <span class="cp-ip-label">IP</span>
          <span v-if="skelBand('ip')" class="cp-skel" :class="`cp-skel-${skelBand('ip')}`"></span>
          <template v-else>
            <span class="cp-num cp-ellipsis">{{ maskedIP }}</span>
            <el-tooltip :content="masked ? '显示完整 IP' : '脱敏显示'" placement="top" :show-after="400">
              <button class="cp-eye" @click="masked = !masked">{{ masked ? '👁' : '🙈' }}</button>
            </el-tooltip>
          </template>
        </div>
        <div class="cp-ip-line">
          <span class="cp-ip-label">位置</span>
          <span v-if="skelBand('location')" class="cp-skel" :class="`cp-skel-${skelBand('location')}`"></span>
          <span v-else class="cp-ellipsis">{{ [info.city, info.region].filter(Boolean).join(' · ') || '—' }}</span>
        </div>
        <div class="cp-ip-line">
          <span class="cp-ip-label">组织</span>
          <span v-if="skelBand('org')" class="cp-skel" :class="`cp-skel-${skelBand('org')}`"></span>
          <span v-else class="cp-ellipsis">{{ info.org || '—' }}</span>
        </div>
        <div class="cp-ip-line">
          <span class="cp-ip-label">自治域</span>
          <span v-if="skelBand('asn')" class="cp-skel" :class="`cp-skel-${skelBand('asn')}`"></span>
          <span v-else class="cp-num">{{ info.asn || '—' }}</span>
        </div>
        <div class="cp-ip-line">
          <span class="cp-ip-label">时区</span>
          <span v-if="skelBand('timezone')" class="cp-skel" :class="`cp-skel-${skelBand('timezone')}`"></span>
          <span v-else class="cp-ellipsis">{{ info.timezone || '—' }}</span>
        </div>
        <div class="cp-ip-line">
          <span class="cp-ip-label">经纬度</span>
          <span v-if="skelBand('coords')" class="cp-skel" :class="`cp-skel-${skelBand('coords')}`"></span>
          <span v-else class="cp-num">{{ info.lat && info.lon ? `${info.lat}, ${info.lon}` : '—' }}</span>
        </div>
        <div class="cp-ip-foot">
          <span class="cp-dim">{{ countdown }}s 后刷新</span>
        </div>
      </template>

      <div v-else class="cp-ip-foot cp-dim">—</div>
    </div>
  </div>
</template>

<style scoped>
.cp-sites {
  height: 100%;
  display: flex;
  min-height: 0;
}

.cp-sites-main {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 10px;
  min-height: 0;
}

.cp-sites-bar {
  flex: 0 0 auto;
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 12px;
  color: var(--cp-text-2);
}

.cp-cards {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(150px, 1fr));
  gap: 8px;
  align-content: start;
}
.cp-card {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
  border: 1px solid var(--cp-border);
  border-radius: var(--cp-radius-sm);
  background: var(--cp-bg);
}
.cp-card-name {
  font-size: 13px;
  font-weight: 600;
  color: var(--cp-text);
}
.cp-card-url {
  font-size: 11.5px;
  color: var(--cp-text-3);
}
.cp-card-foot {
  display: flex;
  align-items: center;
  gap: 4px;
  margin-top: 2px;
}
.cp-card-res {
  flex: 1 1 auto;
  min-width: 0;
  font-size: 12px;
  color: var(--cp-text-3);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.cp-card-res.ok {
  color: var(--cp-success);
}
.cp-card-res.bad {
  color: var(--cp-danger);
}
.cp-card-add {
  gap: 4px;
}

.cp-matrix {
  flex: 1 1 auto;
  min-height: 0;
  overflow: auto;
  font-size: 12px;
}
.cp-matrix-row {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 24px;
}
.cp-matrix-head {
  color: var(--cp-text-3);
}
.cp-matrix-cell {
  flex: 0 0 96px;
  color: var(--cp-text-2);
}
.cp-matrix-cell.ok {
  color: var(--cp-success);
}
.cp-matrix-cell.bad {
  color: var(--cp-danger);
}

.cp-ipinfo {
  flex: 0 0 33%;
  min-width: 250px;
  max-width: 360px;
  display: flex;
  flex-direction: column;
  gap: 3px;
  padding: 8px 10px 8px 0;
  font-size: 12px;
  overflow: auto;
}
.cp-ip-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}
.cp-ip-title {
  color: var(--cp-text-3);
}
.cp-ip-line {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.cp-ip-label {
  flex: 0 0 46px;
  color: var(--cp-text-3);
}
.cp-country {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 26px;
  height: 16px;
  padding: 0 4px;
  border-radius: 3px;
  background: var(--cp-brand-soft);
  color: var(--cp-brand);
  font-size: 11px;
  font-weight: 600;
}
.cp-eye {
  border: 0;
  background: transparent;
  cursor: default;
  font-size: 12px;
  padding: 0 2px;
  color: var(--cp-text-3);
}
.cp-eye:hover {
  color: var(--cp-brand);
}

/* ---- 骨架屏（「我的 IP 信息」加载态） ----
 *
 * 【为什么是骨架不是转圈】见 ipinfo.js 里 skeletonRowIds 的注释。这里只说尺寸：
 * 这些条占的是**每一行真实值所在的位置**，所以加载态与真值态是同一套 flex 行、
 * 同一个 gap、同一个行高 —— 值一到就把条换掉，纵向不跳。
 *
 * 【为什么高度固定写死 14px】骨架条一旦由内容撑高，条↔值的每一次替换都会让
 * 下面几行上下抖一下（本块最多 8 行，抖动会被放大）。固定高度 = 不跳。
 * 14px 夹在真值 12px 的字号与行高之间，换上真值前后观感基本平齐。
 *
 * 【为什么宽度分三档而不是一根铺满】8 个字段的真实宽度差着量级：
 * 自治域是 "AS4134" 这种定长短串，组织是 "AS4134 CHINANET BACKBONE" 这种长串，
 * 位置是"城市 · 省份"两段拼起来的。全铺成一根等宽长条一眼就假；
 * 分档之后加载态的"形状"就已经接近真值的形状了。档位与字段的对应关系在
 * ipinfo.js 的 IPINFO_SKELETON_ROWS（band），那边有单测钉着。
 *
 * 【为什么用百分比而不是固定 px】这一栏宽的在 250–360px 之间变（见 .cp-ipinfo），
 * 固定 px 在窄的时候会溢出、宽的时候又显得太短。百分比跟着容器走。
 * 减掉 52px = 12px 行间距（gap）+ 46px 标签列（.cp-ip-label）：
 * 于是骨架条的左边缘与右侧真值那一列**对齐**，不是从标签下面钻出来。
 *
 * 【为什么动效这么轻】192px 点阵屏上长周期的高对比闪烁会晃眼。这里只在
 * opacity 0.75↔1 之间呼吸，1.4 秒一轮 —— 看得出"在加载"，但不会抢注意力。
 * 用 --cp-border-strong（而不是 --cp-brand 那类彩色）是为了亮/暗两套主题下都
 * 是"灰底占位"的语义，也不会引入新的色板。
 * 动画只挂在骨架条上：拿到真值就没有骨架条了，自然不会继续动（观感不发飘）。 */
.cp-skel {
  display: inline-block;
  align-self: center;
  height: 14px;
  border-radius: 4px;
  background: var(--cp-border-strong);
  animation: cp-skel-breathe 1.4s ease-in-out infinite;
}
.cp-skel-short {
  width: 72px;
}
.cp-skel-mid {
  width: 44%;
}
.cp-skel-long {
  width: calc(100% - 52px);
  max-width: 200px;
}
/* 国家那个旗标格本来就是个 26px 起的小方块：骨架条要跟它同形，不能变成一根长条。 */
.cp-country.cp-skel {
  width: 34px;
  min-width: 34px;
  animation: cp-skel-breathe 1.4s ease-in-out infinite;
}
@keyframes cp-skel-breathe {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.75;
  }
}
/* 尊重系统的"减弱动态效果"：这时不留任何动画，静态灰条同样是"未就绪"的语义。 */
@media (prefers-reduced-motion: reduce) {
  .cp-skel,
  .cp-country.cp-skel {
    animation: none;
  }
}
.cp-ip-err {
  color: var(--cp-danger);
}
.cp-ip-foot {
  margin-top: auto;
  font-size: 11.5px;
}
</style>
