import { Fragment } from 'react'

import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator
} from '@/components/ui/breadcrumb'
import { Button } from '@/components/ui/button'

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
      <BreadcrumbList className="gap-1">
        <BreadcrumbItem>
          {currentID === '0' ? (
            <BreadcrumbPage>全部文件</BreadcrumbPage>
          ) : (
            <BreadcrumbLink
              render={
                <Button
                  type="button"
                  variant="ghost"
                  disabled={disabled}
                  className="h-auto px-1 text-inherit"
                  onClick={() => onNavigate('0')}
                />
              }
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
                  <BreadcrumbPage className="max-w-40 min-w-0 truncate">
                    {directory.name}
                  </BreadcrumbPage>
                ) : (
                  <BreadcrumbLink
                    render={
                      <Button
                        type="button"
                        variant="ghost"
                        disabled={disabled}
                        className="h-auto max-w-40 min-w-0 truncate px-1 text-inherit"
                        onClick={() => onNavigate(directory.id)}
                      />
                    }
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
