<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { Minus, Plus, Scan, Orbit } from 'lucide-vue-next'
import { t } from '@/i18n'
import type { Graph, Relation } from './graph'
import { layout, drawArcs, type Point } from './layout'

const props = defineProps<{
  graph: Graph
  focus: string
  edge?: string
  evidence?: Record<string,string>
  locked?: boolean
  startDepth?: 1 | 2
}>()
const emit = defineEmits<{ select: [id: string]; inspect: [relation: Relation] }>()
const compact = ref(false)
const manual = ref<0 | 1 | 2 | undefined>(props.startDepth)
const local = computed(() => {
  if (manual.value !== undefined) return manual.value
  if (!compact.value && Object.keys(props.graph.mentions).length <= 16) return 0
  const connected = Object.values(props.graph.relations ?? {}).some(r => r.from === props.focus || r.to === props.focus) ||
    Object.values(props.graph.mappings ?? {}).some(m => m.left === props.focus || m.right === props.focus)
  return connected ? 1 : 0
})
const noted = computed(() => new Set(Object.values(props.graph.notes ?? {}).flatMap(n => [n.point, ...n.also ?? []])))
const canvas = ref<SVGSVGElement>()
const arrow = 'arrow-' + useId()
const model = computed(() => layout(props.graph, props.focus, local.value, compact.value))
const signature = computed(() => JSON.stringify([...model.value.vertices.keys()]))
const moved = ref(new Map<string, Point>())
const nodes = computed(() => new Map([...model.value.vertices].map(([id,p]) => [id, { ...p, ...moved.value.get(id) }])))
const arcs = computed(() => drawArcs(nodes.value, model.value.visible))
const hot = (r: Relation) => props.edge ? props.edge === r.id : r.from === props.focus || r.to === props.focus
const labels = computed(() => {
  if (!compact.value || local.value !== 1 || nodes.value.size <= 5) return arcs.value
  const visible: typeof arcs.value = []
  for (const arc of arcs.value) {
    if (!hot(arc.relation)) continue
    if (visible.some(p => Math.abs(p.y - arc.y) < 25 &&
      Math.abs(p.x - arc.x) < (p.label.length + arc.label.length) * 7 + 12)) continue
    visible.push(arc)
  }
  return visible
})
const scale = ref(1)
const offset = ref({ x: 0, y: 0 })
function fit() {
  if (!canvas.value) return
  moved.value.clear()
  const w = canvas.value.clientWidth, h = canvas.value.clientHeight
  compact.value = w > 0 && w < 520
  const { width, height } = model.value
  const k = scale.value = Math.max(.12, Math.min(1.32, w / (width || 1), (h - 52) / (height || 1)))
  offset.value = { x: (w - width * k) / 2, y: (h - 44 - height * k) / 2 }
}
function zoom(factor: number, x = (canvas.value?.clientWidth ?? 0) / 2, y = (canvas.value?.clientHeight ?? 0) / 2) {
  const k = Math.min(4, Math.max(.12, scale.value * factor))
  offset.value = { x: x + (offset.value.x - x) * k / scale.value, y: y + (offset.value.y - y) * k / scale.value }
  scale.value = k
}
function wheel(e: WheelEvent) {
  const box = canvas.value!.getBoundingClientRect()
  zoom(e.deltaY < 0 ? 1.15 : 1 / 1.15, e.clientX - box.left, e.clientY - box.top)
}
let observer: ResizeObserver | undefined
onMounted(() => {
  fit()
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(fit)
    observer.observe(canvas.value!)
  }
})
onBeforeUnmount(() => observer?.disconnect())
watch(signature, fit, { flush: 'post' })
watch([local,compact], fit, { flush: 'post' })

