<script setup lang="ts">
import { computed,ref,watch } from 'vue'
import { t } from '@/i18n'
import type { Network, Relation } from './graph'
import { projectNetwork,views } from './networks'
import ConceptGraph from './ConceptGraph.vue'
import PointNavigator from './PointNavigator.vue'
const props = defineProps<{ data: Network; focus: string; position?: { view: string; node: string } }>()
const emit = defineEmits<{
  select: [id: string]
  position: [value: { view: string; node: string }]
}>()
const view = ref(props.position?.view ?? 'prerequisite')
const network=computed(()=>projectNetwork(props.data,view.value))
const nodes=computed(()=>network.value.mentions)
const focus = ref(props.position?.node ?? props.focus)
const selected=computed(()=>nodes.value[focus.value])
const edge=ref<Relation>()
function choose(id: string) {
  focus.value = id
  edge.value = undefined
  emit('position', { view: view.value, node: id })
}
watch(network,()=>choose(nodes.value[focus.value]?focus.value:nodes.value[props.focus]?props.focus:Object.keys(nodes.value)[0]??''),{immediate:true})
const hints:Record<string,string>={
  prerequisite:'箭头从目标指向前提。', path:'在个人图谱建立联系，选择「我的理解路径」。',
  structure:'新建图式或模型时选择要整合的知识点。', schema:'新建知识点时选择「认知图式」。',model:'新建知识点时选择「心智模型」。',
  understanding:'在知识点或连线上记录自己的理解。',reflection:'在知识点上写下疑问，核对时选择「元认知」。',
  context:'写下理解或反思时，选择要引用的经历。',
  task:'在更新图谱时选择真实任务，或将记录标为个人任务。',together:'为同一任务关联多个知识点。共用次数不代表因果或掌握。',
  teaching:'记录给过的帮助和后续表现。一次成功无法证明教法有效。',experiences:'选择已保存的经历或写下教学经验。',
}
</script>
<template>
  <div class="layers">
    <nav>
      <select v-model="view" :aria-label="t('网络视图')">
        <option v-for="(v,k) in views" :key="k" :value="k">{{t(v)}}</option>
      </select>
      <PointNavigator v-if="selected" :nodes="nodes" :focus="focus" @select="choose"/>
    </nav>
    <section v-if="selected">
      <div class="visual">
        <ConceptGraph :key="view" :graph="network" :focus="focus" :edge="edge?.id" @select="choose" @inspect="edge=$event"/>
      </div>
      <aside>
        <small v-if="hints[view]">{{ t(hints[view]) }}</small>
        <template v-if="edge">
          <button @click="choose(edge.from)">{{ nodes[edge.from].name }}</button>
          <strong>{{edge.kind}}</strong>
          <button @click="choose(edge.to)">{{ nodes[edge.to].name }}</button>
          <p>{{edge.condition}}</p><small>{{edge.source}}</small>
        </template>
        <template v-else>
          <strong>{{ selected.name }}</strong><p>{{selected.statement}}</p><small>{{selected.source}}</small>
          <button v-if="!focus.startsWith('@')" @click="emit('select',focus)">{{t('打开知识点')}}</button>
          <button v-for="r in Object.values(network.relations).filter(r=>r.from===focus||r.to===focus)" :key="r.id" @click="edge=r">
            {{r.kind}} · {{nodes[r.from===focus?r.to:r.from].name}}
          </button>
        </template>
      </aside>
    </section>
    <p v-else>{{t('此视图暂无记录。')}} {{ t(hints[view] || '可以在个人图谱中添加。') }}</p>
  </div>
</template>
<style scoped>
.layers{flex:1;min-height:0;display:flex;flex-direction:column}
nav{display:flex;flex-wrap:wrap;align-items:center;gap:8px;padding:8px 16px;border-bottom:1px solid var(--line)}
section{flex:1;min-height:0;display:grid;grid-template-columns:minmax(0,1fr) clamp(274px,26vw,350px);grid-template-rows:100%}
.visual{min-height:0}
aside{border-left:1px solid var(--line);display:flex;flex-direction:column;gap:12px;overflow:auto;padding:18px;overflow-wrap:anywhere}
small{color:var(--ink-secondary)}
button,select{font:inherit;background:var(--bg-subtle);color:inherit;min-height:38px;cursor:pointer;padding:7px 10px;border:1px solid var(--line);border-radius:8px;flex-shrink:0}
p{margin:0}.layers>p{margin:auto;padding:16px}
@media(max-width:780px){section{grid-template-columns:100%;grid-template-rows:minmax(260px,55%) minmax(140px,1fr);overflow:auto}nav{padding:6px 10px}aside{border-top:1px solid var(--line)}}
</style>
