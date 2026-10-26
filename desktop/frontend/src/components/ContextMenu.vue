<script setup>
/**
 * 列表的右键菜单。
 *
 * 手写而不是用 el-dropdown：需要"在鼠标位置弹出、贴着屏幕边缘不溢出、
 * 点任意处即关"这套行为，用 dropdown 反而绕。
 *
 * 两种菜单共用同一份坐标与开关状态（ui.contextMenu）：
 * 节点菜单（node）与订阅组头菜单（group）—— 同时只可能有一个开着。
 */
import { computed, ref, watch } from 'vue'
import {
  Aim,
  Bottom,
  Check,
  CopyDocument,
  Delete,
  Edit,
  FolderOpened,
  Link,
  Odometer,
  Refresh,
  Remove,
  SwitchButton,
  Timer,
  Top,
  VideoPlay,
  Warning,
  Star,
} from '@element-plus/icons-vue'
import { ElMessageBox } from 'element-plus'
import { useStore } from '../store'
import { useUi } from '../ui'
import { useActions } from '../actions'
import api, { notify } from '../api'
import { groupOptions as buildGroupOptions, groupValueToField, isSubNode } from '../nodegroup'

const store = useStore()
const ui = useUi()
const actions = useActions()

const menu = computed(() => ui.contextMenu)
const node = computed(() => menu.value.node)
const count = computed(() => store.selectedIds.length)

const isRunning = computed(() => node.value?.state === 'running')
const activateLabel = computed(() => {
  if (count.value > 1) return isRunning.value ? `停止所选 ${count.value} 个` : `激活所选 ${count.value} 个`
  return isRunning.value ? '停止节点' : '激活节点'
})

const subtitle = computed(() => {
  if (!node.value) return ''
  if (count.value > 1) return `已选 ${count.value} 个节点`
  return `${node.value.protocolLabel} · 127.0.0.1:${node.value.listenPort}`
})

function close() {
  ui.closeContextMenu()
}

/** 统一的"执行并关闭菜单"包装。 */
function run(fn) {
  return async (...args) => {
    close()
    await fn(...args)
  }
}

const doToggle = run(async () => {
  if (isRunning.value || store.selectedNodes.some((n) => n.state === 'running')) {
    await actions.deactivate(store.selectedIds, node.value)
  } else {
    await actions.activate(store.selectedIds, node.value)
  }
})

// 当前这个节点是不是"全局节点"（用来切换菜单文案）
const isGlobal = computed(() => !!node.value && store.settings?.globalNodeId === node.value.id)
const doSetGlobal = run(() => actions.setGlobalNode(node.value))

const doEdit = run(() => actions.editNode(node.value))
const doClone = run(() => actions.cloneNode(node.value))
const doRemove = run(() => actions.removeNodes(store.selectedIds, node.value))
const doRemoveInvalid = run(() => actions.removeInvalid())
const doShare = run(() => actions.share(node.value))
const doTestTCP = run(() => actions.runTest('tcp', store.selectedIds, node.value))
const doTestReal = run(() => actions.runTest('real', store.selectedIds, node.value))
const doTestSpeed = run(() => actions.runTest('speed', store.selectedIds, node.value))
const doTestExit = run(() => actions.runTest('exit', store.selectedIds, node.value))
const doCancelTest = run(() => actions.cancelTest())

