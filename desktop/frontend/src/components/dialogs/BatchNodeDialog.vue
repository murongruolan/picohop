<script setup>
import { computed, ref, shallowRef, watch } from 'vue'
import { useActions } from '../../actions'
import api from '../../api'
import { batchNodeChanges, initialBatchValues } from '../../batchnodeform.mjs'
import { useUi } from '../../ui'

const ui = useUi()
const actions = useActions()
const view = shallowRef(null)
const checked = ref({})
const values = ref({})
const loading = ref(false)
const saving = ref(false)
const error = ref('')
const visible = computed({
  get: () => ui.batchNodeIds.length > 1,
  set: (open) => { if (!open && !saving.value) ui.closeBatchNodeDialog() },
})

const fields = computed(() => view.value?.fields || [])
const groups = computed(() => {
  const sections = new Map()
  for (const field of fields.value) {
    if (!sections.has(field.section)) sections.set(field.section, [])
    sections.get(field.section).push(field)
  }
  return sections
})
const patch = computed(() => batchNodeChanges(fields.value, checked.value, values.value))
const count = computed(() => fields.value.filter((field) => checked.value[field.key]).length)
const warnRunning = computed(() => view.value?.running &&
  fields.value.some((field) => field.key !== 'remark' && checked.value[field.key]))

watch(() => ui.batchNodeIds, async (ids, _previous, onCleanup) => {
  let cancelled = false
  onCleanup(() => { cancelled = true })
  view.value = null
  checked.value = {}
  values.value = {}
  error.value = ''
  loading.value = ids.length > 1
  if (!loading.value) return
  try {
    const model = await api.getBatchNodeEdit([...ids])
    if (cancelled) return
    view.value = model
    values.value = initialBatchValues(model.fields || [])
  } catch (e) {
    if (!cancelled) error.value = String(e?.message || e)
  } finally {
    if (!cancelled) loading.value = false
  }
})

watch([checked, values], () => {
  if (view.value && !loading.value && !saving.value) error.value = ''
}, { deep: true })

const booleanOptions = [{ value: true, label: '开启' }, { value: false, label: '关闭' }]

function fieldPlaceholder(field, fallback = '') {
  if (!field.mixed) return field.placeholder || fallback
  const value = values.value[field.key]
  if (checked.value[field.key] && (value === '' || Array.isArray(value) && !value.length)) {
    return '保存时清空'
  }
  return '原值不同，请指定新值'
}

