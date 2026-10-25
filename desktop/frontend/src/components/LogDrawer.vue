<script setup>
/**
 * 运行日志抽屉。
 */
import { computed, nextTick, ref, watch } from 'vue'
import { Delete, Document, Download } from '@element-plus/icons-vue'
import { useStore } from '../store'
import { useUi } from '../ui'
import api, { notify } from '../api'
import { useLogAutoScroll, resetLogScroll } from '../logscroll'

const store = useStore()
const ui = useUi()

const scroller = ref(null)
let timer = null

const visible = computed({
  get: () => ui.logDrawer,
  set: (v) => {
    ui.logDrawer = v
  },
})

watch(visible, async (v) => {
  if (v) {
    await store.refreshLogs()
    timer = setInterval(store.refreshLogs, 2000)
  } else if (timer) {
    clearInterval(timer)
    timer = null
  }
})

// 抽屉**没有**「自动滚动」开关：它一直是"总是跟到底"的语义，所以第二个参数
// 恒为 true（别为了对称硬加一个开关，那是另一件事）。
//
// 【为什么不能只在打开时滚一次】抽屉是 Element Plus 的过渡动画展开的，
// 挂载那一帧容器高度还是 0、scrollHeight 也没量出来，此时设 scrollTop 等于没设
// （日志取回来又是异步的，等它回来时动画往往还在跑）。把时机交给 logscroll 的
// "滚不动就下一帧再试"之后，"打开即停在最新一行"才是稳的。
useLogAutoScroll(
  () => scroller.value,
  () => true,
  // 行数（新日志 / 定时拉取到的新行）+ 抽屉是否可见（打开这一下）。
  [() => store.logs.length, visible],
)

async function copyAll() {
  try {
    await api.copyText(store.logs.join('\n'))
    notify('success', '日志已复制到剪贴板', '')
  } catch (e) {
    notify('error', '复制失败', String(e?.message || e))
  }
}

/**
 * 清空：清的是**后端内存里那份**（界面显示的就是它），不是磁盘上的日志文件。
 *
 * 【为什么不能只清前端数组】抽屉打开时每 2s 拉一次 GetLogs。只清数组的话，
 * 后端环里旧行还在，下一次拉取原样带回来 —— 用户看到的就是"清空了两秒后又全回来"。
 * store.clearLogs 先 await 后端。
 *
 * 【为什么清完要 resetLogScroll】抽屉的滚动由 logscroll 管，它记着"我们上次停在
 * 哪个位置"用来判断用户有没有自己往上翻。清空后容器变空、scrollTop 归零，
 * 若那份台账不复位，下一条日志进来时会被判成"用户翻上去了"而拒绝跟随到底。
 */
async function clearView() {
  await store.clearLogs()
  await nextTick()
  resetLogScroll(scroller.value)
}

async function openFile() {
  try {
    await api.openLogFile()
  } catch (e) {
    notify('error', '打开失败', String(e?.message || e))
  }
}
</script>

<template>
  <el-drawer v-model="visible" title="运行日志" size="620px" :with-header="true">
    <template #header>
      <div style="display: flex; align-items: center; gap: 10px; width: 100%">
        <span style="font-weight: 600">运行日志</span>
        <span class="cp-dim" style="font-size: 12px">{{ store.logs.length }} 行</span>
        <div class="cp-spacer" />
        <el-button size="small" :icon="Download" @click="copyAll">复制全部</el-button>
        <el-button size="small" :icon="Delete" @click="clearView">清空</el-button>
        <el-button size="small" :icon="Document" @click="openFile">打开日志文件</el-button>
      </div>
    </template>

    <div ref="scroller" class="cp-log" style="height: 100%; overflow-y: auto">
      <div v-if="!store.logs.length" class="cp-dim">（暂无日志）</div>
      <div v-for="(line, i) in store.logs" :key="i" class="cp-log-line cp-selectable">
        {{ line }}
      </div>
    </div>
  </el-drawer>
</template>
