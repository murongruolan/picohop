import { createApp } from 'vue'
import { createPinia } from 'pinia'
import zhCn from 'element-plus/es/locale/lang/zh-cn'

import 'element-plus/dist/index.css'
// element-plus 的暗色变量，配合 styles.css 里的 html.dark
import 'element-plus/theme-chalk/dark/css-vars.css'
import './styles.css'

import { useNativeResize } from './nativeframe.mjs'

// The editor reuses the form, not the main screen or its polling lifecycle.
const params = new URLSearchParams(window.location.search)
const floatKind = params.get('float') || ''
useNativeResize(window, floatKind)
if (floatKind) {
  // Keep the existing full-window form and native title-bar drag styling.
  document.body.classList.add('cp-float-window')
}

// Separate roots prevent a floating editor from mounting another main screen.
const { default: Root } = floatKind
  ? await import('./FloatApp.vue')
  : await import('./App.vue')
const app = createApp(Root)
app.use(createPinia())
if (floatKind) {
  const { installEditorComponents } = await import('./editor-components')
  installEditorComponents(app)
} else {
  const { default: ElementPlus } = await import('element-plus')
  app.use(ElementPlus, {
    locale: zhCn,
    size: 'small',
    zIndex: 2000,
  })
}
app.mount('#app')
