/**
 * dist/.keep：vite 构建必须自己把 embed 占位文件放回去。
 *
 * 【为什么必须有这个占位文件】desktop/main.go 是 //go:embed all:frontend/dist，
 * Go 在匹配不到任何文件时直接编译失败：
 *   pattern all:frontend/dist: cannot embed directory frontend/dist:
 *   contains no embeddable files
 * 所以 dist/.keep 在"还没构建前端"的机器上是 go build / go vet / go test 能过的前提。
 *
 * 【为什么这条用例要真的跑两次构建】vite build 默认 emptyOutDir 会清空 dist，
 * 于是每次构建都会把 .keep 删掉。这个坑一样地咬人咬过三次，每次都得手工
 * git restore -- desktop/frontend/dist/.keep。
 *
 * 用例刻意复刻"被咬"的现场：先构建一次（此时 .keep 应当由构建自己放下），
 * 再由测试亲手删掉它（模拟"构建后 .keep 又没了"），然后**再构建一次**，
 * 断言 .keep 自动回来了。这样钉住的是"构建会自愈"这个行为本身，
 * 而不是"仓库里正好有这个文件"——后者在 .keep 被删掉时照样成立，等于没测。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import { existsSync, rmSync, statSync } from 'node:fs'
import { execFileSync } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const here = dirname(fileURLToPath(import.meta.url))
const root = resolve(here, '..')
const keep = resolve(root, 'dist/.keep')
const vite = resolve(root, 'node_modules/vite/bin/vite.js')

function viteBuild() {
  const out = execFileSync(process.execPath, [vite, 'build'], { cwd: root, encoding: 'utf8' })
  assert.ok(
    /\d+\s+modules transformed/.test(out) || out.includes('built in'),
    `构建没有正常完成：${out}`,
  )
}

test('删掉 dist/.keep 后再构建一次，占位文件会由构建自动补回（且为空文件）', () => {
  // 第一次构建：占位文件应当已经存在；若这里就失败，说明部署现场没有 .keep，
  // 那 go build ./... 在构建前端之前就已经编不过了。
  viteBuild()
  assert.ok(
    existsSync(keep),
    '构建收尾没有补回 dist/.keep：紧接着的 go vet / go test ./desktop/ 会因 //go:embed 找不到文件而失败',
  )

  // 制造故障现场：把 .keep 删掉，模拟"构建刚清空 dist"的那一刻。
  rmSync(keep, { force: true })
  assert.ok(!existsSync(keep), '前置条件不成立：.keep 没被删掉，这条用例就测不到东西')

  // 只靠构建自愈，不手工补文件。
  viteBuild()
  assert.ok(
    existsSync(keep),
    '构建没有把 dist/.keep 写回来：这就是"每次手工 git restore"那个坑的原貌',
  )
  // 必须是**空文件**：占位而已，多写一个字节都可能被 embed 当成真实产物。
  assert.equal(statSync(keep).size, 0, 'dist/.keep 必须是空文件')
})
