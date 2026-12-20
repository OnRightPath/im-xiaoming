<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { dispatchCommand } from '@/kernel/protocol'
import { makeClientId } from '@/stores/threadModule'
import { useStudioStore } from '@/stores/studio'
import type { PracticeSeed } from '@/stores/stageStore'
import { t } from '@/i18n'

import GraphUpdates from '@/learning/GraphUpdates.vue'
import LearningNetworks from '@/learning/LearningNetworks.vue'
import type { BoardDraft } from '@/learning/lesson'
import { belongs, exampleInstruction, graphExplanation, scales, noteKinds, methodLabel, resultLabel } from '@/learning/networks'
import ApplicationGraph from '@/learning/ApplicationGraph.vue'
import PointNavigator from '@/learning/PointNavigator.vue'
import BackpropLab from '@/learning/BackpropLab.vue'
import ConceptGraph from '@/learning/ConceptGraph.vue'
import { diagramChanges, parseDiagram, rehearsal, readStudyNotes, noteChanges, type GraphEdit, type GraphDraft, type Network, type Relation } from '@/learning/graph'
import { Plus, Presentation, Link2, ArrowRight, Upload } from 'lucide-vue-next'

const props = defineProps<{ seed: PracticeSeed; practiceRef?: string; draft: string; canAsk: boolean; initial: string; view?: PracticeSeed['graphView']; labels: Record<string,string> }>()
const emit = defineEmits<{ practice: [topic: string]; ask: [prompt: string]; focus: [id: string, domain: boolean]; board: [draft: BoardDraft]; reviewed: [] }>()
const studio = useStudioStore()
const data = ref<Network>()
const route = computed(() => data.value?.route)
const domain = ref(props.view === 'domain')
const industry = ref(false)
const layers = ref(false)
const update = ref<GraphDraft>()
const scale = ref('component')
const parts = ref<string[]>([])
const network = ref('')
const allPoints = computed(() => ({...data.value?.domain?.mentions,...data.value?.graph.mentions}))
const position = ref<{ view: string; node: string }>()
function startUpdate() {
  // A projected task or claim points back to its primary concept. Directory
  // entries and teaching methods have no unique target, so ask the user.
  const id = layers.value ? position.value?.node ?? '' : industry.value ? '' : focusId.value
  const focus = id.startsWith('@n') ? data.value?.graph.notes?.[id.slice(2)]?.point : id
  update.value = { focus: focus && allPoints.value[focus] ? focus : '', layer: false }
}
function startReview(changes:GraphEdit[], focus=focusId.value, layer=domain.value) {
  update.value={focus,layer,changes}
}
function noteOnEdge(r:Relation){
  const id=makeClientId()
  startReview([{id,action:'note',note:{id,point:r.from,also:[r.to],edge:r.id,text:'',source:t('我的笔记')}}],r.from,false)
}
function addPart(el:HTMLSelectElement) {
  if(el.value)parts.value.push(el.value)
  el.value=''
}
const noteText = ref('')
const subject = ref('')
const chapter = ref('')
const attach = ref('')
const pendingDiagram = ref(props.initial ? undefined : props.seed.diagram)
const importing = computed(() => !!pendingDiagram.value)
const fileInput = ref<HTMLInputElement>()
const fileError = ref('')
async function importFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  if (!file) return
  input.value = ''
  fileError.value = ''
  try {
    if (file.size > 256 * 1024) throw new Error()
    const doc = JSON.parse(await file.text())
    if (doc.catalog && doc.layer === 'domain' && doc.catalog === data.value?.catalog) {
      await load('base:backprop', undefined, true)
      fileError.value = t('已打开内置的同版本学科图谱。')
      return
    }
    const graph = doc.catalog && data.value ? readStudyNotes(doc, data.value) : parseDiagram(doc, true)
    if (!graph) throw new Error()
    mode.value = ''
    edge.value = undefined
    domain.value = doc.layer === 'domain' || (doc.layer !== 'personal' && domain.value)
    previewFocus.value = graph.mentions['base:backprop'] ? 'base:backprop' : Object.keys(graph.mentions)[0]
    pendingDiagram.value = { graph, source: file.name.slice(0, 100), focus: previewFocus.value }
  } catch {
    fileError.value = t('无法读取图谱。请检查 JSON 中的节点、关系和文件大小。')
  }
}
const previewFocus = ref(props.seed.diagram?.focus ?? '')
const graph = computed(() => importing.value ? pendingDiagram.value?.graph : domain.value ? data.value?.domain : data.value?.graph)
const nodes = computed(() => graph.value?.mentions ?? {})
const edge = ref<Relation>()
const panel = ref<HTMLElement>()
const focusId = computed(() => importing.value ? previewFocus.value : route.value?.focus ?? '')
const options = computed(() => domain.value ? nodes.value : { ...nodes.value, ...data.value?.domain?.mentions })
const judgement = computed(() => data.value?.evidence?.[focusId.value])
const contrast = computed(() => data.value?.contrasts?.[focusId.value])
const selected = computed(() => nodes.value[focusId.value])
const notes = computed(() => Object.values(graph.value?.notes ?? {}).filter(n => belongs(n,focusId.value)))
const aliases = computed(() => Object.values(graph.value?.mappings ?? {}).filter(m => route.value?.members?.includes(m.left)))
const targets = computed(() => Object.values(options.value).filter(m => m.id !== selected.value?.id))
const related = computed(() => {
  const current = selected.value
  if (!current) return []
  const known = new Set([...(route.value?.members ?? []), ...(route.value?.links ?? []).flatMap(r => [r.from, r.to])])
  const normalize = (text: string) => text.normalize('NFKC').replace(/\s/g, '').toLowerCase()
  return targets.value.filter(node => !known.has(node.id) &&
    (normalize(node.name) === normalize(current.name) || normalize(node.statement) === normalize(current.statement)))
})
function compare(id: string) {
  link()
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
const source = ref(props.seed.graphDraft?.source ?? (props.seed.reflection ? '我的自查 · ' + (props.seed.reflection.source || props.seed.topic || '白板') : t('我的笔记')))
const condition = ref('')
const target = ref('')
const kind = ref('需要先理解')
const basis = ref('')
const when = ref('')
const busy = ref(false)
const error = ref('')
const recalled = ref('')
const open = ref(false)
const practicing = computed(() => mode.value === 'recall')
const drawing = computed(() => practicing.value && graph.value && selected.value
  ? rehearsal(graph.value, selected.value.id, open.value) : graph.value)
function selfCheck() {
  mode.value = 'recall'
  recalled.value = ''
  open.value = false
  if (panel.value) panel.value.scrollTop = 0
}
const predicates = ['需要先理解','可以类比','反例','有分歧','可能相关','支持','修订自','决定','取决于','属于','用于','包含','容易混淆']
const own = computed(() => selected.value && personal(selected.value.id) && !!selected.value.domain === domain.value)
const linkPersonal = ref(false)
function addNote(point: string, text: string, source: string) {
  if (!point || !text.trim() || !source.trim()) return
  const id = makeClientId()
  return load(point, { id, action: 'note', note: { id, point, text: text.trim(), source: source.trim() } }, false)
}
function inspect(r: Relation) {
  if (practicing.value || busy.value) return
  edge.value = r
  mode.value = ''
  if (panel.value) panel.value.scrollTop = 0
}
function select(id: string) {
  if (busy.value) return
  if (mode.value === 'link' && !linkPersonal.value && id !== focusId.value) { target.value = id; return }
  edge.value = undefined
  if (importing.value) { previewFocus.value = id; return }
  if (id !== focusId.value) void load(id)
}
function link(personal = false) {
  mode.value = 'link'
  linkPersonal.value = personal
  target.value = ''
  kind.value = '需要先理解'
  network.value = ''
}
function board() {
  if (!selected.value || stale.value) return
  const lesson = !edge.value && !importing.value && data.value?.lesson?.goal === focusId.value
    ? data.value?.lesson : undefined
  emit('board', {
    question: graphExplanation(nodes.value, focusId.value, edge.value),
    instruction: exampleInstruction(), lesson, seq: data.value?.seq, domain: domain.value,
  })
}

const stale = ref(false)
const revision = computed(() => studio.projected.recentEvents.find(e =>
  (e.kind === 'learn.graph.revised' || e.kind === 'learn.practice.changed' || e.kind === 'learn.episode.changed') && e.workspaceId === props.seed.workspaceId)?.seq)
let latest = revision.value ?? 0
watch(revision, seq => {
  if (!seq) return
  latest = Math.max(latest, seq)
  if (latest > (data.value?.seq ?? 0)) stale.value = true
})
function load(focus = '', change?: GraphEdit|GraphEdit[], layer = domain.value) {
  if (change) return startReview(Array.isArray(change)?change:[change],focus,layer)
  update.value=undefined
  return request(focus,layer)
}
function commit(changes:GraphEdit[],restore?:number){
  if(!update.value || stale.value || busy.value)return
  const {focus,layer}=update.value
  const first=changes.find(c=>c.note||c.mention)
  const id=first?.note?.point ?? first?.mention?.id ?? focus
  return request(id,layer,{confirmed:true,...(restore!=null?{restore}:changes.length===1?{change:changes[0]}:{changes})})
}
async function request(focus:string,layer:boolean,change?:{change?:GraphEdit;changes?:GraphEdit[];restore?:number;confirmed:boolean}) {
  if (busy.value) return
  fileError.value = ''
  busy.value = true
  error.value = ''
  try {
    const reply = await dispatchCommand<Network>('learn.graph', {
      workspaceId: props.seed.workspaceId, focus, revision: data.value?.revision ?? 0, domain: layer, auto: !data.value && props.view === 'auto',
      ...(!data.value && props.practiceRef ? { practiceRef: props.practiceRef } : {}),
      ...(change && { reviewedAt: data.value?.seq }), ...change,
    })
    if ((data.value && !stale.value) || change) mode.value = ''
    layer = reply.showDomain ?? layer
    industry.value = layers.value = false
    position.value = undefined
    if(change){
      update.value=undefined
      if(change.change?.action==='mention')freshMention.value=change.change.id
      name.value=statement.value=condition.value=chapter.value=subject.value=''
      scale.value='component'
      parts.value=[]
      source.value=t('我的笔记')
    }
    attach.value = noteText.value = ''
    if (change) pendingDiagram.value = undefined
    domain.value = layer
    edge.value = undefined
    linkPersonal.value = false
    if (panel.value) panel.value.scrollTop = 0
    data.value = reply
    stale.value = latest > reply.seq
    if (!importing.value) emit('focus', reply.route.focus, layer)
    if (props.practiceRef && !stale.value) {
      emit('reviewed')
      const src = reply.candidate
      if (src?.point && src.ref === props.practiceRef && src.kind === 'practice' &&
          !Object.values(reply.graph.notes ?? {}).some(n => n.kind === src.kind && n.ref === src.ref)) {
        const id = makeClientId()
        update.value = { source: src, focus: src.point, layer: false, changes: [
          { action: 'note', id, note: { id, point: src.point, kind: src.kind, ref: src.ref, text: '', source: '' } },
        ] }
      }
    }
    open.value = false
    recalled.value = ''
    target.value = basis.value = when.value = ''
  } catch (err) { error.value = String(err); stale.value = true }
  finally { busy.value = false }
}
function add() {
  if (attach.value) return addNote(attach.value,[statement.value,condition.value].filter(Boolean).join(' · '),source.value)
  const id=makeClientId()
  const changes:GraphEdit[]=[{ id, action:'mention', mention: { id, domain:domain.value, name:name.value.trim(), statement:statement.value.trim(),
    scale:scale.value, subject:subject.value.trim(), chapter:chapter.value.trim(), source:source.value.trim(), condition:condition.value.trim() } }]
  if(scale.value!=='component') for(const to of parts.value){
    const key=makeClientId()
    changes.push({id:key,action:'relation',relation:{id:key,network:'structure',from:id,to,kind:'包含',domain:domain.value,source:source.value.trim()}})
  }
  startReview(changes,id)
}
function connect() {
  if (!selected.value || !target.value || !kind.value.trim() || (domain.value && !linkPersonal.value && kind.value === '同指')) return
  const id = makeClientId()
  const from = linkPersonal.value ? target.value : selected.value.id
  const to = linkPersonal.value ? selected.value.id : target.value
  const scope = domain.value && !linkPersonal.value
  return load(from, kind.value === '同指' ? { id, action: 'mapping', mapping: { id, left: from, right: to, reason: basis.value } }
    : { id, action: 'relation', relation: { id, from, to, network:network.value, domain: scope, kind: kind.value.trim(), source: basis.value, condition: when.value } }, scope)
}
function remove(id: string) {
  return load(selected.value?.id, { id, action: 'withdraw' })
}
const personalTargets = computed(() => Object.values(data.value?.graph.mentions ?? {}).filter(m => !m.domain))
function saveDiagram() {
  if (!pendingDiagram.value) return
  if (pendingDiagram.value.graph.notes && data.value) {
    const changes = noteChanges(pendingDiagram.value.graph, data.value.graph, makeClientId)
    if (!changes.length) {
      fileError.value = t('这些记录已保存在个人图谱中。')
      return
    }
    if (new Blob([JSON.stringify(changes)]).size > 255 * 1024) {
      fileError.value = t('图谱过大，请拆分后导入。')
      return
    }
    return load(previewFocus.value, changes, false)
  }
  const { ids, changes } = diagramChanges(pendingDiagram.value.graph, domain.value, pendingDiagram.value.source, makeClientId)
  if (new Blob([JSON.stringify(changes)]).size > 255 * 1024) {
    fileError.value = t('图谱过大，请拆分后导入。')
    return
  }
  return load(ids.get(previewFocus.value), changes)
}
onMounted(() => load(props.initial || (domain.value ? 'base:backprop' : '')))
</script>

<template>
  <fieldset class="network" :disabled="busy">
    <div v-if="stale && !busy" class="notice">
      <p>{{ error || t('学习资料已变化，请重新核对。') }}</p>
      <button @click="load(selected?.id)">{{ t('刷新图谱') }}</button>
    </div>
    <GraphUpdates v-else-if="data && update && !stale" :data="data" :workspace="seed.workspaceId" :start="update"
      @cancel="update=undefined" @confirm="commit"/>
    <template v-else-if="route && !stale && graph">
      <nav class="toolbar">
        <div class="tabs">
          <button v-for="layer in [false,true]" :key="String(layer)" :aria-pressed="!industry && !layers && domain === layer"
            :disabled="!!pendingDiagram?.graph.notes && layer"
            @click="importing ? domain = layer : (domain !== layer || industry || layers) && load(selected?.domain ? selected.id : layer ? 'base:backprop' : '', undefined, layer)">
            {{ layer ? t('领域图谱') : t('我的知识图谱') }}
          </button>
          <button v-if="!importing && data?.domain" :aria-pressed="layers" @click="layers=true; industry=false">{{t('网络视图')}}</button>
          <button v-if="!importing && data?.applications?.length" :aria-pressed="industry"
            @click="industry = true; layers=false">{{ t('行业应用') }}</button>
        </div>
        <button v-if="!importing" class="primary" @click="startUpdate()">{{t('更新图谱')}}</button>
        <PointNavigator v-if="selected && !industry && !layers" :nodes="nodes" :focus="selected.id" @select="select" />
        <template v-if="!industry && !layers">
        <input ref="fileInput" type="file" hidden accept=".json,application/json" @change="importFile" />
        <button v-if="!importing" :title="t('导入图谱')" :aria-label="t('导入图谱')" @click="fileInput?.click()"><Upload :size="16" /></button>
        <button v-if="selected && !importing" :aria-label="mode === 'add' ? t('取消') : t('新增知识点')" @click="edge = undefined; mode = mode === 'add' ? '' : 'add'">
          <Plus v-if="mode !== 'add'" :size="16" /><span :class="{compact: mode !== 'add'}">{{ mode === 'add' ? t('取消') : t('新增知识点') }}</span>
        </button>
        </template>
      </nav>
      <p v-if="fileError" role="alert">{{ fileError }}</p>
      <LearningNetworks v-if="layers && data" :data="data" :focus="focusId" :position="position" @position="position=$event" @select="load($event,undefined,!data?.graph.mentions[$event])" />
      <ApplicationGraph v-else-if="industry && data" :domain="data.domain" :focus="focusId" :applications="data.applications" @select="load($event, undefined, true)" />
      <div v-else class="workspace" :class="{ blank: !selected }">
        <div v-if="selected && drawing" class="drawing">
          <BackpropLab v-if="practicing && selected.id === 'base:backprop'" />
          <ConceptGraph v-else :key="importing ? 'review' : practicing ? 'recall' : String(domain)" :graph="drawing" :start-depth="practicing ? 1 : undefined" :focus="selected.id" :edge="edge?.id"
            :locked="busy" :evidence="data?.evidence" @select="select" @inspect="inspect" />
          <div v-if="!practicing" class="legend">
            <span v-if="!domain"><i />{{ t('个人记录') }}</span><span><i class="domain" />{{ t('领域') }}</span>
            <span v-if="Object.keys(data?.evidence ?? {}).length"><i class="record" />{{ t('有作答记录') }}</span>
          </div>
        </div>
        <aside ref="panel">
          <form v-if="!selected || mode === 'add'" @submit.prevent="add">
            <strong>{{ !selected ? t('添加第一个知识点') : domain ? t('新增领域概念') : t('新增知识点') }}</strong>
            <select v-if="!domain && data?.domain" v-model="attach" :aria-label="t('记录到知识点')">
              <option value="">{{ t('新建知识点') }}</option>
              <optgroup :label="t('记录到知识点')">
                <option v-for="p in data.domain.mentions" :key="p.id" :value="p.id">{{ [p.subject,p.name].filter(Boolean).join(' · ') }}</option>
              </optgroup>
            </select>
            <template v-if="!attach">
              <input v-model="name" required :placeholder="t('知识点名称')" />
              <select v-model="scale" :aria-label="t('认知尺度')">
                <option v-for="(v,k) in scales" :key="k" :value="k">{{ t(v) }}</option>
              </select>
              <template v-if="scale!=='component'">
                <select :aria-label="t('选择要整合的知识点')" @change="addPart($event.target as HTMLSelectElement)">
                  <option value="">{{t('选择要整合的知识点')}}</option>
                  <option v-for="p in (domain?nodes:allPoints)" :key="p.id" :value="p.id" :disabled="parts.includes(p.id)">{{p.name}}</option>
                </select>
                <nav><button v-for="p in parts" :key="p" type="button" @click="parts=parts.filter(x=>x!==p)">{{allPoints[p]?.name}} ×</button></nav>
              </template>
              <input v-model="subject" maxlength="48" :placeholder="t('学科')" />
              <input v-model="chapter" maxlength="64" :placeholder="t('章节')" />
            </template>
            <textarea v-model="statement" required rows="3" :placeholder="attach ? t('写下理解或疑问') : t('用一句话说明这个知识点')" />
            <input v-model="condition" :placeholder="t('适用条件（可选）')" />
            <input v-model="source" required :aria-label="t('来源')" :placeholder="t('来源')" />
            <small>{{ t('保存在当前工作区。撤回后原日志仍保留。') }}</small>
            <button class="primary" :disabled="(!attach && !name.trim()) || !statement.trim() || !source.trim()">{{ t('保存到图谱') }}</button>
          </form>
          <template v-else>
            <section v-if="importing" class="review">
              <strong>{{ t('核对 {0} 个概念和 {1} 条联系', [Object.keys(nodes).length, Object.keys(graph.relations).length]) }}</strong>
              <small v-if="graph.notes">{{ t('只导入 {0} 条个人记录，沿用已有知识点。', [Object.keys(graph.notes).length]) }}</small>
              <small v-else>{{ pendingDiagram?.source }} · {{ t('同名概念保留为独立记录。') }}</small>
              <details v-if="graph.notes">
                <summary>{{ t('查看全部记录') }}</summary>
                <p v-for="n in graph.notes" :key="n.id">{{ nodes[n.point].name }} · {{ n.text }} <small>{{ n.source }}</small></p>
              </details>
              <button class="primary" @click="saveDiagram">{{ domain ? t('保存到领域图谱') : t('保存到个人图谱') }}</button>
              <button v-if="!seed.diagram" @click="pendingDiagram = undefined; load(initial, undefined, view === 'domain')">{{ t('取消') }}</button>
            </section>
            <template v-if="practicing">
              <strong>{{ selected.name }}</strong>
              <p v-if="selected.id !== 'base:backprop'">{{ selected.question || t('用自己的话解释这个概念，补出图中的关系和成立条件。') }}</p>
              <textarea v-model="recalled" rows="4" :placeholder="t('先写下自己的解释，仅本次自查')" />
              <button class="primary" @click="open = !open">{{ open ? t('收起原话') : t('对照原话和条件') }}</button>
              <template v-if="open">
                <p v-if="selected.answer && selected.id !== 'base:backprop'">{{ selected.answer }}</p>
                <div v-for="id in route.members" :key="id">
                  <p>{{ nodes[id].statement }}</p>
                  <small>{{ [nodes[id].condition, nodes[id].source].filter(Boolean).join(' · ') }}</small>
                </div>
                <p v-for="r in drawing?.relations" :key="r.id">{{ nodes[r.from].name }} → {{ r.kind }} → {{ nodes[r.to].name }} {{ r.condition }}</p>
              </template>
              <button :disabled="!recalled.trim()" @click="addNote(selected.id, recalled, t('白板推演'))">{{ t('保存我的推导') }}</button>
              <button @click="mode = ''">{{ t('回到概念') }}</button>
            </template>
            <template v-else-if="edge">
              <div class="triple">
                <button @click="select(edge.from)">{{ nodes[edge.from].name }}</button>
                <b>{{ edge.kind }} <ArrowRight :size="15" /></b>
                <button @click="select(edge.to)">{{ nodes[edge.to].name }}</button>
              </div>
              <p v-if="edge.condition">{{ edge.condition }}</p>
              <small>{{ edge.source || pendingDiagram?.source }}</small>
              <button v-if="canAsk && !importing" @click="board"><Presentation :size="16" />{{ t('白板讲解') }}</button>
              <button v-if="!importing && edge.kind!=='同指'" @click="noteOnEdge(edge)">{{t('记录对这条关系的理解')}}</button>
              <button v-if="!importing && edge.kind!=='同指' && personal(edge.id) && (!edge.domain||domain)" @click="startReview([{action:'revise',id:edge.id,relation:edge}])">{{t('修订联系')}}</button>
              <button @click="edge = undefined">{{ t('回到概念') }}</button>
              <button v-if="!importing && personal(edge.id) && (!edge.domain || domain)" @click="remove(edge.id)">{{ edge.kind === '同指' ? t('拆开') : t('撤回联系') }}</button>
            </template>
            <template v-else-if="mode === 'link'">
              <form @submit.prevent="connect">
                <strong>{{ linkPersonal ? t('从个人概念连到「{0}」', [selected.name]) : selected.name + ' →' }}</strong>
                <select v-model="target" required :aria-label="t('关联概念')">
                  <option disabled value="">{{ t('选择另一项') }}</option>
                  <option v-for="item in linkPersonal ? personalTargets : targets" :key="item.id" :value="item.id">
                    {{ item.domain ? t('领域') : t('个人') }} · {{ item.name }} · {{ item.source }}
                  </option>
                </select>
                <select v-model="network" :aria-label="t('关系网络')" @change="kind=network==='path'?'由此想到':network==='structure'?'包含':'需要先理解'">
                  <option value="">{{t('知识关系')}}</option>
                  <option v-if="!domain||linkPersonal" value="path">{{t('我的理解路径')}}</option>
                  <option value="structure">{{t('组成与展开')}}</option>
                </select>
                <input v-model.trim="kind" required maxlength="24" list="kg-predicates" :aria-label="t('关系')" :placeholder="t('填写关系动词')" />
                <datalist id="kg-predicates">
                  <option v-for="label in predicates" :key="label" :value="label" />
                  <option v-if="!domain || linkPersonal" value="同指" />
                </datalist>
                <small v-if="kind === '同指'">{{ t('合并展示两边的联系，保留各自的原话和作答。可随时拆开。') }}</small>
                <input v-else v-model="when" :placeholder="t('适用条件（可选）')" />
                <input v-model="basis" required :placeholder="t('依据或出处')" />
                <p v-if="target">{{ linkPersonal ? data?.graph.mentions[target]?.name : selected.name }} → {{ kind }} → {{ linkPersonal ? selected.name : options[target]?.name }}</p>
                <button class="primary" :disabled="!target || !kind || !basis.trim() || (kind === '同指' && domain && !linkPersonal)">{{ t('保存联系') }}</button>
                <button type="button" @click="mode = ''">{{ t('取消') }}</button>
              </form>
            </template>
            <template v-else>
              <strong>{{ selected.name }}</strong>
              <p>{{ selected.statement }}</p>
              <p v-if="importing && selected.question">{{ selected.question }} {{ selected.answer }}</p>
              <small>{{ [t(scales[selected.scale||'component']),selected.condition,selected.source].filter(Boolean).join(' · ') }}</small>
              <small v-if="!domain && selected.domain && !notes.length && !judgement">{{ t('相邻知识点，暂无个人记录。') }}</small>
              <template v-if="!importing">
                <p v-if="contrast && domain">{{ t('辨析') }} · {{ contrast }}</p>
                <p v-if="judgement">{{ t('最近一次收录的练习') }} · {{ t(labels[judgement] || judgement) }}</p>
                <nav>
                  <button @click="selfCheck"><Presentation :size="16" />{{ t('白板推演') }}</button>
                  <button v-if="canAsk" @click="board"><Presentation :size="16" />{{ t('白板讲解') }}</button>
                  <button v-if="targets.length" @click="link()"><Link2 :size="16" />{{ t('建立联系') }}</button>
                  <button v-if="domain && personalTargets.length" @click="link(true)">{{ t('关联个人概念') }}</button>
                  <button v-if="!domain && selected.domain" @click="load(selected.id, undefined, true)">{{ t('查看领域图谱') }}</button>
                </nav>
                <details v-if="notes.length" open>
                  <summary>{{ t('个人记录') }} · {{ notes.length }}</summary>
                  <div v-for="n in notes" :key="n.id" class="note">
                    <small>{{t(noteKinds[n.kind||'understanding'])}} · {{ n.source }}</small>
                    <p>{{ n.text }}</p>
                    <small v-if="n.result||n.method">{{[methodLabel(n),resultLabel(n.result)].filter(Boolean).join(' · ')}}</small>
                    <small v-for="id in n.experiences" :key="id">{{t('引用经历')}} · {{graph.notes?.[id]?.text}}</small>
                    <small v-if="n.edge">{{allPoints[n.point]?.name}} → {{graph.relations[n.edge]?.kind}} → {{allPoints[n.also?.[0]||'']?.name}}</small>
                    <button v-if="!n.ref" @click="startReview([{action:'revise',id:n.id,note:n}],selected.id,false)">{{t('修订')}}</button>
                    <button v-if="n.kind==='practice'" @click="startReview([{action:'reuse',id:n.id,allow:!n.reuse}],selected.id,false)">{{t(n.reuse?'停止图谱教学使用':'允许图谱教学使用')}}</button>
                    <button v-if="n.kind==='practice'" @click="startReview([{action:'explain',id:n.id,allow:!n.explain}],selected.id,false)">{{t(n.explain?'停止用于讲解':'允许用于讲解')}}</button>
                    <button @click="remove(n.id)">{{ t('撤回记录') }}</button>
                  </div>
                </details>
                <details>
                  <summary>{{ t('写下理解或疑问') }}</summary>
                  <textarea v-model="noteText" rows="3" :aria-label="t('写下理解或疑问')" />
                  <button :disabled="!noteText.trim()" @click="addNote(selected.id, noteText, t('我的笔记'))">{{ t('保存到个人图谱') }}</button>
                </details>
                <section v-if="route.reason" class="guide">
                  <small>{{ route.method }}</small>
                  <p>{{ route.reason }}</p>
                  <nav>
                    <button v-if="route.next" @click="select(route.next)">{{ t('查看「{0}」', [nodes[route.next].name]) }}</button>
                    <button v-if="route.practice" class="primary" @click="emit('practice', route.practice)">{{ t('练习「{0}」', [options['base:' + route.practice].name]) }}</button>
                    <button v-if="canAsk" @click="emit('ask', route.prompt)">{{ t('预览给 Agent 的问题') }}</button>
                  </nav>
                </section>
                <details v-if="route.links?.length || aliases.length">
                  <summary>{{ t('全部相邻关系') }}</summary>
                  <button v-for="r in route.links" :key="r.id" class="row" @click="inspect(r)">{{ nodes[r.from].name }} → {{ r.kind }} → {{ nodes[r.to].name }}</button>
                  <div v-for="m in aliases" :key="m.id">
                    <p>{{ nodes[m.left].name }} ≡ {{ nodes[m.right].name }} · {{ m.reason }}</p>
                    <button @click="remove(m.id)">{{ t('拆开') }}</button>
                  </div>
                </details>
                <details v-if="related.length || suggested.length">
                  <summary>{{ t('待核对的联系') }}</summary>
                  <div v-for="node in [...related,...suggested]" :key="node.id">
                    <p>{{ node.name }} · {{ node.statement }}</p>
                    <small>{{ [node.condition, node.source].filter(Boolean).join(' · ') }}</small>
                    <button @click="compare(node.id)">{{ t('核对联系') }}</button>
                  </div>
                </details>
                <details v-if="own">
                  <summary>{{ t('管理知识点') }}</summary>
                  <small>{{ t('撤回后相关联系也会停用，原日志仍保留。') }}</small>
                  <button @click="startReview([{action:'revise',id:selected.id,mention:selected}])">{{t('修订知识点')}}</button>
                  <button @click="remove(selected.id)">{{ t('撤回知识点') }}</button>
                </details>
              </template>
            </template>
          </template>
        </aside>
      </div>
    </template>
    <p v-else class="notice">{{ t('正在处理…') }}</p>
  </fieldset>
</template>

<style scoped>
.network {
  --personal: #118579; --domain: #6172d2;
  display:flex; flex-direction:column; min-width:0; min-height:0; margin:0; padding:0; border:0;
  background:var(--bg-surface); height:100%; overflow:hidden;
}
.note { padding-bottom:12px; }
.note button { font-size:12px; min-height:28px; margin-top:4px; }
.notice { overflow:auto; }
.workspace { flex:1; min-height:0; display:grid; grid-template-columns:minmax(0,1fr) clamp(288px,26vw,360px); grid-template-rows:minmax(0,1fr); }
.workspace.blank { display:block; overflow:auto; }
.blank aside { max-width:480px; margin:4vh auto; border:0; }
aside,.notice { padding:20px; }
aside,form,.guide,.review,.triple { display:flex; flex-direction:column; gap:10px; min-width:0; }
aside { border-left:1px solid var(--line); overflow:auto; overscroll-behavior:contain; }
aside > * { flex-shrink:0; }
aside strong { font-size:19px; }
nav,.tabs,.legend,.legend span,button,.triple b { display:flex; align-items:center; gap:6px; }
nav { flex-wrap:wrap; }
.toolbar { padding:10px var(--inset); border-bottom:1px solid var(--line); gap:10px; }

.tabs { gap:2px; background:var(--bg-subtle); padding:3px; border-radius:10px; }
.tabs button { border:0; background:none; color:var(--ink-secondary); }
.tabs button[aria-pressed=true] { background:var(--bg-elevated); color:var(--link-color); box-shadow:0 1px 4px #141b3621; font-weight:650; }
.drawing { min-height:0; position:relative; }
.legend { position:absolute; inset:12px auto auto 14px; font-size:12px; color:var(--ink-secondary); gap:14px; pointer-events:none; background:var(--bg-surface); }
i { display:inline-block; border-radius:50%; width:10px; height:10px; background:var(--personal); }
i.domain { background:var(--domain); }
i.record { background:none; border:3px solid var(--domain); box-sizing:border-box; }
p { margin:0; white-space:pre-wrap; overflow-wrap:anywhere; }
small, details { color:var(--ink-secondary); font-size:13px; }
summary { cursor:pointer; }
.guide,details { border-top:1px solid var(--line); }
.guide { padding-block:14px 6px; }
.review { padding-bottom:14px; border-bottom:1px solid var(--line); }
button,textarea,input,select { box-sizing:border-box; max-width:100%; min-height:38px; min-width:0; color:inherit; background:var(--bg-subtle); border:1px solid var(--line); border-radius:8px; padding:7px 10px; font:inherit; }
select,input,textarea { width:100%; font-size:14px; }
button { cursor:pointer; justify-content:center; font-size:14px; background:var(--bg-surface); overflow-wrap:anywhere; }
button:hover { background:var(--bg-hover); }
button:disabled { opacity:.5; }
.primary { background:var(--link-color); color:var(--ink-inverse); font-weight:600; }
.primary:hover { background:var(--link-hover); }
.row { margin:6px 0; width:100%; }
@media(max-width:780px) {
  .workspace { grid-template-columns:1fr; grid-template-rows:minmax(260px,52%) minmax(150px,1fr); overflow:auto; }
  aside { border-left:none; border-top:1px solid var(--line); padding:12px 16px; gap:6px; }
  .toolbar { gap:4px; padding:6px 10px; }
  .toolbar .compact { display:none; }
  .toolbar :deep(.point-nav) { order:3; }
  .toolbar button { font-size:12px; padding:5px 6px; }
  .tabs { flex:1 1 auto; justify-content:space-between; }
  .toolbar > button:first-of-type { margin-left:auto; }
  select,input,textarea { font-size:16px; }
}
</style>
