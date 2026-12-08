import type { ComponentProps } from 'react'

import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue
} from '@/components/ui/select'

type Option<T extends string> = { value: T; label: string }

/** Select with the option list and trigger boilerplate handled once. */
export function OptionSelect<T extends string>({
  value,
  options,
  disabled,
  placeholder,
  className,
  align,
  onChange,
  onClear
}: {
  value: T
  options: ReadonlyArray<Option<T>>
  disabled?: boolean
  placeholder?: string
  className?: string
  align?: ComponentProps<typeof SelectContent>['align']
  onChange: (value: T) => void
  onClear?: () => void
}) {
  return (
    <Select
      value={value}
      items={options}
      disabled={disabled}
      onValueChange={next => {
        if (next === null) {
          onClear?.()
          return
        }
        onChange(next)
      }}
    >
      <SelectTrigger className={className}>
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent align={align}>
        <SelectGroup>
          {options.map(option => (
            <SelectItem key={option.value} value={option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectGroup>
      </SelectContent>
    </Select>
  )
}
