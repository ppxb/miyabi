import { useMemo, useState } from 'react'

/** Bootstrap a settings form from its server config: the initial snapshot, the
 * editable copy, a shallow dirty check and a typed field updater. */
export function useSettingsForm<Config, Form extends object>(
  config: Config,
  configToFormData: (config: Config) => Form
) {
  const initial = useMemo(() => configToFormData(config), [config, configToFormData])
  const [form, setForm] = useState(initial)

  const isDirty = (Object.keys(initial) as Array<keyof Form>).some(
    key => form[key] !== initial[key]
  )

  function updateField<Key extends keyof Form>(key: Key, value: Form[Key]) {
    setForm(prev => ({ ...prev, [key]: value }))
  }

  return { initial, form, setForm, isDirty, updateField }
}
