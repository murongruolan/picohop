/**
 * 用 vite 真编一次，产物落到**独占的临时目录**。
 *
 * 【为什么不编到真正的 dist】`node --test` 会并行跑各个测试文件，而"某个组件能不能
 * 过 vite"这类用例不止一处（netport / speedlimit 各一条）。它们若同时往同一个
 * `dist/` 里跑 `emptyOutDir`，就会互相拆台：
 *   error during build: [vite:prepare-out-dir] ENOTEMPTY: directory not empty,
 *   rmdir 'F:\...\desktop\frontend\dist\assets'
 * T2.9 的门禁里真实撞出过一次，连带 `npm test` 偶发红（换台机器/CPU 忙一点就复现）。
 *
 * 这些用例只想证明"组件能编译、导入都成立"，产物落哪儿不影响判据；独占目录既消除
 * 竞态，也不会在仓库里留下构建垃圾。**真正要验证 dist/.keep 自愈的仍然只有
 * keepdist.test.mjs 一条**，它继续构建真实的 dist —— 那是它唯一被测的契约。
 */
import { execFileSync } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { fileURLToPath } from 'node:url'

// helpers/ 在 tests/ 下面一层，所以回两级才是前端工程根（node_modules 在那里）。
const root = fileURLToPath(new URL('../../', import.meta.url))
const vite = join(root, 'node_modules', 'vite', 'bin', 'vite.js')

/**
 * @param {string} label 临时目录名里的标记（排查时能看出是谁编的）
 * @returns {string} vite 的 stdout+stderr（调用方自己断言"真的编完了"）
 */
export function buildToTemp(label = 'check') {
  const outDir = mkdtempSync(join(tmpdir(), `picohop-vite-${label}-`))
  try {
    return execFileSync(
      process.execPath,
      [vite, 'build', '--outDir', outDir, '--emptyOutDir'],
      { cwd: root, encoding: 'utf8' },
    )
  } finally {
    // 构建失败也要清：临时目录里全是 hash 命名的产物，留着只会越积越多。
    rmSync(outDir, { recursive: true, force: true })
  }
}
