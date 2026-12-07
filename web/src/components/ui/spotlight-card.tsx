/*
 * Spotlight Card adapted from React Bits
 * https://reactbits.dev/components/spotlight-card
 * Copyright (c) 2026 David Haz
 * Licensed under MIT + Commons Clause License Condition v1.0.
 */
import {
  useEffect,
  useRef,
  type ComponentPropsWithoutRef,
  type CSSProperties,
  type ReactNode
} from 'react'

import './spotlight-card.css'

type SpotlightTheme = 'dark' | 'light'
type SpotlightShape = 'circle' | 'beam'

const THEMES = {
  dark: {
    surface: '#111111',
    border: 'rgba(255, 255, 255, 0.08)',
    shadow: '0 24px 48px -24px rgba(0, 0, 0, 0.6)',
    light: '#ffffff',
    fill: 1,
    edge: 1
  },
  light: {
    surface: '#ffffff',
    border: 'rgba(24, 24, 27, 0.1)',
    shadow: '0 1px 2px rgba(24, 24, 27, 0.04), 0 18px 40px -20px rgba(24, 24, 27, 0.16)',
    light: '#18181b',
    fill: 0.28,
    edge: 0.7
  }
} satisfies Record<SpotlightTheme, Record<string, string | number>>

const NOISE =
  "url(\"data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='160' height='160'%3E%3Cfilter id='n'%3E%3CfeTurbulence type='fractalNoise' baseFrequency='0.85' numOctaves='2' stitchTiles='stitch'/%3E%3CfeColorMatrix type='saturate' values='0'/%3E%3C/filter%3E%3Crect width='100%25' height='100%25' filter='url(%23n)'/%3E%3C/svg%3E\")"

const clamp = (value: number, min: number, max: number) => Math.min(max, Math.max(min, value))

const falloff = (color: string, softness: number) => {
  const soft = clamp(softness, 0, 1)
  const core = (1 - soft) ** 1.5 * 0.85
  const stop = (alpha: number, at: number) =>
    `color-mix(in srgb, ${color} ${(alpha * 100).toFixed(2)}%, transparent) ${(at * 100).toFixed(2)}%`
  const list = [stop(1, 0)]
  for (let i = 0; i <= 14; i++) {
    const t = core + ((1 - core) * i) / 14
    const g = (t - core) / (1 - core)
    const smooth = 1 - g * g * (3 - 2 * g)
    const glow = Math.exp(-4.6 * g * g) * (1 - g ** 6)
    list.push(stop(smooth + (glow - smooth) * soft, t))
  }
  return list.join(', ')
}

type SpotlightSettings = {
  shape: SpotlightShape
  fill: string
  edge: string
  size: number
  intensity: number
  borderGlow: number
  proximity: number
  smoothing: number
  ambient: boolean
  flare: boolean
  grain: number
}

type PointerState = { x: number; y: number; active: boolean }

type SpotlightController = {
  root: HTMLElement
  markWake: () => void
  measure: () => DOMRect
  step: (now: number, pointer: PointerState) => boolean
  wantsPointer: (target: EventTarget | null, pointer: PointerState) => boolean
  setVisible: (visible: boolean) => void
  pointerDown: (event: PointerEvent) => void
  pointerUp: (event: PointerEvent) => boolean
  focusIn: (target: Element) => void
  focusOut: (related: EventTarget | null) => boolean
  hasPresence: () => boolean
}

const pointerGap = (x: number, y: number, box: DOMRect) =>
  Math.hypot(Math.max(box.left - x, 0, x - box.right), Math.max(box.top - y, 0, y - box.bottom))

// One pointer/scroll listener set and one IntersectionObserver serve every
// mounted card. A single RAF drives only the cards near the pointer; rects are
// cached and refreshed on scroll, resize and registration.
class SpotlightManager {
  private readonly controllers = new Set<SpotlightController>()
  private readonly byRoot = new Map<Element, SpotlightController>()
  private readonly active = new Set<SpotlightController>()
  private readonly pointer: PointerState = { x: 0, y: 0, active: false }
  private cleanups: Array<() => void> = []
  private observer: IntersectionObserver | null = null
  private rectsDirty = true
  private raf = 0