let drag: { pointer: number; id?: string; start: Point; origin: Point } | undefined
let dragged = false
function begin(e: PointerEvent) {
  if (e.button !== 0 || drag || props.locked) return
  const target = (e.target as Element).closest<SVGElement>('[data-node]')
  const id = target?.dataset.node
  if (!id && (e.target as Element).closest('[data-edge]')) { dragged = false; return }
  dragged = false
  drag = { pointer: e.pointerId, id, start: { x: e.clientX, y: e.clientY }, origin: id ? nodes.value.get(id)! : offset.value }
  const capture = target ?? canvas.value
  capture?.setPointerCapture?.(e.pointerId)
}
function move(e: PointerEvent) {
  if (!drag || e.pointerId !== drag.pointer) return
  const { id, start, origin } = drag
  const dx = e.clientX - start.x, dy = e.clientY - start.y
  if (!dragged && Math.hypot(dx, dy) < 4) return
  dragged = true
  if (id) moved.value.set(id, { x: origin.x + dx / scale.value, y: origin.y + dy / scale.value })
  else offset.value = { x: origin.x + dx, y: origin.y + dy }
}
function end(e: PointerEvent) {
  if (drag?.pointer === e.pointerId) drag = undefined
}
function click(e: UIEvent, id: string) {
  if (!props.locked && (!dragged || !e.detail)) emit('select', id)
}
function inspect(r: Relation) {
  if (!props.locked) emit('inspect', r)
}
function description(r: Relation) {
  return [props.graph.mentions[r.from].name, r.kind, props.graph.mentions[r.to].name, r.condition].filter(Boolean).join(' · ')
}
</script>

<template>
  <div class="map">
    <svg ref="canvas" class="surface" :aria-label="t('知识图谱')" role="group"
      @pointerdown="begin" @pointermove="move" @pointerup="end" @pointercancel="end" @lostpointercapture="end" @wheel.prevent="wheel">
      <defs>
        <marker v-for="i in [0,1]" :id="arrow + i" :key="i" viewBox="0 0 10 10" refX="9" refY="5"
          markerWidth="7" markerHeight="7" orient="auto-start-reverse">
          <path d="M0,0 L10,5 L0,10 L2,5Z" :fill="i ? 'var(--link-color)' : 'var(--wire)'" />
        </marker>
      </defs>
      <g :transform="'translate(' + offset.x + ' ' + offset.y + ') scale(' + scale + ')'">
        <g v-for="{ relation:r, path } in arcs" :key="r.id" :data-edge="r.id" class="line" :class="{ hot: hot(r) }" @click="inspect(r)">
          <path :d="path" fill="none" stroke="transparent" stroke-width="20" />
          <path :d="path" fill="none" stroke="currentColor" :stroke-width="hot(r) ? 2.1 : 1.6"
            :stroke-dasharray="['可能相关','同指','可以类比'].includes(r.kind) ? '5 5' : undefined"
            :marker-end="r.undirected ? undefined : 'url(#' + arrow + Number(hot(r)) + ')'"
            :marker-start="r.kind === '同指' ? 'url(#' + arrow + Number(hot(r)) + ')' : undefined" />
        </g>
        <g v-for="{relation:r,x,y,label} in labels" :key="'label-' + r.id" :data-edge="r.id" class="predicate"
          :class="{ hot: hot(r) }" :transform="'translate(' + x + ' ' + y + ')'" role="button" tabindex="0"
          :aria-label="description(r)" @click="inspect(r)" @keydown.enter.stop="inspect(r)" @keydown.space.prevent.stop="inspect(r)">
          <title>{{ description(r) }}</title>
          <rect :x="-label.length*7-5" y="-11" :width="label.length*14+10" height="22" rx="5" fill="var(--paper-bg)" />
          <text y="5" :font-size="compact && local ? 14 : 13">{{ label }}</text>
        </g>
        <g v-for="[id,p] in nodes" :key="id" :data-node="id" role="button" tabindex="0" class="concept"
          :class="{ domain: graph.mentions[id].domain && !noted.has(id), selected: id === focus }"
          :transform="'translate(' + p.x + ' ' + p.y + ')'" :aria-label="graph.mentions[id].name" :aria-pressed="id === focus"
          @click="click($event,id)" @keydown.enter.stop="click($event,id)" @keydown.space.prevent.stop="click($event,id)">
          <title>{{ graph.mentions[id].name }}</title>
          <circle :r="p.radius + 10" fill="transparent" />
          <circle v-if="id === focus" :r="p.radius+8" fill="currentColor" fill-opacity=".13" stroke="currentColor" />
          <circle :r="p.radius" fill="currentColor" stroke="var(--paper-bg)" stroke-width="2" />
          <circle v-if="evidence?.[id]" r="5" fill="var(--paper-bg)" />
          <text :style="{ fontSize: compact && local ? '17px' : '15px' }" :y="p.radius + 23">{{ p.title }}</text>
        </g>
      </g>
    </svg>
    <div class="controls">
      <button type="button" @click="manual = local ? 0 : 1"><Orbit :size="16" />{{ local ? t('全图') : t('只看相邻') }}</button>
      <button v-if="local && (local === 2 || model.total > nodes.size)" type="button" @click="manual = local === 1 ? 2 : 1">{{ local === 1 ? t('展开一层') : t('只看相邻') }}</button>
      <small v-if="nodes.size < model.total || arcs.length < model.links">{{ nodes.size }}/{{ model.total }} · {{ arcs.length }}/{{ model.links }}</small>
      <span />
      <button type="button" :aria-label="t('缩小')" @click="zoom(.8)"><Minus :size="17" /></button>
      <button type="button" :aria-label="t('放大')" @click="zoom(1.25)"><Plus :size="17" /></button>
      <button type="button" :aria-label="t('重置视图')" @click="fit"><Scan :size="17" /></button>
    </div>
  </div>
