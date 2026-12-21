import { Fragment } from 'react'

import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator
} from '@/components/ui/breadcrumb'

type DirectoryBreadcrumbsProps = {
  path?: { id: string; name: string }[]
  currentID: string
  disabled?: boolean
  onNavigate: (id: string) => void
}

export function DirectoryBreadcrumbs({
  path,
  currentID,
  disabled = false,
  onNavigate
}: DirectoryBreadcrumbsProps) {
  return (
    <Breadcrumb className="min-w-0">
      <BreadcrumbList>
        <BreadcrumbItem>
          {currentID === '0' ? (
            <BreadcrumbPage>全部文件</BreadcrumbPage>
          ) : (
            <BreadcrumbLink
              href="#"
              aria-disabled={disabled || undefined}
              className={disabled ? 'pointer-events-none opacity-50' : undefined}
              onClick={event => {
                event.preventDefault()
                if (!disabled) onNavigate('0')
              }}
            >
              全部文件
            </BreadcrumbLink>
          )}
        </BreadcrumbItem>
        {path
          ?.filter(directory => directory.id !== '0')
          .map(directory => (
            <Fragment key={directory.id}>
              <BreadcrumbSeparator className="shrink-0" />
              <BreadcrumbItem className="max-w-full min-w-0">
                {currentID === directory.id ? (
                  <BreadcrumbPage className="max-w-80 min-w-0 truncate">
                    {directory.name}
                  </BreadcrumbPage>
                ) : (
                  <BreadcrumbLink
                    href="#"
                    aria-disabled={disabled || undefined}
                    className={
                      disabled
                        ? 'pointer-events-none max-w-80 min-w-0 truncate opacity-50'
                        : 'max-w-80 min-w-0 truncate'
                    }
                    onClick={event => {
                      event.preventDefault()
                      if (!disabled) onNavigate(directory.id)
                    }}
                  >
                    {directory.name}
                  </BreadcrumbLink>
                )}
              </BreadcrumbItem>
            </Fragment>
          ))}
      </BreadcrumbList>
    </Breadcrumb>
  )
}
