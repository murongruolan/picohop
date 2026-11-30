<script setup>
import { onBeforeUnmount, ref } from 'vue'

const props = defineProps({
  label: { type: String, required: true },
  width: { type: Number, required: true },
  min: { type: Number, required: true },
  max: { type: Number, required: true },
})
const emit = defineEmits(['resize'])
const guide = ref(null)
let drag = null

const clamp = (width) => Math.max(props.min, Math.min(props.max, Math.round(width)))
const cell = (handle) => handle.closest('th').getBoundingClientRect()

function start(event) {
  if (!event.isPrimary || event.button !== 0 || drag) return
  const handle = event.currentTarget
  const rect = cell(handle)
  const bounds = handle.closest('[data-column-resize-table]').getBoundingClientRect()
  event.preventDefault()
  handle.focus({ preventScroll: true })
  handle.setPointerCapture(event.pointerId)
  drag = { handle, id: event.pointerId, x: event.clientX, rect, bounds }
  window.addEventListener('blur', cancel)
}

function proposedWidth(event) {
  return clamp(drag.rect.width + event.clientX - drag.x)
}

function move(event) {
  if (event.pointerId !== drag?.id) return
  const x = drag.rect.right + proposedWidth(event) - Math.round(drag.rect.width)
  const { left, right, bottom } = drag.bounds
  guide.value = {
    left: `${Math.max(left, Math.min(right - 2, x - 1))}px`,
    top: `${drag.rect.top}px`,
    height: `${Math.max(0, bottom - drag.rect.top)}px`,
  }
}

function cancel() {
  const previous = drag
  drag = null
  guide.value = null
  window.removeEventListener('blur', cancel)
  if (previous?.handle.hasPointerCapture(previous.id)) previous.handle.releasePointerCapture(previous.id)
}

function finish(event) {
  if (event.pointerId !== drag?.id) return
  const width = proposedWidth(event)
  const changed = event.clientX !== drag.x && width !== Math.round(drag.rect.width)
  cancel()
  if (changed) emit('resize', width)
}

function onKey(event) {
  if (event.key === 'Escape' && drag) {
    event.stopPropagation()
    cancel()
    return
  }
  const step = event.shiftKey ? 32 : 8
  const current = Math.round(cell(event.currentTarget).width)
  let next
  switch (event.key) {
    case 'ArrowLeft': next = current - step; break
    case 'ArrowRight': next = current + step; break
    case 'Home': next = props.min; break
    case 'End': next = props.max; break
    default: return
  }
  event.preventDefault()
  event.stopPropagation()
  if (clamp(next) !== current) emit('resize', clamp(next))
}

onBeforeUnmount(cancel)
</script>

<template>
  <span
    class="cp-column-resize"
    role="separator"
    tabindex="0"
    aria-orientation="vertical"
    :aria-label="`调整${label}列宽`"
    :aria-valuemin="min"
    :aria-valuemax="max"
    :aria-valuenow="clamp(width)"
    @pointerdown.stop="start"
    @pointermove="move"
    @pointerup="finish"
    @pointercancel="cancel"
    @lostpointercapture="cancel"
    @click.stop
    @dblclick.stop
    @keydown="onKey"
  />
  <Teleport to="body">
    <span v-if="guide" class="cp-column-resize-guide" :style="guide" aria-hidden="true" />
  </Teleport>
</template>

<style scoped>
.cp-column-resize {
  position: absolute;
  inset: 0 0 0 auto;
  z-index: 1;
  width: 10px;
  cursor: col-resize;
  touch-action: none;
  user-select: none;
}
.cp-column-resize::after {
  content: '';
  position: absolute;
  inset: 3px 0;
  width: 2px;
  margin-left: auto;
  background: var(--cp-brand);
  opacity: 0;
  transition: opacity 150ms ease;
}
.cp-column-resize:hover::after,
.cp-column-resize:focus-visible::after {
  opacity: 1;
}
.cp-column-resize:focus-visible {
  outline: 1px solid var(--cp-brand);
  outline-offset: -2px;
}
.cp-column-resize-guide {
  position: fixed;
  z-index: 3000;
  width: 2px;
  background: var(--cp-brand);
  pointer-events: none;
}
@media (prefers-reduced-motion: reduce) {
  .cp-column-resize::after { transition: none; }
}
</style>
