/**
 * T2.6 的结构性判据：菜单必须"浮到 body 上"。
 *
 * 【为什么这类断言值得写】右键菜单被窗口切掉这件事有两个来源，本文件各钉一条：
 *   1. 菜单被祖先的 transform / overflow / contain:paint 裁剪或劫持定位
 *      → 必须 `<Teleport to="body">`（否则主窗口或底部面板一换层叠上下文就复发）；
 *   2. 有人在模板里又把坐标算回"相对父容器"（老写法 `logMenu.x + 'px'` 那种）
 *      → 必须走 menuplace 的视口坐标。
 *
 * 断言直接读 .vue 源码文本：这类"结构约束"没有可跑的 DOM，硬造一个 jsdom 环境
 * 只能验证"元素存在"，反而盖不住"被祖先裁剪"这条真问题，所以按源码约束写。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const read = (rel) => readFileSync(fileURLToPath(new URL(rel, import.meta.url)), 'utf8')
const contextMenu = read('../src/components/ContextMenu.vue')
const bottomPanel = read('../src/components/BottomPanel.vue')

test('ContextMenu：整份菜单（含子菜单）都 Teleport 到 body', () => {
  assert.match(contextMenu, /<Teleport to="body">/, '主菜单必须 Teleport，否则被祖先裁剪')
  assert.match(contextMenu, /<\/Teleport>/, 'Teleport 必须闭合')
  assert.match(contextMenu, /class="cp-menu-layer"/, '需要一个铺满视口的透明外壳')
})

test('ContextMenu：坐标来自 placeMenu，模板里不许再出现旧的 menuStyle 绑定', () => {
  assert.match(contextMenu, /placeMenu\(/, '主菜单定位必须走 menuplace')
  assert.doesNotMatch(contextMenu, /:style="menuStyle"/, 'menuStyle 已拆成 wrapStyle，残留会失焦/不定位')
  assert.match(contextMenu, /:style="wrapStyle"/)
})

test('ContextMenu：滚动提示条存在且由 scrollHints 驱动', () => {
  assert.match(contextMenu, /cp-menu-hint is-top/)
  assert.match(contextMenu, /cp-menu-hint is-bottom/)
  assert.match(contextMenu, /scrollHints\(/, '提示条状态必须来自 scrollHints')
  assert.match(contextMenu, /@scroll\.passive="onMenuScroll"/, '滚动时必须重算提示')
})

test('ContextMenu：滚轮事件恒被吞掉（不许穿透到底层节点表格）', () => {
  assert.match(contextMenu, /@wheel="onWheel"/)
  assert.match(contextMenu, /function onWheel\(e\) \{\s*e\.stopPropagation\(\)/s, '无条件 stopPropagation')
})

test('ContextMenu：子菜单按父项实时矩形定位（openMoveSub 取 getBoundingClientRect）', () => {
  assert.match(contextMenu, /@mouseenter="openMoveSub\(\$event\)"/)
  assert.match(contextMenu, /currentTarget\?\.getBoundingClientRect/, '锚点必须是父项实时矩形')
  assert.match(contextMenu, /placeSubmenu\(/)
})

test('BottomPanel 日志菜单：Teleport 到 body + 视口坐标（不再夹进日志框）', () => {
  assert.match(bottomPanel, /<Teleport to="body">/, '日志菜单必须 Teleport（日志框只有一百多像素高）')
  assert.match(bottomPanel, /placeMenu\(/, '定位必须走 menuplace 视口坐标')
  assert.match(bottomPanel, /class="cp-logs-menu is-floating"/, '需要 fixed 浮层样式钩子')
  assert.doesNotMatch(bottomPanel, /logMenu\.x \+ 'px'/, '旧的"相对日志框"坐标已作废')
  assert.match(bottomPanel, /pointerdown/, 'Teleport 后必须补一个"点外部关闭"的全局监听')
})
