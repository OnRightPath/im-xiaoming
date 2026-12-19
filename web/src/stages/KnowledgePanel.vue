<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { dispatchCommand } from '@/kernel/protocol'
import { makeClientId } from '@/stores/threadModule'
import { useStudioStore } from '@/stores/studio'
import type { PracticeSeed } from '@/stores/stageStore'
import { t } from '@/i18n'

interface Mention { id: string; name: string; statement: string; condition?: string; source: string }
interface Relation { id: string; from: string; to: string; kind: string; condition?: string; source: string }
interface Mapping { id: string; left: string; right: string; reason: string }
interface Network {
  seq: number
  revision: number
  graph: { mentions: Record<string, Mention>; mappings: Record<string, Mapping> }
  route: { focus: string; members: string[]; links: Relation[] | null; method: string; reason: string; prompt: string; next?: string; practice?: string }
}
const props = defineProps<{ seed: PracticeSeed; draft: string; canAsk: boolean; initial: string }>()
const emit = defineEmits<{ practice: [topic: string]; ask: [prompt: string]; focus: [id: string] }>()
const studio = useStudioStore()
const data = ref<Network>()
const route = computed(() => data.value?.route)
const nodes = computed(() => data.value?.graph.mentions ?? {})
const selected = computed(() => nodes.value[route.value?.focus ?? ''])
const aliases = computed(() => Object.values(data.value?.graph.mappings ?? {}).filter(m => route.value?.members.includes(m.left)))
const targets = computed(() => Object.values(nodes.value).filter(m => m.id !== selected.value?.id))
const related = computed(() => {
  const current = selected.value
  if (!current) return []
  const known = new Set([...(route.value?.members ?? []), ...(route.value?.links ?? []).flatMap(r => [r.from, r.to])])
  const normalize = (text: string) => text.normalize('NFKC').replace(/\s/g, '').toLowerCase()
  return targets.value.filter(node => !known.has(node.id) &&
    (normalize(node.name) === normalize(current.name) || normalize(node.statement) === normalize(current.statement)))
})
function compare(id: string) {
  mode.value = 'link'
  target.value = id
  kind.value = '可能相关'
}
const freshMention = ref('')
const suggested = computed(() => {
  const current = selected.value
  if (!current || !personal(current.id)) return []
  const known = new Set([...(route.value?.members ?? []), ...(route.value?.links ?? []).flatMap(r => [r.from, r.to])])
  const normalize = (text: string) => text.normalize('NFKC').replace(/\s/g, '').toLowerCase()
  const hint = normalize(freshMention.value === current.id ? props.seed.graphDraft?.related || '' : '')
  const text = normalize(current.statement)
  return targets.value.filter(node => {
    const label = normalize(node.name)
    return !known.has(node.id) && label.length >= 2 && label !== normalize(current.name)
      && (label === hint || text.includes(label) || normalize(node.statement).includes(normalize(current.name)) && normalize(current.name).length >= 2)
  }).slice(0, 3)
})
const personal = (id: string) => !id.startsWith('base:')
const mode = ref((props.seed.reflection || props.seed.graphDraft) && !props.initial ? 'add' : '')
const name = ref(props.seed.topic ?? '')
const statement = ref(props.seed.graphDraft?.statement ?? props.draft)
const source = ref(props.seed.graphDraft?.source ?? (props.seed.reflection ? '我的自查 · ' + (props.seed.reflection.source || props.seed.topic || '白板') : '我的猜想'))
const condition = ref('')
const target = ref('')
const kind = ref('需要先理解')
const basis = ref('')
const when = ref('')
const busy = ref(false)
const error = ref('')
const recalled = ref('')
const open = ref(false)
const stale = ref(false)
const revision = computed(() => studio.projected.recentEvents.find(e =>
  (e.kind === 'learn.graph.revised' || e.kind === 'learn.practice.changed') && e.workspaceId === props.seed.workspaceId)?.seq)
