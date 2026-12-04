import { useMemo, type CSSProperties } from 'react'

export type GradualBlurPosition = 'top' | 'bottom' | 'left' | 'right'

type GradualBlurProps = {
  position?: GradualBlurPosition
  height?: string | number
  strength?: number
  layers?: number
  tint?: string
  opacity?: number
  zIndex?: number
  className?: string
  style?: CSSProperties
}

const DIRECTIONS: Record<GradualBlurPosition, string> = {
  top: 'to top',
  bottom: 'to bottom',
  left: 'to left',
  right: 'to right'
}

const clamp01 = (value: number) => Math.min(Math.max(value, 0), 1)
const toLength = (value: string | number) => (typeof value === 'number' ? `${value}px` : value)

/**
 * Progressive edge blur inspired by React Bits' GradualBlur. Each layer carries
 * a small increment of the total blur, masked to its own slice of the edge.
 */
export function GradualBlur({
  position = 'bottom',
  height = '6rem',
  strength = 2,
  layers = 8,
  tint = 'transparent',
  opacity = 1,
  zIndex = 0,
  className = '',
  style
}: GradualBlurProps) {
  const edge = position
  const vertical = edge === 'top' || edge === 'bottom'

  const stack = useMemo(() => {
    const count = Math.min(Math.max(Math.round(layers) || 1, 1), 16)
    const maxBlur = Math.max(strength, 0) * 12
    const level = (value: number) => maxBlur * ((Math.pow(2, 4 * clamp01(value)) - 1) / 15)
    const direction = DIRECTIONS[edge]
    const steps: CSSProperties[] = []

    for (let index = 0; index < count; index++) {
      const from = level(index / count)
      const to = level((index + 1) / count)
      const radius = Math.sqrt(Math.max(to * to - from * from, 0))
      const filter = `blur(${radius.toFixed(3)}px)`
      const mask = `linear-gradient(${direction}, transparent ${((index / count) * 100).toFixed(2)}%, #000 ${(((index + 1) / count) * 100).toFixed(2)}%)`

      steps.push({
        position: 'absolute',
        inset: 0,
        borderRadius: 'inherit',
        backdropFilter: filter,
        WebkitBackdropFilter: filter,
        maskImage: mask,
        WebkitMaskImage: mask,
        opacity
      })
    }

    const stops = Array.from({ length: 9 }, (_, index) => {
      const value = index / 8
      const alpha = value * value * value * (value * (value * 6 - 15) + 10)
      return `rgba(0, 0, 0, ${alpha.toFixed(3)}) ${(value * 100).toFixed(1)}%`
    }).join(', ')
    const tintMask = `linear-gradient(${direction}, ${stops})`
    const wash: CSSProperties | null =
      tint !== 'transparent'
        ? {
            position: 'absolute',
            inset: 0,
            borderRadius: 'inherit',
            background: tint,
            maskImage: tintMask,
            WebkitMaskImage: tintMask,
            opacity
          }
        : null

    return { steps, wash }
  }, [edge, layers, opacity, strength, tint])

  const rootStyle: CSSProperties = {
    position: 'absolute',
    zIndex,
    top: edge === 'bottom' ? undefined : 0,
    bottom: edge === 'top' ? undefined : 0,
    left: edge === 'right' ? undefined : 0,
    right: edge === 'left' ? undefined : 0,
    height: vertical ? toLength(height) : undefined,
    width: vertical ? undefined : toLength(height),
    ...style
  }

  return (
    <div className={`pointer-events-none ${className}`.trim()} style={rootStyle} aria-hidden="true">
      {stack.steps.map((layer, index) => (
        <div key={index} style={layer} />
      ))}
      {stack.wash ? <div style={stack.wash} /> : null}
    </div>
  )
}