const doCopyAddress = run(async () => {
  const list = store.selectedNodes.length ? store.selectedNodes : [node.value]
  const text = list.map((n) => `127.0.0.1:${n.listenPort}`).join('\n')
  try {
    await api.copyText(text)
    notify('success', '已复制本地代理地址', text)
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
})

/** 端口置于未分配：多选时对所选全部生效。 */
const doUnassignPorts = run(async () => {
  const ids = store.selectedIds.length ? store.selectedIds : [node.value.id]
  try {
    const n = await store.unassignPorts(ids)
    notify('success', '已置于未分配', n > 0 ? `${n} 个节点` : '所选节点本来就是未分配')
  } catch (e) {
    notify('error', '操作失败', String(e?.message || e))
  }
})

const doResetStats = run(async () => {
  try {
    await api.resetTodayStats(store.selectedIds)
  } catch (e) {
    notify('error', '清零失败', String(e?.message || e))
  }
})

// ------------------------------------------------------------------
// 移到分组
// ------------------------------------------------------------------

/**
 * 右键的都是哪些节点（右键时 store.selectForContext 已经把选区/右键行定好了）。
 */
const menuNodes = computed(() => {
  const sel = store.selectedNodes
  if (sel.length) return sel
  return node.value ? [node.value] : []
})

/**
 * 选中的节点里，有哪些是"分组可以由用户决定"的（手动添加、未被订阅接管）。
 *
 * 【为什么只对这类节点开口】订阅节点的归属由它自己的订阅决定：把它移到别处，
 * 后端在下次订阅刷新时会把归属覆盖回推导值，界面上的分组于是自己跳回原处。
 * 与其提供一个"看起来能用、过一会儿自己变回去"的入口，不如说清楚为什么不能。
 */
const movableNodes = computed(() => menuNodes.value.filter((n) => !isSubNode(n)))
const hasSubNode = computed(() => menuNodes.value.some((n) => isSubNode(n)))

const moving = ref(false)
/** 子菜单（移到分组）是不是展开着。 */
const moveOpen = ref(false)

// 菜单一关就把子菜单收掉：它是个"就地展开"的面板，留着展开态会在下次右键
// 时先闪一下展开的样子。
watch(
  () => menu.value.open,
  (open) => {
    if (!open) moveOpen.value = false
  },
)

/**
 * 这些节点当前共同处在哪一组（不一致时返回空串 = "多种"）。
 *
 * 【为什么按 groupKey 比，而不是按 Group 字段】界面上的当前分组有两个来源
 * （后端算好的 groupKey；手动节点上那个 Group 字段），两处分别比对容易得出
 * "看起来在两个组"的错结论。groupKey 是后端给的权威显示归属，这里只认它。
 */
const commonGroupName = computed(() => {
  const vals = new Set(movableNodes.value.map((n) => String(n.groupKey || '').trim()))
  if (vals.size !== 1) return ''
  const key = [...vals][0]
  if (!key) return '手动节点'
  return String(node.value?.groupName || movableNodes.value[0]?.groupName || '').trim()
})

/**
 * 能移进的目标分组。
 *
 * 【为什么把"当前这一组"也列出来】它能让用户看清"现在在哪一组" —— 一个只有
 * 其它分组的菜单，反而看不出当前位置；这一项标成不可点并带一个 ✓。
 */
const moveTargets = computed(() => {
  const cur = commonGroupName.value
  return buildGroupOptions(store.subscriptions, node.value).map((o) => {
    // 以"名字"为判据而不是取值：groupOptions 里手动组的取值是前端哨兵
    // （__manual），而后端给的 groupKey 是空串，两者永远比不相等。
    const isCurrent = !!cur && o.label === cur
    return { ...o, disabled: isCurrent, current: isCurrent }
  })
})

/**
 * 把所选节点移到一个分组。
 *
 * 【为什么逐个 UpdateNode 而不是新造一个后端接口】写入路径只有一条（App.UpdateNode）：
 * 新开一个"批量改分组"的口子，就意味着端口校验、运行中重启、落盘、emit 这些
 * 必须再实现一遍，迟早与主路径分叉。这里代价只是 N 次 IPC，而 N 是用户手选的几个。
 *
 * 【为什么每次都用 api.getNode 取最新配置】store.nodes 是**视图**（NodeView），
 * 拿它去 UpdateNode 会把没带上的字段清掉；配置只能整份写回，所以先取整份。
 */
async function moveNodesToGroup(target) {
  if (moving.value || !target) return
  const list = movableNodes.value
  if (!list.length) {
    notify('warning', '这些节点不能改分组', '它们的归属由各自的订阅决定，请改订阅本身')
    return
  }
  moving.value = true
  let done = 0
  const failures = []
  for (const n of list) {
    try {
      const full = await api.getNode(n.id)
      // 界面上的"手动节点"那一组用哨兵值表示，落盘要写回空串（见 nodegroup.js）。
      full.group = groupValueToField(target)
      await api.updateNode(full)
      done++
    } catch (e) {
      failures.push(`「${n.name}」：${String(e?.message || e)}`)
    }
  }
  moving.value = false
  // 【为什么失败要逐条报出来】分组不存在（例如那条订阅刚被删掉）是这条链路上
  // 最可能的失败原因，而后端会明确说明。全量成功才提示"已移动"，否则用户会
  // 以为都成功了。
  if (failures.length) {
    notify('error', '部分节点没能移动', failures.join('\n'))
  } else if (done > 0) {
    notify('success', '已移到分组', done > 1 ? `${done} 个节点` : node.value?.name || '')
  }
  if (done > 0) await store.refresh()
}

const doMoveToGroup = (target) =>
  run(async () => {
    if (target?.disabled) return
    await moveNodesToGroup(target?.value)
  })

// ------------------------------------------------------------------
// 组头（订阅）菜单
// ------------------------------------------------------------------
const group = computed(() => menu.value.group)
const groupSub = computed(() => group.value?.sub?.subscription || null)
const groupOpen = computed(() => (group.value ? store.isGroupOpen(group.value.id) : false))
const groupCount = computed(() => group.value?.nodes?.length || 0)

/** 确认框：取消不当作错误。 */
async function confirmTo(message, title) {
  try {
    await ElMessageBox.confirm(message, title, {
      type: 'warning',
      confirmButtonText: '确定',
      cancelButtonText: '取消',
    })
    return true
  } catch {
    return false
  }
}

const doGroupToggle = run(() => {
  store.toggleGroup(group.value.id)
})

const doGroupShowAll = run(() => {
  store.toggleGroupShowAll(group.value.id)
})

const doGroupRefresh = run(async () => {
  await store.refreshSubscription(group.value.id)
})

const doGroupRename = run(async () => {
  let name
  try {
    const r = await ElMessageBox.prompt('给这个分组起个名字', '重命名订阅', {
      inputValue: groupSub.value?.name || '',
      confirmButtonText: '保存',
      cancelButtonText: '取消',
      inputValidator: (v) => (String(v || '').trim() ? true : '名字不能为空'),
    })
    name = String(r.value || '').trim()
  } catch {
    return
  }
  try {
    await store.saveSubscriptionMeta({ ...groupSub.value, name })
    notify('success', '已重命名', name)
  } catch (e) {
    notify('error', '重命名失败', String(e?.message || e))
  }
})

const doGroupInterval = run(async () => {
  let v
  try {
    const r = await ElMessageBox.prompt('多久自动更新一次（分钟）。填 0 表示不自动更新。', '自动更新间隔', {
      inputValue: String(groupSub.value?.updateMinutes || 0),
      confirmButtonText: '保存',
      cancelButtonText: '取消',
      inputValidator: (x) => (/^\d+$/.test(String(x ?? '').trim()) ? true : '请填 0 或正整数'),
    })
    v = Number(String(r.value || '').trim())
  } catch {
    return
  }
  try {
    await store.saveSubscriptionMeta({ ...groupSub.value, updateMinutes: v })
    notify('success', '已保存更新间隔', v > 0 ? `每 ${v} 分钟` : '不自动更新')
  } catch (e) {
    notify('error', '保存失败', String(e?.message || e))
  }
})

const doGroupClearMissing = run(async () => {
  const n = groupSub.value?.missing || 0
  if (!(await confirmTo(`这条订阅里有 ${n} 个节点已被机场移除，确定清理掉？`, '清理已下架的节点'))) return
  try {
    const removed = await store.clearMissingNodes(group.value.id)
    notify('success', '已清理', `${removed} 个已下架的节点`)
  } catch (e) {
    notify('error', '清理失败', String(e?.message || e))
  }
})

const doGroupOpenPanel = run(async () => {
  const u = groupSub.value?.webPageUrl
  if (!u) return
  try {
    await api.openPath(u)
  } catch (e) {
    notify('error', '打开失败', String(e?.message || e))
  }
})

const doGroupCopyURL = run(async () => {
  const u = groupSub.value?.url
  if (!u) return
  try {
    await api.copySensitiveText(u)
    notify('success', '已复制订阅链接', '链接含你的账号信息，别发给别人')
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
})

const doGroupDelete = (alsoNodes) =>
  run(async () => {
    const msg = alsoNodes
      ? `「${group.value.name}」和它的 ${groupCount.value} 个节点都会被删除，不可撤销。`
      : `只删除「${group.value.name}」这条订阅记录，${groupCount.value} 个节点会保留成手动节点。`
    if (!(await confirmTo(msg, alsoNodes ? '删除订阅并移除节点' : '删除订阅'))) return
    try {
      await store.deleteSubscription(group.value.id, alsoNodes)
      notify('success', '已删除订阅', group.value.name)
    } catch (e) {
      notify('error', '删除失败', String(e?.message || e))
    }
  })
</script>

<template>
  <div
    v-if="menu.open && node"
    class="cp-menu"
    :style="{ left: menu.x + 'px', top: menu.y + 'px' }"
    @click.stop
    @contextmenu.prevent
  >
    <div class="cp-menu-title">
      <span class="cp-ellipsis">{{ node.name }}</span>
      <span class="cp-dim" style="font-size: 11px">{{ subtitle }}</span>
    </div>

    <div class="cp-menu-item" @click="doToggle">
      <el-icon><component :is="isRunning ? SwitchButton : VideoPlay" /></el-icon>
      <span>{{ activateLabel }}</span>
      <span class="cp-menu-key">回车</span>
    </div>
    <!-- 全局节点只能有一个：多选时这一项没意义，隐掉 -->
    <div v-if="count <= 1" class="cp-menu-item" @click="doSetGlobal">
      <el-icon><Star /></el-icon>
      <span>{{ isGlobal ? '取消全局节点' : '设为全局节点' }}</span>
    </div>

    <!-- 编辑 / 克隆 / 分享都是"针对一个节点"的操作，多选时隐掉 -->
    <div v-if="count <= 1" class="cp-menu-item" @click="doEdit">
      <el-icon><Edit /></el-icon>
      <span>编辑</span>
      <span class="cp-menu-key">双击</span>
    </div>
    <div v-if="count <= 1" class="cp-menu-item" @click="doClone">
      <el-icon><CopyDocument /></el-icon>
      <span>克隆此项</span>
    </div>
    <div class="cp-menu-item" @click="doCopyAddress">
      <el-icon><Link /></el-icon>
      <span>复制本地代理地址</span>
    </div>
    <div class="cp-menu-item" @click="doUnassignPorts">
      <el-icon><Remove /></el-icon>
      <span>端口置于未分配</span>
    </div>

    <!-- 移到分组：只有"手动添加的节点"能进来 —— 订阅节点的归属由订阅决定，
         移了也会在下次订阅刷新时被覆盖回去。用一个就地展开的子菜单，而不是
         再弹一个对话框：这里的动作就是"挑一个目标"，多一层确认只会更慢。
         订阅节点那一侧不加悬浮说明：.is-disabled 会把指针事件整个关掉
         （见 styles.css），挂在它里面的 tooltip 永远弹不出来。 -->
    <div
      class="cp-menu-item has-sub"
      :class="{ 'is-disabled': !movableNodes.length }"
      @mouseenter="moveOpen = !!(movableNodes.length && moveTargets.length)"
      @mouseleave="moveOpen = false"
    >
      <el-icon><FolderOpened /></el-icon>
      <span>移到分组</span>
      <span class="cp-menu-key">›</span>

      <div v-if="moveOpen" class="cp-menu is-sub" @click.stop>
        <div v-if="hasSubNode" class="cp-menu-note">订阅带进来的节点不跟着移动</div>
        <div
          v-for="o in moveTargets"
          :key="o.value"
          class="cp-menu-item"
          :class="{ 'is-disabled': o.disabled }"
          @click="o.disabled ? null : doMoveToGroup(o)"
        >
          <el-icon v-if="o.current"><Check /></el-icon>
          <span v-else class="cp-menu-icon-gap" />
          <span class="cp-ellipsis">{{ o.label }}</span>
        </div>
      </div>
    </div>

    <div class="cp-menu-sep" />

    <div class="cp-menu-item" @click="doTestTCP">
      <el-icon><Timer /></el-icon>
      <span>测试所选 TCP 延迟</span>
    </div>
    <div class="cp-menu-item" @click="doTestReal">
      <el-icon><Timer /></el-icon>
      <span>测试所选真连接延迟</span>
    </div>
    <div class="cp-menu-item" @click="doTestSpeed">
      <el-icon><Odometer /></el-icon>
      <span>测试所选速度</span>
    </div>
    <div class="cp-menu-item" @click="doTestExit">
      <el-icon><Aim /></el-icon>
      <span>检测所选出口 IP</span>
    </div>
    <div v-if="store.testing" class="cp-menu-item" @click="doCancelTest">
      <el-icon><Warning /></el-icon>
      <span>停止当前测试</span>
    </div>

    <div class="cp-menu-sep" />

    <div v-if="count <= 1" class="cp-menu-item" @click="doShare">
      <el-icon><Link /></el-icon>
      <span>分享</span>
    </div>
    <div class="cp-menu-item" @click="doResetStats">
      <el-icon><Refresh /></el-icon>
      <span>清零今日统计</span>
    </div>

    <div class="cp-menu-sep" />

    <div class="cp-menu-item is-danger" @click="doRemove">
      <el-icon><Delete /></el-icon>
      <span>移除所选{{ count > 1 ? `（${count} 个）` : '' }}</span>
      <span class="cp-menu-key">Del</span>
    </div>
    <div class="cp-menu-item is-danger" @click="doRemoveInvalid">
      <el-icon><Warning /></el-icon>
      <span>移除测试无效项</span>
    </div>
  </div>

  <!-- 组头（订阅）菜单 -->
  <div
    v-else-if="menu.open && group"
    class="cp-menu"
    :style="{ left: menu.x + 'px', top: menu.y + 'px' }"
    @click.stop
    @contextmenu.prevent
  >
    <div class="cp-menu-title">
      <span class="cp-ellipsis">{{ group.name }}</span>
      <span class="cp-dim" style="font-size: 11px">
        {{ group.isManual ? '手工添加的节点' : `${groupCount} 个节点` }}
      </span>
    </div>

    <div class="cp-menu-item" @click="doGroupToggle">
      <el-icon><component :is="groupOpen ? Bottom : Top" /></el-icon>
      <span>{{ groupOpen ? '收起这一组' : '展开这一组' }}</span>
    </div>
    <div v-if="groupCount > 200" class="cp-menu-item" @click="doGroupShowAll">
      <el-icon><Bottom /></el-icon>
      <span>{{ store.groupShowAll.includes(group.id) ? '只看前 200 个' : `显示全部 ${groupCount} 个` }}</span>
    </div>

    <template v-if="!group.isManual">
      <div class="cp-menu-sep" />

      <div class="cp-menu-item" @click="doGroupRefresh">
        <el-icon><Refresh /></el-icon>
        <span>更新订阅</span>
      </div>
      <div class="cp-menu-item" @click="doGroupRename">
        <el-icon><Edit /></el-icon>
        <span>重命名…</span>
      </div>
      <div class="cp-menu-item" @click="doGroupInterval">
        <el-icon><Timer /></el-icon>
        <span>自动更新间隔…</span>
      </div>
      <div v-if="groupSub?.webPageUrl" class="cp-menu-item" @click="doGroupOpenPanel">
        <el-icon><Link /></el-icon>
        <span>打开机场面板</span>
      </div>
      <div class="cp-menu-item" @click="doGroupCopyURL">
        <el-icon><CopyDocument /></el-icon>
        <span>复制订阅链接</span>
      </div>

      <template v-if="groupSub?.missing">
        <div class="cp-menu-sep" />
        <div class="cp-menu-item" @click="doGroupClearMissing">
          <el-icon><Warning /></el-icon>
          <span>清理已下架的 {{ groupSub.missing }} 个</span>
        </div>
      </template>

      <div class="cp-menu-sep" />

      <div class="cp-menu-item is-danger" @click="doGroupDelete(false)">
        <el-icon><Delete /></el-icon>
        <span>删除订阅（保留节点）</span>
      </div>
      <div class="cp-menu-item is-danger" @click="doGroupDelete(true)">
        <el-icon><Delete /></el-icon>
        <span>删除订阅并移除节点</span>
      </div>
    </template>
  </div>
</template>

<style scoped>
.cp-menu-title {
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 5px 9px 7px;
  margin-bottom: 4px;
  border-bottom: 1px solid var(--cp-border);
  font-size: 12.5px;
  font-weight: 600;
  color: var(--cp-text);
  max-width: 100%;
}
</style>