let latest = revision.value ?? 0
watch(revision, seq => {
  if (!seq) return
  latest = Math.max(latest, seq)
  if (latest > (data.value?.seq ?? 0)) stale.value = true
})
async function load(focus = '', change?: object) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const reply = await dispatchCommand<Network>('learn.graph', {
      workspaceId: props.seed.workspaceId, focus, revision: data.value?.revision ?? 0, change,
    })
    if ((data.value && !stale.value) || change) mode.value = ''
    data.value = reply
    stale.value = latest > reply.seq
    emit('focus', reply.route.focus)
    open.value = false
    recalled.value = ''
    target.value = basis.value = when.value = ''
  } catch (err) { error.value = String(err); stale.value = true }
  finally { busy.value = false }
}
async function add() {
  const id = makeClientId()
  await load(id, { id, action: 'mention', mention: { id, name: name.value.trim(), statement: statement.value.trim(),
    source: source.value.trim(), condition: condition.value.trim() } })
  if (!error.value) { freshMention.value = id; name.value = statement.value = condition.value = ''; source.value = '我的猜想' }
}
function connect() {
  if (!selected.value || !target.value) return
  const id = makeClientId()
  const from = selected.value.id
  const to = target.value
  return load(from, kind.value === '同指' ? { id, action: 'mapping', mapping: { id, left: from, right: to, reason: basis.value } }
    : { id, action: 'relation', relation: { id, from, to, kind: kind.value, source: basis.value, condition: when.value } })
}
function remove(id: string) {
  return load(selected.value?.id, { id, action: 'withdraw' })
}
onMounted(() => load(props.initial))
</script>

