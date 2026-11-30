export function initialBatchValues(fields) {
  return Object.fromEntries(fields.map((field) => {
    const value = field.value
    if (field.mixed || (field.kind === 'select' && !containsChoice(field, value))) {
      return [field.key, undefined]
    }
    if (field.kind === 'integer') return [field.key, String(value)]
    if (field.kind === 'tags') return [field.key, [...(value || [])]]
    return [field.key, value]
  }))
}

function containsChoice(field, value) {
  return field.options?.some((option) => option.value === value)
}

export function batchNodeChanges(fields, checked, values) {
  const entries = []
  let incomplete = false
  for (const field of fields) {
    if (!checked[field.key]) continue
    let value = values[field.key]
    if (field.kind === 'integer') {
      value = /^\d+$/.test(String(value ?? '')) ? Number(value) : undefined
      if (!Number.isSafeInteger(value)) value = undefined
    }
    if (value == null || (field.required && String(value).trim() === '') ||
      (field.kind === 'select' && !containsChoice(field, value))) {
      incomplete = true
      continue
    }
    entries.push([field.key, value])
  }
  return { changes: Object.fromEntries(entries), incomplete }
}
