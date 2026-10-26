import { defineConfig } from 'vite'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import vue from '@vitejs/plugin-vue'

// ---------------------------------------------------------------------------
// dist/.keep 自愈插件
//
// 【这个空文件为什么必须有】
// desktop/main.go 里写着 //go:embed all:frontend/dist。Go 的 embed 在匹配不到
// 任何文件时会**直接编译失败**（不是嵌个空目录进去）：
//   pattern all:frontend/dist: cannot embed directory frontend/dist:
//   contains no embeddable files
// 于是 dist/.keep 这个空占位文件的唯一职责，就是让"还没构建前端"的机器上
// go build ./... / go vet ./... / go test ./...（比如 CI、只改后端的人）仍然能编译。
// 它被 git 跟踪，.gitignore 里专门写了 !/desktop/frontend/dist/.keep 的例外。
//
// 【为什么必须在"收尾"补，而不是构建前】
// vite build 默认 build.emptyOutDir = true，会在构建**开始后**把 dist 整个清空
// （实测：清空发生在 buildStart 之前）。所以构建前放下的 .keep 一定会被那次清空删掉，
// 只有构建收尾再写才留得住。
//
// 【为什么不能靠每次手工 restore】
// 这个坑一样地咬人咬过三次：每次都要 git restore -- desktop/frontend/dist/.keep，
// 忘了就是紧接着的 go vet / go test ./desktop/ 报 embed 找不到文件。
// 手工步骤依赖"记得住"，而构建是否留下占位文件是**构建自身的契约**，就该由构建保证。
//
// 【为什么 buildStart 与 closeBundle 各写一次】
//   - closeBundle：构建正常跑完时，把 .keep 放在这次构建的产物旁边（主路径）。
//   - buildStart：清空发生在它之前，所以这次写不会被覆盖；它的作用是兜住
//     "构建中途失败"——那时 closeBundle 根本不会执行，若只写一次，dist 会被清成空目录，
//     留下一个连 go build 都编不过的工地。
// ---------------------------------------------------------------------------
function keepDistPlaceholder() {
  // 每个 build 钩子都按 this.environment 的配置现算目标路径，不缓存、不依赖 cwd：
  // 这样钩子被多次调用（多份构建配置）时各自写各自的位置，也不会写错目录。
  let warned = false

  // 写失败只警告，绝不 throw：占位文件是"方便下次编译"的附属品，
  // 不能因为它写不进去（比如目录权限）就把整个前端构建判死。
  // warned 让同一个缺陷最多刷一行，构建日志不至于被刷屏。
  const warnOnce = (context, err) => {
    if (warned) return
    warned = true
    context.logger.warn(
      `[keep-dist] 无法写入 .keep 占位文件，dist 目录可能没有可 embed 的文件：${err?.message ?? err}`,
    )
  }

  const writeKeep = (context) => {
    try {
      const root = context.environment?.config?.root ?? process.cwd()
      const rawOutDir = context.environment?.config?.build?.outDir ?? 'dist'
      // build.outDir === false 表示"不输出到磁盘"，这种配置下没有 dist 可补，
      // 直接跳过，免得在别处凭空建一个目录。
      if (typeof rawOutDir !== 'string' || rawOutDir === '') return
      // outDir 是相对 root 解析的，这里跟 vite 用同一套解析方式：
      // 相对路径先拼 root（因此与启动时的工作目录无关），绝对路径则原样保留。
      const outDir = resolve(root, rawOutDir)
      mkdirSync(outDir, { recursive: true }) // dist 不存在时按 mkdir -p 语义创建
      // 内容固定为空、覆盖写：幂等，重复调用不会累积改动，也不会碰别的产物。
      writeFileSync(join(outDir, '.keep'), '')
    } catch (err) {
      warnOnce(context, err)
    }
  }

  return {
    name: 'picohop:keep-dist-placeholder',
    // 只在 vite build 里生效；vite dev / preview 没有 dist，也不该有人替它们决定产物目录。
    apply: 'build',
    buildStart() {
      writeKeep(this)
    },
    closeBundle() {
      writeKeep(this)
    },
  }
}

// Wails 会把 frontend/dist 整个 embed 进 exe。
//
// server.host 固定为 127.0.0.1：开发期只监听回环，
// 避免 Windows 防火墙每次启动都弹「是否允许访问网络」的提示。
export default defineConfig({
  plugins: [keepDistPlaceholder(), vue()],
  server: {
    host: '127.0.0.1',
    port: 34115,
    strictPort: false,
  },
  build: {
    // 桌面端本地加载，不需要考虑公共 CDN 兼容性
    target: 'chrome110',
    chunkSizeWarningLimit: 2000,
  },
})
