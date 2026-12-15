import { useMemo, useState } from 'react'

export function useSettingsForm<Config, Form extends object>(
  config: Config,
  configToFormData: (config: Config) => Form
) {
  const initial = useMemo(() => configToFormData(config), [config, configToFormData])
  const [draft, setDraft] = useState<Partial<Form>>({})
  const form = { ...initial, ...draft }

  function keysOf(values: Partial<Form>) {
    return Object.keys(values) as Array<keyof Form>
  }

  function hasChanges(values: Partial<Form>) {
    return keysOf(values).some(key => values[key] !== initial[key])
  }

  function resetFields(...keys: Array<keyof Form>) {
    setDraft(previous => {
      const next = { ...previous }
      for (const key of keys) delete next[key]
      return next
    })
  }

  function updateFields(values: Partial<Form>) {
    if (!hasChanges(values)) return resetFields(...keysOf(values))
    setDraft(previous => ({ ...previous, ...values }))
  }

  function reset() {
    setDraft({})
  }

  return { initial, form, isDirty: hasChanges(draft), updateFields, resetFields, reset }
}
