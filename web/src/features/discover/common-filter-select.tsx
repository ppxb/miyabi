import type { NamedEntity } from '@/api/discover'
import { OptionSelect } from '@/components/option-select'

const ALL_CONDITIONS = 'all'

export function CommonFilterSelect({
  options,
  value,
  onValueChange
}: {
  options: NamedEntity[]
  value: string
  onValueChange: (value: string) => void
}) {
  const items = [
    { value: ALL_CONDITIONS, label: '全部条件' },
    ...options.map(option => ({ value: option.id, label: option.name }))
  ]
  return (
    <OptionSelect
      value={value || ALL_CONDITIONS}
      options={items}
      className="w-full sm:w-48"
      placeholder="全部条件"
      align="start"
      onChange={next => onValueChange(next === ALL_CONDITIONS ? '' : next)}
      onClear={() => onValueChange('')}
    />
  )
}
