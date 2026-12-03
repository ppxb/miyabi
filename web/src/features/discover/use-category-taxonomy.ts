import type { TagCategory, Zone } from '@/api/discover'
import { useDiscoverTags } from '@/api/discover'
import { MAIN_CATEGORY, UNSUPPORTED_CATEGORIES } from './constants'

/** Splits the main category out and resolves the selected non-main category. */
export function categorySelection(taxonomy: TagCategory[] | undefined, categoryID?: string) {
  const mainOptions = taxonomy?.find(item => item.id === MAIN_CATEGORY)?.tags ?? []
  const categories = (taxonomy ?? []).filter(
    item => item.id !== MAIN_CATEGORY && !UNSUPPORTED_CATEGORIES.has(item.id)
  )
  const selectedCategory = categories.find(item => item.id === categoryID) ?? categories[0]
  return { mainOptions, categories, selectedCategory }
}

/** Tags taxonomy for a discovery zone, with the main category split out. */
export function useCategoryTaxonomy(zone: Zone, categoryID?: string) {
  const taxonomy = useDiscoverTags(zone)
  return { taxonomy, ...categorySelection(taxonomy.data, categoryID) }
}
