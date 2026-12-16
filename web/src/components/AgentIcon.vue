<script setup lang="ts">
import { computed } from 'vue'
import { resolveAgentIcon } from '@/utils/agentIcons'

const props = withDefaults(
  defineProps<{
    backend?: string
    name?: string
    icon?: string
    size?: number
  }>(),
  {
    backend: '',
    name: '',
    icon: '',
    size: 16,
  },
)

const uid = `_${Math.random().toString(36).slice(2, 8)}`
const spec = computed(() => resolveAgentIcon(props.backend, props.name, props.icon))

// Prevent SVG gradient/clipPath ID collisions across inline mono AgentIcon instances.
const safeInner = computed(() => {
  if (spec.value.dataUri) return ''
  let s = spec.value.inner
  s = s.replace(/(id="|href="#)(lobe-icons-[^"]+|ai-[^"]+|[a-zA-Z0-9_-]+)(["'])/g, (_, p1, id, p3) => {
    return `${p1}${id}${uid}${p3}`
  })
  s = s.replace(/(url\(#)([^)]+)(\))/g, (_, p1, id, p3) => `${p1}${id}${uid}${p3}`)
  return s
})
</script>

<template>
  <img
    v-if="spec.dataUri"
    class="agent-brand-icon"
    :src="spec.dataUri"
    :width="size"
    :height="size"
    :alt="name || backend || 'Agent'"
    decoding="async"
    draggable="false"
  />
  <svg
    v-else
    class="agent-brand-icon"
    :class="{ mono: spec.mono }"
    :width="size"
    :height="size"
    :viewBox="spec.viewBox"
    fill="currentColor"
    :style="spec.tint ? { color: spec.tint } : undefined"
    role="img"
    :aria-label="name || backend || 'Agent'"
    v-html="safeInner"
  />
</template>

<style scoped>
.agent-brand-icon {
  display: inline-block;
  flex-shrink: 0;
  vertical-align: middle;
  color: var(--ink-primary);
  object-fit: contain;
  user-select: none;
}
.agent-brand-icon.mono {
  color: var(--ink-primary);
}
</style>