  register(controller: SpotlightController) {
    this.controllers.add(controller)
    this.byRoot.set(controller.root, controller)
    this.observer ??= new IntersectionObserver(entries => {
      for (const entry of entries) {
        const target = this.byRoot.get(entry.target)
        if (!target) continue
        target.setVisible(entry.isIntersecting)
        if (entry.isIntersecting) this.wake(target)
      }
    })
    this.observer.observe(controller.root)
    this.listen()
    this.rectsDirty = true
    this.wake(controller)
    return () => {
      this.controllers.delete(controller)
      this.byRoot.delete(controller.root)
      this.active.delete(controller)
      this.observer?.unobserve(controller.root)
      this.rectsDirty = true
      if (this.controllers.size === 0) this.stop()
    }
  }

  wake(controller: SpotlightController) {
    if (this.active.has(controller)) return
    if (!this.rectsDirty) controller.measure()
    controller.markWake()
    this.active.add(controller)
    this.schedule()
  }

  private listen() {
    if (this.cleanups.length > 0) return
    const onMove = (event: PointerEvent) => {
      this.pointer.x = event.clientX
      this.pointer.y = event.clientY
      this.pointer.active = true
      const dirty = this.rectsDirty
      for (const controller of this.controllers) {
        if (dirty || controller.wantsPointer(event.target, this.pointer)) {
          this.wake(controller)
        }
      }
    }
    const onOut = (event: PointerEvent) => {
      if (event.relatedTarget) return
      this.pointer.active = false
      for (const controller of this.controllers) this.wake(controller)
    }
    const onDown = (event: PointerEvent) => {
      this.pointer.x = event.clientX
      this.pointer.y = event.clientY
      this.pointer.active = true
      const controller = this.controllerFor(event.target)
      if (!controller) return
      controller.pointerDown(event)
      this.wake(controller)
    }
    const onUp = (event: PointerEvent) => {
      if (event.pointerType !== 'mouse') this.pointer.active = false
      for (const controller of this.controllers) {
        if (controller.pointerUp(event)) this.wake(controller)
      }
    }
    const onFocusIn = (event: FocusEvent) => {
      const controller = this.controllerFor(event.target)
      if (!controller) return
      if (!(event.target instanceof Element) || !event.target.matches(':focus-visible')) return
      controller.focusIn(event.target)
      this.wake(controller)
    }
    const onFocusOut = (event: FocusEvent) => {
      const controller = this.controllerFor(event.target)
      if (!controller) return
      if (controller.focusOut(event.relatedTarget)) this.wake(controller)
    }
    const onScroll = () => {
      this.rectsDirty = true
      for (const controller of this.controllers) {
        if (this.pointer.active || controller.hasPresence()) this.wake(controller)
      }
    }
    const onResize = () => {
      this.rectsDirty = true
      if (this.active.size > 0) this.schedule()
    }
    window.addEventListener('pointermove', onMove)
    window.addEventListener('pointerup', onUp)
    window.addEventListener('pointercancel', onUp)
    window.addEventListener('scroll', onScroll, { capture: true, passive: true })
    window.addEventListener('resize', onResize)
    document.addEventListener('pointerout', onOut)
    document.addEventListener('pointerdown', onDown)
    document.addEventListener('focusin', onFocusIn)
    document.addEventListener('focusout', onFocusOut)
    this.cleanups = [
      () => window.removeEventListener('pointermove', onMove),
      () => window.removeEventListener('pointerup', onUp),
      () => window.removeEventListener('pointercancel', onUp),
      () => window.removeEventListener('scroll', onScroll, { capture: true }),
      () => window.removeEventListener('resize', onResize),
      () => document.removeEventListener('pointerout', onOut),
      () => document.removeEventListener('pointerdown', onDown),
      () => document.removeEventListener('focusin', onFocusIn),
      () => document.removeEventListener('focusout', onFocusOut)
    ]
  }

  private controllerFor(target: EventTarget | null) {
    if (!(target instanceof Element)) return null
    const root = target.closest('.spotlight-card')
    return root ? (this.byRoot.get(root) ?? null) : null
  }

  private schedule() {
    if (this.raf) return
    this.raf = requestAnimationFrame(this.tick)
  }

  private tick = (now: number) => {
    this.raf = 0
    if (this.active.size === 0) return
    if (this.rectsDirty) {
      for (const controller of this.controllers) controller.measure()
      this.rectsDirty = false
    }
    const next: SpotlightController[] = []
    for (const controller of this.active) {
      if (controller.step(now, this.pointer)) next.push(controller)
    }
    this.active.clear()
    for (const controller of next) this.active.add(controller)
    if (this.active.size > 0) this.schedule()
  }

  private stop() {
    for (const cleanup of this.cleanups) cleanup()
    this.cleanups = []
    this.observer?.disconnect()
    this.observer = null
    if (this.raf) cancelAnimationFrame(this.raf)
    this.raf = 0
    this.active.clear()
    this.pointer.active = false
    this.rectsDirty = true
  }
}

