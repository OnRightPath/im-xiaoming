/**
 * Optical lens preset definitions & DOM selector matching for the Kyant Liquid Glass engine.
 */

export type KyantGlassPreset = 'login' | 'island' | 'topbar' | 'pill' | 'thumb' | 'popover' | 'card'

export interface KyantLensSpec {
  /** Kyant `vibrancy()` saturation multiplier (applied via native GPU CSS `saturate()`) */
  vibrancy: number
  /** Optical blur radius in CSS px (0 = pure crystal water lens; >0 uses native GPU `blur()`) */
  blur: number
  /** Kyant `refractionHeight`: bevel thickness in px where meniscus bends */
  refractionHeight: number
  /** Kyant `refractionAmount`: inward pixel pull strength along SDF normal */
  refractionAmount: number
  /** Kyant `depthEffect`: radial center-outward normal blend [0..1] */
  depthEffect: number
  /**
   * Kyant quadrant corner chromatic dispersion [0..1].
   * Enabled only on single-focal static/tactile heroes (`login`, `thumb`);
   * workspace multi-island surfaces use ultra-fast single-pass `feDisplacementMap` + CSS prismatic rim.
   */
  chromaticAberration: number
}

export const KYANT_PRESETS: Record<KyantGlassPreset, KyantLensSpec> = {
  // Hero login crystal card (single static focal card — full 3-channel RGB dispersion)
  login: {
    vibrancy: 1.75,
    blur: 1.0,
    refractionHeight: 26,
    refractionAmount: 42,
    depthEffect: 0.36,
    chromaticAberration: 0.95,
  },
  // Hero Lens #2: Floating Composer Island (and welcome/search slabs) — full 4-corner RGB dispersion
  island: {
    vibrancy: 1.85,
    blur: 1.35,
    refractionHeight: 24,
    refractionAmount: 40,
    depthEffect: 0.36,
    chromaticAberration: 1.05,
  },
  // Hero Lens #1: TopBar Session Context Island (and mobile center title island) — full 4-corner RGB dispersion
  topbar: {
    vibrancy: 1.88,
    blur: 1.1,
    refractionHeight: 14,
    refractionAmount: 32,
    depthEffect: 0.42,
    chromaticAberration: 1.15,
  },
  // On-demand floating pills (selection anchor / scratch toast) — fast single-pass meniscus
  pill: {
    vibrancy: 1.85,
    blur: 1.2,
    refractionHeight: 15,
    refractionAmount: 28,
    depthEffect: 0.42,
    chromaticAberration: 0,
  },
  // LiquidToggle magnifying refractive droplet thumb (tiny 30x22 focal droplet — full RGB dispersion)
  thumb: {
    vibrancy: 1.9,
    blur: 0.25,
    refractionHeight: 12,
    refractionAmount: 24,
    depthEffect: 0.48,
    chromaticAberration: 1.25,
  },
  // Floating menus, slash palette, modal dialogs (frosted optical blur + fast 1-pass SDF meniscus)
  popover: {
    vibrancy: 1.82,
    blur: 15,
    refractionHeight: 20,
    refractionAmount: 36,
    depthEffect: 0.3,
    chromaticAberration: 0,
  },
  // Detached settings islands (native GPU blur + fast 1-pass SDF meniscus)
  card: {
    vibrancy: 1.68,
    blur: 2.0,
    refractionHeight: 24,
    refractionAmount: 36,
    depthEffect: 0.28,
    chromaticAberration: 0,
  },
}

export const PRESET_SELECTORS: Array<{ preset: KyantGlassPreset; selector: string }> = [
  {
    preset: 'login',
    selector: '.login-card',
  },
  {
    preset: 'island',
    selector: '.composer-card, .agent-welcome, .crystal-island',
  },
  {
    preset: 'topbar',
    selector: '.top-context-island, .mobile-title-island',
  },
  {
    preset: 'pill',
    selector: '.anchor-pop, .scratch-toast, .queue-strip, .queue-panel',
  },
  {
    preset: 'thumb',
    selector: '.glass-switch-thumb',
  },
  // Transient menus/popovers/modals intentionally use synchronous native GPU CSS
  // `backdrop-filter: var(--glass-blur-popover)` rather than async `<feImage>` SVG filters
  // so opening never flashes for 1-3 frames while a data-URI displacement map decodes.
  // Explicit `data-kyant-glass="popover"` opt-in remains supported via `KYANT_PRESETS.popover`.
  {
    preset: 'card',
    selector: '.set-island',
  },
]

export const OBSERVE_GLASS_SELECTOR = [
  '[data-kyant-glass]',
  ...PRESET_SELECTORS.map((entry) =>
    entry.preset === 'thumb' ? '.glass-switch-thumb.is-liquid' : entry.selector,
  ),
].join(', ')

// Subtrees that stream/animate rapidly and never host SVG-refracted chrome overlays
export const SKIP_MUTATION_SUBTREE =
  '.turn-stack, .prose, .code-card, .thread-list, .wb-stage, .mon-grid, .doc-scroll, .docx-scroll, .table-scroll, .xterm, .ambient-backdrop'

export function adaptiveFilterPrefix(el: HTMLElement): string {
  if (el.classList.contains('composer-card')) return 'composer:'
  if (el.classList.contains('queue-panel')) return 'queue-panel:'
  if (el.classList.contains('queue-strip')) return 'queue-strip:'
  return ''
}

export function resolvePresetForElement(el: HTMLElement): KyantGlassPreset | null {
  const explicit = el.getAttribute('data-kyant-glass') as KyantGlassPreset | null
  if (explicit && explicit in KYANT_PRESETS) {
    return explicit
  }
  for (const entry of PRESET_SELECTORS) {
    if (el.matches(entry.selector)) {
      return entry.preset
    }
  }
  return null
}
