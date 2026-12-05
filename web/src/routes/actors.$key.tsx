import { createFileRoute } from '@tanstack/react-router'

import { actorDetailOptions } from '@/api/actors'
import { ActorDetailPage } from '@/features/actors/detail-page'

export const Route = createFileRoute('/actors/$key')({
  // Params are part of the route match, so the loader reruns without loaderDeps.
  loader: ({ context, params }) => {
    void context.queryClient.prefetchQuery(actorDetailOptions(params.key)).catch(() => undefined)
  },
  component: ActorDetailRoute
})

function ActorDetailRoute() {
  const { key } = Route.useParams()
  return <ActorDetailPage actorKey={key} />
}