</template>

<style scoped>
.map {
  --paper-bg: var(--bg-surface);
  --wire: color-mix(in srgb,var(--ink-secondary) 60%,var(--bg-surface));
  position: relative; isolation: isolate; min-width: 0; height: 100%; min-height: 260px;
  background: radial-gradient(circle, color-mix(in srgb,var(--ink-secondary) 16%, transparent) .85px,transparent 1px) 0 0/19px 19px,var(--paper-bg);
}
.surface { display:block; width:100%; height:100%; touch-action:none; cursor:grab; user-select:none; }
.surface:active { cursor:grabbing }
.concept,.predicate,.line { cursor:pointer; }
.line { color:var(--wire); }
.predicate { color:var(--ink-secondary); font-size:13px; font-weight:500 }
.hot,.predicate:hover,.line:hover { color:var(--link-color); font-weight:650 }
.concept { color:var(--personal,#13887c); }
.domain { color:var(--domain,#566aca); }
text { text-anchor:middle; fill:currentColor; font-family:inherit; }
.concept text { fill:var(--ink-primary); font-size:15px; font-weight:550; paint-order:stroke; stroke:var(--paper-bg); stroke-width:6px; stroke-linejoin:round; }
.selected text,.concept:hover text { fill:var(--link-color); font-weight:700; }
.controls { display:flex; align-items:center; gap:4px; position:absolute; inset:auto 8px 8px; pointer-events:none; color:var(--ink-secondary); }
.controls span { flex:1; }
.controls button { display:inline-flex; align-items:center; justify-content:center; gap:5px; padding:0 9px; min-height:36px; min-width:36px; border-radius:9px; background:var(--paper-bg); border:1px solid var(--border-hairline); color:var(--ink-primary); font-size:13px; cursor:pointer; pointer-events:auto; }
@media(max-width:600px){ .controls small { display:none; } .controls button { padding:0 6px; } }
.controls button:hover,.controls button[aria-pressed=true] { color:var(--link-color); background:var(--bg-subtle); }
</style>
