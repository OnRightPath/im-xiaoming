import type { EffortChoice } from '@/components/SolarEffortSlider.vue'
import type { OptionChoice } from '@/kernel/types'

export function buildEffortChoices(options: readonly OptionChoice[] = []): EffortChoice[] {
  return options.map((option) => ({
    value: option.value,
    label: formatEffortLabel(option.value, option.name),
    title: option.description || option.name || option.value,
  }))
}

export function formatEffortLabel(value: string, fallbackName?: string): string {
  return fallbackName || value
}

export function effortColorFor(value: string): string {
  switch (value.toLowerCase()) {
    case 'none':
    case 'off':
    case 'minimal':
    case 'min':
    case 'low':
      return 'var(--effort-color-low)'
    case 'medium':
    case 'med':
    case 'normal':
      return 'var(--effort-color-mid)'
    case 'high':
      return 'var(--effort-color-high)'
    case 'xhigh':
    case 'very_high':
    case 'max':
      return 'var(--effort-color-max)'
    default:
      return 'var(--accent-color)'
  }
}

export type { EffortChoice }
