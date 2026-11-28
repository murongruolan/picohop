/**
 * T2.8 的结构判据：菜单项的点击必须绑到"已经执行得起来的东西"。
 *
 * 【为什么要专门写这个】真 bug 不在这几个函数的业务逻辑里，而在**调用形态**上：
 * `run(fn)` 返回一个包装函数，于是
 *     const doX = (arg) => run(async () => …)   // 工厂
 * 模板 `@click="doX(false)"` 只是生产并丢弃一个包装函数 —— 一行都不执行。
 * 这种写法能通过类型检查、能过构建、能过其它所有单测，只有"真点一下"才会露馅。
 * 所以这里直接对源码文本立规：
 *   1. 菜单项的 @click 不许带括号调用（带括号的只能是普通函数，不是 run 的包装）；
 *   2. 不许再出现 `=> run(` 这种工厂写法；
 *   3. 两个删除项必须先算清"删谁/提示什么"（groupsub.mjs）。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'

const read = (rel) => readFileSync(fileURLToPath(new URL(rel, import.meta.url)), 'utf8')
const src = read('../src/components/ContextMenu.vue')

/**
 * 只看"真会跑"的代码：注释里为了记录这个 bug 会原样引用旧写法
 * （`@click="doGroupDelete(false)"`、`(arg) => run(…)`），不剥掉就会自己把自己判红。
 */
const stripComments = (s) =>
  s
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .replace(/^[ \t]*\/\/.*$/gm, '')
const code = stripComments(src)

test('两个删除订阅项绑的是真正的包装函数，不是工厂调用', () => {
  assert.match(code, /@click="doGroupDeleteKeepNodes"/)
  assert.match(code, /@click="doGroupDeleteWithNodes"/)
  assert.doesNotMatch(code, /@click="doGroupDelete\(/, '带括号调用 = 只造函数不执行（原 bug）')
})

test('「移到分组」同理：模板只传目标，执行由组件自己完成', () => {
  assert.match(code, /@click="o\.disabled \? null : doMoveToGroup\(o\)"/)
  // doMoveToGroup 必须是普通函数（内部 close() 后调用真实动作），不能再是工厂
  assert.match(code, /function doMoveToGroup\(target\)/)
})

test('全文件不再有 "=> run(" 的工厂写法', () => {
  assert.doesNotMatch(code, /=>\s*run\(/s, '工厂会让 @click 静默失效')
})

test('删除逻辑走 groupsub.mjs 的判据与文案（避免各写一套）', () => {
  assert.match(code, /groupDeleteTargets\(/)
  assert.match(code, /groupDeleteConfirmText\(/)
  assert.match(code, /GROUP_DELETE_TITLE/)
})

test('删除订阅必须带"正在运行/下游依赖"的提示数据（不能只报节点数）', () => {
  assert.match(code, /running: t\.running/)
  assert.match(code, /dependents: t\.dependents/)
})
