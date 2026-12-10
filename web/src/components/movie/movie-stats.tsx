import { CalendarIcon, ClockIcon, StarIcon } from 'lucide-react'

import { StatList, type StatItem } from '@/components/stat-list'

function formatRating(rating: number): string {
  return Number.isInteger(rating) ? String(rating) : rating.toFixed(1)
}

/** Movie stats strip shared by the movie detail hero and the player info. */
export function MovieStats({
  movie
}: {
  movie: {
    release_date?: string
    duration: number
    rating: number
    rating_max?: number
  }
}) {
  const stats: StatItem[] = []
  if (movie.release_date) {
    stats.push({ label: '发行日期', value: movie.release_date, icon: CalendarIcon })
  }
  if (movie.duration > 0) {
    stats.push({ label: '片长', value: `${movie.duration} 分钟`, icon: ClockIcon })
  }
  stats.push({
    label: '评分',
    value:
      movie.rating > 0
        ? movie.rating_max
          ? `${formatRating(movie.rating)} / ${movie.rating_max}`
          : formatRating(movie.rating)
        : '暂无评分',
    icon: StarIcon
  })

  return <StatList stats={stats} />
}
