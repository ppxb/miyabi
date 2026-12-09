import type { ReactNode } from 'react'

import { Card, CardContent } from '@/components/ui/card'
import {
  Field,
  FieldContent,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldTitle
} from '@/components/ui/field'
import { Skeleton } from '@/components/ui/skeleton'
import { cn } from 'cn'

export function SettingsCard({ children }: { children: ReactNode }) {
  return (
    <Card>
      <CardContent>
        <FieldGroup className="gap-6">{children}</FieldGroup>
      </CardContent>
    </Card>
  )
}

/** Placeholder rows matching the shape of SettingRow while a section loads. */
export function SettingsLoading({ rows = 3 }: { rows?: number }) {
  return (
    <div className="space-y-6" aria-hidden>
      {Array.from({ length: rows }, (_, index) => (
        <div
          key={index}
          className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-6"
        >
          <div className="flex min-w-0 flex-col gap-2">
            <Skeleton className="h-4 w-32 max-w-full" />
            <Skeleton className="h-3 w-56 max-w-full" />
          </div>
          <Skeleton className="h-8 w-28 shrink-0" />
        </div>
      ))}
    </div>
  )
}

export function SettingsSection({
  icon,
  title,
  description,
  children
}: {
  icon: ReactNode
  title: string
  description?: ReactNode
  children: ReactNode
}) {
  return (
    <section className="space-y-5">
      <h2 className="flex items-center gap-2 text-lg font-semibold">
        <span className="text-muted-foreground [&_svg]:size-4">{icon}</span>
        {title}
      </h2>
      {description ? <p className="text-sm text-muted-foreground">{description}</p> : null}
      {children}
    </section>
  )
}

export function SettingRow({
  title,
  description,
  children,
  inline = false,
  descriptionLoading = false,
  error
}: {
  title: string
  description: ReactNode
  children: ReactNode
  inline?: boolean
  /** Show a skeleton instead of the description (it renders in a <p>, so a
   * block Skeleton can't be passed as the description itself). */
  descriptionLoading?: boolean
  /** Inline validation message rendered under the control. */
  error?: string | null
}) {
  return (
    <Field
      orientation={inline ? 'horizontal' : 'responsive'}
      data-invalid={Boolean(error)}
      className={cn('justify-between @md/field-group:gap-6', inline ? 'gap-4' : 'gap-3')}
    >
      <FieldContent>
        <FieldTitle>{title}</FieldTitle>
        {descriptionLoading ? (
          <Skeleton className="h-4 w-56 max-w-full" />
        ) : (
          <FieldDescription className="wrap-break-word">{description}</FieldDescription>
        )}
      </FieldContent>
      <div className="max-w-full shrink-0">
        {children}
        {error ? <FieldError className="mt-1">{error}</FieldError> : null}
      </div>
    </Field>
  )
}

/** Right-aligned action row for a settings section's buttons. */
export function SettingsActions({ children }: { children: ReactNode }) {
  return <div className="flex items-center justify-end gap-2">{children}</div>
}