<template>
  <fieldset class="network" :disabled="busy">
    <div v-if="stale && !busy">
      <p>{{ error || t('学习资料已变化，请重新核对。') }}</p>
      <button @click="load(selected?.id)">{{ t('刷新图谱') }}</button>
    </div>
    <template v-if="route && !stale">
      <nav v-if="selected">
        <select :value="selected.id" :aria-label="t('当前概念')" @change="load(($event.target as HTMLSelectElement).value)">
          <option v-for="node in nodes" :key="node.id" :value="node.id">{{ node.name }} · {{ node.source }}</option>
        </select>
        <button @click="mode = mode === 'add' ? '' : 'add'">{{ mode === 'add' ? t('取消') : t('新增想法') }}</button>
      </nav>
      <form v-if="!selected || mode === 'add'" @submit.prevent="add">
        <strong v-if="!selected">{{ t('添加第一个想法') }}</strong>
        <input v-model="name" required :placeholder="t('名称或问题')" />
        <textarea v-model="statement" required rows="3" :placeholder="t('保留你的原话或猜想')" />
        <input v-model="condition" :placeholder="t('适用条件（可选）')" />
        <input v-model="source" required :aria-label="t('来源')" :placeholder="t('来源')" />
        <small>{{ t('只保存到本工作区的个人图谱。不会据此评价能力。撤回后原日志仍保留。') }}</small>
        <button class="primary" :disabled="!name.trim() || !statement.trim() || !source.trim()">{{ t('保存到图谱') }}</button>
      </form>
      <template v-else>
        <section class="guide">
          <strong>{{ route.method }} · {{ selected.name }}</strong>
          <p>{{ route.reason }}</p>
          <nav>
            <button v-if="route.next" @click="load(route.next)">{{ t('查看「{0}」', [nodes[route.next].name]) }}</button>
            <button v-if="route.practice" class="primary" @click="emit('practice', route.practice)">{{ t('练习「{0}」', [nodes['base:' + route.practice].name]) }}</button>
            <button v-if="canAsk" @click="emit('ask', route.prompt)">{{ t('预览给 Agent 的问题') }}</button>
          </nav>
        </section>
        <textarea v-model="recalled" rows="2" :placeholder="t('先写下自己的解释，仅本次自查')" />
        <button @click="open = !open">{{ open ? t('收起原话') : t('对照原话和条件') }}</button>
        <div v-if="open" v-for="id in route.members" :key="id" class="entry">
          <strong>{{ nodes[id].name }}</strong>
          <p>{{ nodes[id].statement }}</p>
          <small>{{ [nodes[id].condition, nodes[id].source].filter(Boolean).join(' · ') }}</small>
        </div>
        <button v-if="targets.length" @click="mode = mode === 'link' ? '' : 'link'">{{ mode === 'link' ? t('取消') : t('建立联系') }}</button>
        <form v-if="targets.length && mode === 'link'" @submit.prevent="connect">
          <strong>{{ selected.name }} →</strong>
          <select v-model="kind" :aria-label="t('关系')">
            <option v-for="label in ['需要先理解','可以类比','反例','有分歧','可能相关','支持','修订自','同指']" :key="label">{{ label }}</option>
          </select>
          <select v-model="target" required :aria-label="t('关联概念')">
            <option disabled value="">{{ t('选择另一项') }}</option>
            <option v-for="item in targets" :key="item.id" :value="item.id">{{ item.name }} · {{ item.source }}</option>
          </select>
          <small v-if="kind === '同指'">{{ t('合并展示两边的联系，保留各自的原话和作答。可随时拆开。') }}</small>
          <input v-else v-model="when" :placeholder="t('适用条件（可选）')" />
          <input v-model="basis" required :placeholder="t('依据或出处')" />
          <button class="primary" :disabled="!target || !basis.trim()">{{ t('保存联系') }}</button>
        </form>
        <article v-if="!mode" v-for="node in suggested" :key="'candidate-' + node.id">
          <p>{{ t('可能相关') }} · {{ node.name }} · {{ node.statement }}</p>
          <small>{{ node.source }}</small>
          <button @click="compare(node.id)">{{ t('核对联系') }}</button>
        </article>
        <details v-if="related.length && !mode">
          <summary>{{ t('有同名或原话相同的记录，待核对') }}</summary>
          <article v-for="node in related" :key="node.id">
            <p>{{ node.name }} · {{ node.statement }}</p>
            <small>{{ [node.condition, node.source].filter(Boolean).join(' · ') }}</small>
            <button @click="compare(node.id)">{{ t('核对联系') }}</button>
          </article>
        </details>
        <article v-for="r in route.links" :key="r.id">
          <nav><button @click="load(r.from)">{{ nodes[r.from].name }}</button> → {{ r.kind }} →
            <button @click="load(r.to)">{{ nodes[r.to].name }}</button></nav>
          <small>{{ [r.condition, r.source].filter(Boolean).join(' · ') }}</small>
          <button v-if="personal(r.id)" @click="remove(r.id)">{{ t('撤回联系') }}</button>
        </article>
        <article v-for="m in aliases" :key="m.id">
          {{ nodes[m.left].name }} ≡ {{ nodes[m.right].name }} · {{ m.reason }}
          <button @click="remove(m.id)">{{ t('拆开') }}</button>
        </article>
        <details v-if="personal(selected.id)">
          <summary>{{ t('管理这条想法') }}</summary>
          <small>{{ t('撤回后相关联系也会停用，原日志仍保留。') }}</small>
          <button @click="remove(selected.id)">{{ t('撤回想法') }}</button>
        </details>
      </template>
    </template>
  </fieldset>
</template>

<style scoped>
.network, form, .guide { display: grid; gap: 10px; min-width: 0; padding: 0; margin: 0; border: 0; }
nav { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; min-width: 0; }
nav select { flex: 1 1 150px; }
p { margin: 0; white-space: pre-wrap; }
small, details { color: var(--ink-secondary); font-size: 14px; }
summary { cursor: pointer; line-height: 44px; }
.entry, article { border-top: 1px solid var(--glass-rim-border-side); padding-top: 8px; }
.guide { background: var(--accent-soft); padding: 14px; border-radius: 16px; }
button, textarea, input, select { box-sizing: border-box; max-width: 100%; min-height: 44px; min-width: 0; color: inherit; background: var(--bg-subtle); border: 1px solid var(--glass-rim-border-side); border-radius: 12px; padding: 8px; font: inherit; }
select, input, textarea { width: 100%; font-size: 16px; }
button { cursor: pointer; font-size: 14px; background: var(--bg-hover); overflow-wrap: anywhere; }
button:hover { background: var(--bg-active); }
button:disabled { opacity: .5; }
.primary { background: var(--accent-soft); font-weight: 600; }
</style>
