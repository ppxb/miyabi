import { useEffect, useState } from 'react'

/** Returns `value` once it has stayed unchanged for `delay` ms. */
export function useDebounced(value: string, delay: number) {
  const [debounced, setDebounced] = useState(value)
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), delay)
    return () => clearTimeout(timer)
  }, [value, delay])
  return debounced
}
