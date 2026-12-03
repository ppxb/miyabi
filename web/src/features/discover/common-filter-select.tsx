import type { NamedEntity } from '@/api/discover'
import { OptionSelect } from '@/components/option-select'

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
    { value: 'all', label: '全部条件' },
    ...options.map(option => ({ value: option.id, label: option.name }))
  ]
  return (
    <OptionSelect
      className="w-full sm:w-48"
      align="start"
      value={value || 'all'}
      options={items}
      onChange={next => onValueChange(next === 'all' ? '' : next)}
    />
  )
}