async function save() {
  if (saving.value || patch.value.incomplete || !Object.keys(patch.value.changes).length) return
  saving.value = true
  error.value = ''
  try {
    await actions.updateNodesBatch([...ui.batchNodeIds], patch.value.changes)
    ui.closeBatchNodeDialog()
  } catch (e) {
    error.value = String(e?.message || e)
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <el-dialog
    v-model="visible"
    class="cp-dialog cp-batch-dialog"
    title="批量编辑节点"
    width="min(740px, calc(100vw - 32px))"
    top="4vh"
    :show-close="!saving"
    :close-on-press-escape="!saving"
    :close-on-click-modal="false"
    append-to-body
    destroy-on-close
  >
    <header class="cp-batch-summary">
      <strong>已选 {{ ui.batchNodeIds.length }} 个节点</strong>
      <span>只修改勾选的字段，其余保留各节点原值。</span>
    </header>
    <p v-if="loading" class="cp-batch-note" role="status">正在读取可批量编辑的字段…</p>
    <p v-else-if="view?.hasSubscription" class="cp-batch-note">订阅刷新会覆盖的字段不参与批量编辑。</p>
    <p v-if="view && !fields.length" class="cp-batch-note">所选节点没有可批量编辑的共同字段。</p>

    <section v-for="[section, items] in groups" :key="section" class="cp-batch-section">
      <h3 class="cp-section">{{ section }}</h3>
      <div class="cp-batch-grid">
        <div v-for="field in items" :key="field.key" class="cp-batch-field" :data-field="field.key">
          <div class="cp-batch-label">
            <el-checkbox
              v-model="checked[field.key]"
              :disabled="saving"
              :aria-label="`${field.label}：应用到所选节点`"
            >
              {{ field.label }}
            </el-checkbox>
            <el-button
              v-if="field.mixed && checked[field.key] && !field.required &&
                (field.kind === 'tags' || field.kind === 'text')"
              class="cp-batch-clear"
              link
              type="primary"
              :disabled="saving"
              :aria-label="`清空${field.label}`"
              @click="values[field.key] = field.kind === 'tags' ? [] : ''"
            >清空</el-button>
          </div>
          <el-select
            v-if="field.kind === 'select' || field.kind === 'boolean'"
            v-model="values[field.key]"
            :aria-label="field.label"
            :disabled="!checked[field.key] || saving"
            :empty-values="[null, undefined]"
            :placeholder="fieldPlaceholder(field, '请选择')"
            :filterable="field.key === 'front'"
          >
            <el-option
              v-for="option in field.kind === 'boolean' ? booleanOptions : field.options"
              :key="option.value"
              :value="option.value"
              :label="option.label"
            />
          </el-select>
          <el-select
            v-else-if="field.kind === 'tags'"
            :model-value="values[field.key] || []"
            :aria-label="field.label"
            :disabled="!checked[field.key] || saving"
            :placeholder="fieldPlaceholder(field)"
            multiple
            filterable
            allow-create
            default-first-option
            clearable
            @update:model-value="values[field.key] = $event"
          >
            <el-option v-for="option in field.options" :key="option.value" v-bind="option" />
          </el-select>
          <el-input
            v-else
            v-model="values[field.key]"
            :aria-label="field.label"
            :inputmode="field.kind === 'integer' ? 'numeric' : undefined"
            :disabled="!checked[field.key] || saving"
            :placeholder="fieldPlaceholder(field)"
            :maxlength="field.key === 'remark' ? 200 : undefined"
          />
        </div>
      </div>
    </section>

    <template #footer>
      <p v-if="error" class="cp-batch-feedback cp-batch-error" role="alert">{{ error }}</p>
      <p v-else-if="warnRunning" class="cp-batch-feedback cp-batch-note">正在运行的节点可能短暂重连。</p>
      <el-button :disabled="saving" @click="ui.closeBatchNodeDialog()">取消</el-button>
      <el-button
        type="primary"
        :disabled="!count || patch.incomplete"
        :loading="saving"
        @click="save"
      >批量保存<span v-if="count">（{{ count }} 项）</span></el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
:global(.cp-batch-dialog .el-dialog__footer) {
  flex-wrap: wrap;
}
.cp-batch-summary {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 12px;
  padding: 8px 12px;
  margin-bottom: 12px;
  background: var(--cp-panel-2);
  border: 1px solid var(--cp-border);
  border-radius: var(--cp-radius-sm);
  color: var(--cp-text-2);
  font-size: 12px;
}
.cp-batch-summary strong {
  color: var(--cp-text);
}
.cp-batch-section + .cp-batch-section {
  margin-top: 14px;
}
.cp-batch-section .cp-section {
  margin-bottom: 4px;
}
.cp-batch-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 215px), 1fr));
  gap: 8px 14px;
}
.cp-batch-field {
  min-width: 0;
}
.cp-batch-field .el-select {
  width: 100%;
}
.cp-batch-label {
  position: relative;
  display: flex;
  align-items: center;
}
.cp-batch-label .el-checkbox {
  flex-direction: row-reverse;
  justify-content: space-between;
  width: 100%;
  min-width: 0;
  margin: 0;
}
.cp-batch-clear {
  position: absolute;
  right: 22px;
  top: 50%;
  transform: translateY(-50%);
}
.cp-batch-label :deep(.el-checkbox__label) {
  color: var(--cp-text);
  padding: 0;
}
.cp-batch-note,
.cp-batch-error {
  color: var(--cp-text-2);
  font-size: 12px;
  line-height: 1.45;
}
.cp-batch-feedback {
  width: 100%;
  margin: 0;
  text-align: center;
}
.cp-batch-error {
  color: var(--cp-danger);
}
</style>
