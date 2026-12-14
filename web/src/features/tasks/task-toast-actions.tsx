import { SquareIcon } from 'lucide-react'

import { useRetryTask } from '@/api/tasks'
import { useOfflineControl } from '@/api/offline'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'

export function TaskToastActions({
  retryTaskID,
  cancelTaskID
}: {
  retryTaskID?: number
  cancelTaskID?: number
}) {
  const retry = useRetryTask()
  const cancel = useOfflineControl('cancel')

  return (
    <div className="ml-auto flex shrink-0 items-center gap-1">
      {cancelTaskID !== undefined && (
        <Tooltip>
          <TooltipTrigger
            render={
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                aria-label="取消任务"
                disabled={cancel.isPending}
                onClick={() => cancel.mutate(cancelTaskID)}
              />
            }
          >
            {cancel.isPending ? <Spinner /> : <SquareIcon />}
          </TooltipTrigger>
          <TooltipContent>取消任务</TooltipContent>
        </Tooltip>
      )}
      {retryTaskID !== undefined && (
        <Button
          type="button"
          variant="ghost"
          size="sm"
          disabled={retry.isPending}
          onClick={() => retry.mutate(retryTaskID)}
        >
          {retry.isPending ? <Spinner data-icon="inline-start" /> : null}
          重试
        </Button>
      )}
    </div>
  )
}