const spotlightManager = new SpotlightManager()

export type SpotlightCardProps = Omit<ComponentPropsWithoutRef<'div'>, 'children'> & {
  children?: ReactNode
  spotlightColor?: string
  intensity?: number
  spotlightSize?: number
  softness?: number
  shape?: SpotlightShape
  borderGlow?: number
  proximity?: number
  smoothing?: number
  ambient?: boolean
  flare?: boolean
  grain?: number
  theme?: SpotlightTheme
}

export function SpotlightCard({
  children,
  className = '',
  style,
  spotlightColor,
  intensity = 0.15,
  spotlightSize = 240,
  softness = 0.7,
  shape = 'circle',
  borderGlow = 0.6,
  proximity = 80,
  smoothing = 0.3,
  ambient = false,
  flare = true,
  grain = 0,
  theme = 'dark',
  ...rest
}: SpotlightCardProps) {
  const rootRef = useRef<HTMLDivElement>(null)
  const lightRef = useRef<HTMLSpanElement>(null)
  const grainRef = useRef<HTMLSpanElement>(null)
  const edgeRef = useRef<HTMLSpanElement>(null)
  const wakeRef = useRef<(() => void) | null>(null)
  const palette = THEMES[theme] ?? THEMES.dark
  const color = spotlightColor ?? palette.light
  const form: SpotlightShape = shape === 'beam' ? 'beam' : 'circle'
  const settings: SpotlightSettings = {
    shape: form,
    fill: falloff(color, softness),
    edge: falloff(color, 1),
    size: Math.max(20, spotlightSize),
    intensity: clamp(intensity, 0, 1) * Number(palette.fill),
    borderGlow: clamp(borderGlow, 0, 1) * Number(palette.edge),
    proximity: Math.max(0, proximity),
    smoothing: clamp(smoothing, 0, 1),
    ambient,
    flare,
    grain: clamp(grain, 0, 1)
  }
  const settingsRef = useRef(settings)

  useEffect(() => {
    settingsRef.current = settings
  })

  // Wake only when a visual setting changes, not after every render.
  useEffect(() => {
    wakeRef.current?.()
  }, [
    form,
    color,
    intensity,
    spotlightSize,
    softness,
    borderGlow,
    proximity,
    smoothing,
    ambient,
    flare,
    grain,
    theme
  ])

  useEffect(() => {
    const root = rootRef.current
    const light = lightRef.current
    const noise = grainRef.current
    const edge = edgeRef.current
    if (!root || !light || !noise || !edge) return undefined

    const reduce = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false
    const state = {
      x: 0,
      y: 0,
      presence: 0,
      flare: 0,
      time: Math.random() * 60,
      pressed: false,
      visible: true
    }
    const drawn = { light: '', edge: '', noise: '' }
    let focus: Element | null = null
    let rect: DOMRect | null = null
    let last = 0

    const gradient = (s: SpotlightSettings, size: number, x: number, y: number, stops: string) => {
      if (s.shape === 'beam') {
        const reach = Math.max(size * 0.6, y + size * 0.55)
        return `radial-gradient(${(size * 0.55).toFixed(1)}px ${reach.toFixed(1)}px at ${x.toFixed(1)}px 0px, ${stops})`
      }
      return `radial-gradient(circle ${size.toFixed(1)}px at ${x.toFixed(1)}px ${y.toFixed(1)}px, ${stops})`
    }

    const paint = (s: SpotlightSettings) => {
      const size = s.size * (1 + 0.2 * state.flare)
      const boost = 1 + 0.7 * state.flare
      const fill = gradient(s, size, state.x, state.y, s.fill)
      const rim = gradient(s, size * 0.6, state.x, s.shape === 'beam' ? 0 : state.y, s.edge)
      if (fill !== drawn.light) {
        drawn.light = fill
        light.style.background = fill
      }
      if (rim !== drawn.edge) {
        drawn.edge = rim
        edge.style.background = rim
      }
      light.style.opacity = String(Math.min(1, state.presence * s.intensity * boost))
      edge.style.opacity = String(Math.min(1, state.presence * s.borderGlow * boost))
      const grainy =
        s.grain > 0 ? gradient(s, size, state.x, state.y, '#000 0%, transparent 100%') : 'none'
      if (grainy !== drawn.noise) {
        drawn.noise = grainy
        noise.style.webkitMaskImage = grainy
        noise.style.maskImage = grainy
      }
      noise.style.opacity = String(state.presence * s.grain)
    }

    const measure = () => {
      rect = root.getBoundingClientRect()
      return rect
    }

    const step = (now: number, pointer: PointerState) => {
      const box = rect ?? measure()
      const s = settingsRef.current
      const dt = Math.min(0.05, Math.max(0.001, (now - last) / 1000))
      last = now
      let tx = state.x
      let ty = state.y
      let target = 0
      if (focus && root.contains(focus)) {
        const focusBox = focus.getBoundingClientRect()
        tx = focusBox.left + focusBox.width / 2 - box.left
        ty = focusBox.top + focusBox.height / 2 - box.top
        target = 1
      } else if (pointer.active) {
        tx = pointer.x - box.left
        ty = pointer.y - box.top
        if (pointerGap(pointer.x, pointer.y, box) === 0) target = 1
        else if (s.proximity > 0) {
          target = Math.max(0, 1 - pointerGap(pointer.x, pointer.y, box) / s.proximity) ** 2
        }
      }
      if (target < 0.6 && s.ambient && state.visible) {
        if (!reduce) state.time += dt
        const drift = 0.6 - target
        tx += (box.width * (0.5 + 0.34 * Math.sin(state.time * 0.43)) - tx) * (drift / 0.6)
        ty += (box.height * (0.5 + 0.3 * Math.sin(state.time * 0.61 + 1.3)) - ty) * (drift / 0.6)
        target = 0.6
      }
      if (state.presence < 0.02 && target > 0 && !s.ambient) {
        state.x = tx
        state.y = ty
      }
      const follow =
        reduce || s.smoothing === 0 ? 1 : 1 - Math.exp(-dt / (0.015 + s.smoothing * 0.22))
      state.x += (tx - state.x) * follow
      state.y += (ty - state.y) * follow
      const fade = reduce ? 1 : 1 - Math.exp(-dt / (target > state.presence ? 0.1 : 0.32))
      state.presence += (target - state.presence) * fade
      if (Math.abs(target - state.presence) < 0.002) state.presence = target
      const press = state.pressed && s.flare && !reduce ? 1 : 0
      state.flare += (press - state.flare) * (1 - Math.exp(-dt / (press ? 0.05 : 0.28)))
      if (Math.abs(press - state.flare) < 0.002) state.flare = press
      paint(s)
      if (!s.ambient && state.presence === 0 && state.flare === 0 && !focus) return false
      const moving = Math.abs(tx - state.x) > 0.1 || Math.abs(ty - state.y) > 0.1
      const settled = !moving && state.presence === target && state.flare === press
      return !settled || (s.ambient && state.visible && !reduce)
    }

    const controller: SpotlightController = {
      root,
      markWake() {
        last = performance.now()
      },
      measure,
      step,
      wantsPointer(target, pointer) {
        if (state.presence > 0) return true
        if (target instanceof Node && root.contains(target)) return true
        const proximity = settingsRef.current.proximity
        if (proximity <= 0) return false
        if (!rect) return true
        return pointerGap(pointer.x, pointer.y, rect) <= proximity
      },
      setVisible(visible) {
        state.visible = visible
      },
      pointerDown() {
        state.pressed = true
      },
      pointerUp(event) {
        if (!state.pressed && event.pointerType === 'mouse') return false
        state.pressed = false
        return true
      },
      focusIn(target) {
        focus = target
      },
      focusOut(related) {
        if (root.contains(related as Node)) return false
        focus = null
        return true
      },
      hasPresence() {
        return state.presence > 0
      }
    }

    const unregister = spotlightManager.register(controller)
    wakeRef.current = () => spotlightManager.wake(controller)
    return () => {
      unregister()
      wakeRef.current = null
    }
  }, [])

  return (
    <div
      ref={rootRef}
      className={`spotlight-card${className ? ` ${className}` : ''}`}
      style={
        {
          '--spotlight-card-surface': palette.surface,
          '--spotlight-card-border': palette.border,
          '--spotlight-card-shadow': palette.shadow,
          ...style
        } as CSSProperties
      }
      {...rest}
    >
      <span ref={lightRef} className="spotlight-card__light" aria-hidden="true" />
      <span
        ref={grainRef}
        className="spotlight-card__grain"
        style={{ backgroundImage: NOISE }}
        aria-hidden="true"
      />
      {children}
      <span className="spotlight-card__border" aria-hidden="true" />
      <span ref={edgeRef} className="spotlight-card__edge" aria-hidden="true" />
    </div>
  )
}
