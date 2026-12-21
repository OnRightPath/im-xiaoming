<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t } from '@/i18n'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import type { Graph, Relation } from './graph'
import { graphExplanation } from './networks'
import ConceptGraph from './ConceptGraph.vue'

const props = defineProps<{ graph: Graph; title: string; source?: string }>()
const emit = defineEmits<{ ask: [question: string] }>()
const studio = useStudioStore()
const stage = useStageStore()
const focus = ref('')
const edge = ref<Relation>()
const node = computed(() => (focus.value ? props.graph.mentions[focus.value] : undefined))
function select(id: string) {
  focus.value = id
  edge.value = undefined
}
watch(() => props.graph, (graph) => select(Object.keys(graph.mentions ?? {})[0] ?? ''), { immediate: true })
const text = computed(() => {
  const r = edge.value
  if (!r) {
    const n = node.value
    if (!n) return ''
    return [n.subject, n.chapter, n.name, n.statement, n.condition, n.source].filter(Boolean).join(' · ')
  }
  const fromName = props.graph.mentions[r.from]?.name
  const toName = props.graph.mentions[r.to]?.name
  return [fromName, r.kind, toName, r.condition, r.source].filter(Boolean).join(' · ')
})
function ask() {
  if (!edge.value && !node.value) return
  emit('ask', graphExplanation(props.graph.mentions, focus.value, edge.value))
}
defineExpose({ ask })
function collect() {
  const thread = studio.activeThread
  if (!thread) return
  stage.practiceSeed = {
    workspaceId: thread.workspaceId,
    threadId: thread.id,
    diagram: {
      graph: props.graph,
      source: [t('白板'), props.title, props.source].filter(Boolean).join(' · ').slice(0, 120),
      focus: focus.value,
    },
  }
}
</script>

<template>
  <div class="drawing">
    <ConceptGraph v-if="focus" :graph="graph" :focus="focus" :edge="edge?.id" @select="select" @inspect="edge = $event" />
  </div>
  <div class="caption">
    <p>{{ text }}</p>
    <button class="glass-pill-btn" @click="ask">{{ t('继续追问') }}</button>
    <button v-if="studio.activeThread" class="glass-pill-btn" @click="collect">{{ t('加入知识图谱') }}</button>
  </div>
</template>

<style scoped>
.drawing { height:clamp(290px,46vh,510px); }
.caption { display:flex; flex-wrap:wrap; align-items:center; gap:8px; padding:12px 16px; border-top:1px solid var(--border-hairline); }
.caption p { flex:1 1 220px; font-size:15px; margin:0; color:var(--ink-primary); }
</style>
