import type { UseMutationResult, UseQueryResult } from '@tanstack/react-query'

import type { ToggleSource } from '@/api/toggle-list'
import { InlineError } from '@/components/error-state'
import { Switch } from '@/components/ui/switch'
import { SettingRow, SettingsLoading } from './shared'

/** Source on/off toggles with loading, optimistic state and retry handling. */
export function SourceToggleList({
  query,
  update,
  names,
  descriptions,
  errorText
}: {
  query: UseQueryResult<ToggleSource[]>
  update: UseMutationResult<ToggleSource[], Error, ToggleSource[]>
  names: Record<string, string>
  descriptions: Record<string, string>
  errorText: string
}) {
  // Show the submitted state while the save is in flight so the toggle reacts
  // immediately instead of waiting for the refetch.
  const sources = (update.isPending ? update.variables : query.data) ?? []
  return (
    <>
      {query.isError || update.isError ? (
        <InlineError
          onRetry={() => {
            if (query.isError) void query.refetch()
            else if (update.variables) update.mutate(update.variables)
          }}
          retrying={query.isFetching || update.isPending}
        >
          {errorText}
        </InlineError>
      ) : null}
      {query.isPending ? <SettingsLoading /> : null}
      {sources.map(source => (
        <SettingRow
          key={source.id}
          title={names[source.id] ?? source.id}
          description={descriptions[source.id]}
          inline
        >
          <Switch
            checked={source.enabled}
            disabled={update.isPending}
            aria-label={names[source.id] ?? source.id}
            onCheckedChange={enabled =>
              update.mutate(
                sources.map(item => (item.id === source.id ? { ...item, enabled } : item))
              )
            }
          />
        </SettingRow>
      ))}
    </>
  )
}
