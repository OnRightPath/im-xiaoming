<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t } from '@/i18n'
import ConceptGraph from './ConceptGraph.vue'
import type { Application, Graph } from './graph'

const props = defineProps<{ applications: Application[]; domain: Graph; focus: string }>()
const emit = defineEmits<{ select: [id: string] }>()

function pickInitialTask(): Application | undefined {
  return props.applications.find((a) => a.points.includes(props.focus)) ?? props.applications[0]
}

const task = ref<Application | undefined>(pickInitialTask())
watch(
  () => props.applications,
  (list) => {
    if (!task.value || !list.includes(task.value)) {
      task.value = pickInitialTask()
    }
  },
)

const industries = computed(() => [...new Set(props.applications.map((a) => a.industry))])
const tasks = computed(() => (task.value ? props.applications.filter((a) => a.industry === task.value!.industry) : []))
const graph = computed(() => {
  const g: Graph = { mentions: {}, mappings: {}, relations: {} }
  const current = task.value
  if (!current) return g
  const name = current.task
  g.mentions.task = { id: 'task', name, source: current.industry, statement: name }
  for (const id of current.points) {
    const mention = props.domain.mentions[id]
    if (!mention) continue
    g.mentions[id] = mention
    g.relations[id] = { id, from: 'task', to: id, kind: t('用到'), source: current.industry }
  }
  return g
})
const validPointIds = computed(() =>
  task.value ? task.value.points.filter((id) => Boolean(graph.value.mentions[id])) : [],
)

function change(industry: string) {
  const next = props.applications.find((a) => a.industry === industry)
  if (next) task.value = next
}
</script>
<template>
  <div v-if="task" class="applications">
    <div class="view">
      <ConceptGraph :graph="graph" :start-depth="1" focus="task" @select="$event !== 'task' && emit('select', $event)" @inspect="emit('select', $event.to)" />
    </div>
    <aside>
      <select :aria-label="t('行业')" :value="task.industry" @change="change(($event.target as HTMLSelectElement).value)">
        <option v-for="s in industries" :key="s">{{ s }}</option>
      </select>
      <select v-model="task" :aria-label="t('应用任务')">
        <option v-for="a in tasks" :key="a.task" :value="a">{{ a.task }}</option>
      </select>
      <strong>{{ t('用到的知识点') }}</strong>
      <button v-for="id in validPointIds" :key="id" type="button" @click="emit('select', id)">
        {{ graph.mentions[id]?.name }} <small>{{ graph.mentions[id]?.subject }} →</small>
      </button>
    </aside>
  </div>
</template>
<style scoped>
.applications{display:grid;flex:1;grid-template-columns:minmax(0,1fr) clamp(288px,26vw,380px);min-height:0;grid-template-rows:minmax(0,1fr)}
.view{min-height:0;min-width:0}
aside{border-left:1px solid var(--border-hairline);padding:20px;display:flex;flex-direction:column;overflow:auto;gap:10px}
strong{margin-top:12px}
select,button{display:flex;align-items:center;justify-content:space-between;gap:6px;cursor:pointer;padding:8px 12px;color:var(--ink-primary);border:1px solid var(--border-hairline);border-radius:9px;background:var(--bg-surface);font:inherit}
button:hover, select{background:var(--bg-subtle)}
small{color:var(--ink-secondary)}
@media(max-width:780px){.applications{grid-template-columns:100%;grid-template-rows:minmax(260px,52%) minmax(150px,1fr);overflow:auto}aside{border-top:1px solid var(--border-hairline);padding:12px 16px}}
</style>
