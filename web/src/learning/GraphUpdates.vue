<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { Check, History, ListPlus, PencilLine, X } from 'lucide-vue-next'
import { t } from '@/i18n'
import { dispatchCommand } from '@/kernel/protocol'
import { makeClientId } from '@/stores/threadModule'
import { extractErrorMessage } from '@/utils/errorMessage'
import { translateMapped } from './episode'
import type { GraphDraft, GraphEdit, GraphSource, Network, StudyNote } from './graph'
import { methodLabel, noteKinds, resultLabel, revisionItems, scales, selectedEdits } from './networks'

const props=defineProps<{data:Network; start:GraphDraft; workspace:string}>()
const emit=defineEmits<{cancel:[]; confirm:[edits:GraphEdit[],restore?:number]}>()
const page = ref(props.start.changes ? 'review' : 'choose')
const edits=ref<GraphEdit[]>(JSON.parse(JSON.stringify(props.start.changes??[])))
for(const c of edits.value){
  if(c.mention)c.mention.scale ||= 'component'
  if(c.relation)c.relation.network ||= ''
  if(c.note)c.note.kind ||= 'understanding'
}
const excluded=ref(new Set<string>())
const selected=computed(()=>selectedEdits(edits.value,excluded.value))
const editing=ref('')
function destination(c:GraphEdit){
  return c.mention?.domain || c.relation?.domain ||
    (c.action==='withdraw' && (props.data.domain?.relations?.[c.id] || props.data.domain?.mentions?.[c.id]))
}
function summary(c:GraphEdit) {
  if(c.mention) return [c.mention.name,c.mention.statement,c.mention.source].join(' · ')
  if(c.relation) {
    const r=c.relation
    return [names.value[r.from]?.name,r.kind,names.value[r.to]?.name,r.condition,r.source].filter(Boolean).join(' · ')
  }
  if(c.note){
    const n=c.note, src=sourceFor(n)
    return [names.value[n.point]?.name, n.text||src?.text,n.source,src&&date(src.at),src&&resultLabel(src.result),n.reuse&&t('允许图谱教学使用')].filter(Boolean).join(' · ')
  }
  return ''
}
const selectedIDs=computed(()=>new Set(selected.value.map(c=>c.id)))
const saved=computed(()=>revisionItems(props.data))
const experiences=computed(()=>Object.values(props.data.graph.notes??{}).filter(n=>
  ['task','teaching','practice','episode'].includes(n.kind??'')))
function cite(n:StudyNote,el:HTMLSelectElement) {
  if(!el.value)return
  n.experiences=[...n.experiences??[],el.value]
  el.value=''
}
const points=computed(()=>({...props.data.domain?.mentions,...props.data.graph.mentions}))
const names=computed(()=>({...points.value,...Object.fromEntries(edits.value.flatMap(c=>c.mention?[[c.id,c.mention]]:[]))}))
const versions=computed(()=>[...props.data.versions??[]].reverse())
const sources=ref<GraphSource[]>(props.start.source ? [props.start.source] : [])
const remaining=ref(0)
const loading=ref(false)
const problem=ref('')
const historical=ref<Network>()
const restore=ref<number>()
const diff=computed(()=>{
  if (!historical.value) return []
  const next=revisionItems(historical.value)
  return [...new Set([...next.keys(),...saved.value.keys()])].flatMap(id=>{
    const old=saved.value.get(id), value=next.get(id)
    return old===value?[]:[{id,old,value}]
  })
})
let disposed = false
onBeforeUnmount(() => { disposed = true })

const request = async <T,>(params: object, workspaceId = props.workspace, revision = props.data.revision) =>
  dispatchCommand<T>('learn.graph', {
    workspaceId,
    revision,
    ...params,
  })
async function history(seq: number) {
  if (loading.value || disposed) return
  const workspace = props.workspace
  const revision = props.data.revision
  const isCurrent = () => !disposed && props.workspace === workspace && props.data.revision === revision
  problem.value = ''
  loading.value = true
  historical.value = undefined
  try {
    const res = await request<Network>({ restore: seq, preview: true }, workspace, revision)
    if (!isCurrent()) return
    historical.value = res
    restore.value = seq
    page.value = 'restore'
  } catch (e) {
    if (isCurrent()) problem.value = extractErrorMessage(e, t('操作失败'))
  } finally {
    if (!disposed) loading.value = false
  }
}
async function materials() {
  if (loading.value || disposed) return
  const workspace = props.workspace
  const revision = props.data.revision
  const isCurrent = () => !disposed && props.workspace === workspace && props.data.revision === revision
  problem.value = ''
  loading.value = true
  try {
    const result = await request<{ materials: GraphSource[]; before: number }>(
      { materials: true, before: remaining.value },
      workspace,
      revision,
    )
    if (!isCurrent()) return
    sources.value.push(...result.materials)
    remaining.value = result.before
    page.value = 'sources'
  } catch (e) {
    if (isCurrent()) problem.value = extractErrorMessage(e, t('操作失败'))
  } finally {
    if (!disposed) loading.value = false
  }
}
const linked=(s:GraphSource)=>Object.values(props.data.graph.notes??{}).some(n=>n.ref===s.ref&&n.kind===s.kind)
const forSource=(s:GraphSource)=>edits.value.find(e=>e.note?.kind===s.kind&&e.note?.ref===s.ref)
function pick(s?:GraphSource){
  if (s && forSource(s)){
    edits.value=edits.value.filter(e=>e!==forSource(s))
    return
  }
  const id=makeClientId()
  const point=s?.point || props.start.focus || ''
  edits.value.push({action:'note',id,note:{id,point,kind:s?.kind??'understanding',ref:s?.ref,text:'',source:s?'':t('我的笔记')}})
  if(!s) page.value='review'
}
function sourceFor(n:StudyNote){
  return sources.value.find(s=>s.kind===n.kind&&s.ref===n.ref)
}
function changeKind(n:StudyNote) {
  if(n.kind!=='teaching') delete n.method
  if(n.kind!=='understanding' && n.kind!=='reflection') delete n.experiences
}
function changePoint(n:StudyNote){
  n.also=n.also?.filter(id=>id!==n.point)
}
function also(n:StudyNote,el:HTMLSelectElement) {
  if(!el.value)return
  n.also=[...n.also??[],el.value]
  el.value=''
}
function selectAll(checked:boolean){
  excluded.value=new Set(checked?[]:edits.value.map(c=>c.id))
}
function toggle(c:GraphEdit){
  if(excluded.value.has(c.id))excluded.value.delete(c.id)
  else excluded.value.add(c.id)
}
function canSubmit(c:GraphEdit){
  if(c.note) return c.note.point && (c.note.ref || c.note.text.trim() && c.note.source.trim()) &&
    (c.note.kind!=='teaching'||c.note.method?.trim()) && (c.note.also?.length??0)<=32
  if(c.mention)return c.mention.name.trim() && c.mention.statement.trim() && c.mention.source.trim()
  if(c.relation)return c.relation.kind.trim() && c.relation.source.trim() && c.relation.kind!=='同指'
  if(c.mapping)return c.mapping.reason.trim()
  return true
}
function confirm(){
  const changes=selected.value
  if (!changes.length || !changes.every(canSubmit)) return
  if(new Blob([JSON.stringify(changes)]).size>255*1024||changes.length>292){
    problem.value=t('图谱过大，请拆分后导入。')
    return
  }
  emit('confirm',changes)
}
function back(){
  problem.value=''
  if(page.value==='restore')page.value='history'
  else if(page.value==='review' && !props.start.changes && sources.value.length){
    page.value='sources'
    excluded.value.clear()
  }else emit('cancel')
}
const pageHeadings: Record<string, string> = {
  choose: '更新图谱',
  history: '版本历史',
  restore: '核对恢复内容',
  sources: '选择学习经历',
  review: '核对图谱更新',
}
const heading = computed(() => translateMapped(pageHeadings, page.value))
const labels: Record<string, string> = {
  note: '个人记录',
  mention: '知识点',
  relation: '联系',
  mapping: '确认同指',
  withdraw: '撤回',
  revise: '修订',
  reuse: '教学权限',
  explain: '讲解权限',
}
const date = (v?: string) => (v ? new Date(v).toLocaleString() : '')
function noteSourceMeta(n: StudyNote): string {
  const src = sourceFor(n)
  return [translateMapped(noteKinds, n.kind), resultLabel(src?.result), date(src?.at)].filter(Boolean).join(' · ')
}
</script>

<template>
  <div class="updates">
    <header>
      <button class="back" @click="back"><X :size="17"/>{{ t('取消') }}</button>
      <h2>{{ heading }}</h2>
      <small>{{t('当前版本')}} · {{data.revision}}</small>
    </header>
    <div class="scroll" :key="page">
      <p v-if="problem" class="warning" role="alert">{{problem}}</p>
      <small v-if="loading">{{t('正在处理…')}}</small>
      <template v-if="page==='choose'">
        <p>{{t('只有确认选中项后，才会更新当前工作区的图谱。')}}</p>
        <button class="option" @click="pick()"><PencilLine/>{{t('记录理解、反思或教学经验')}}</button>
        <button class="option" :disabled="loading" @click="materials"><ListPlus/>{{t('从已保存的练习和真实任务选择')}}</button>
        <button class="option" @click="page='history'"><History/>{{t('版本历史')}}</button>
      </template>
      <template v-if="page==='sources'">
        <p>{{t('仅引用原经历。撤回来源后，图谱中相应的记录同时停用。')}}</p>
        <p v-if="!sources.length">{{t('暂无已保存的经历。')}}</p>
        <label v-for="s in sources" :key="s.kind+s.ref" class="line">
          <input type="checkbox" :disabled="linked(s)" :checked="linked(s)||!!forSource(s)" @change="pick(s)">
          <span>{{s.text}} {{linked(s)?t('已收录'):''}}<small>{{translateMapped(noteKinds, s.kind)}} · {{date(s.at)}} · {{resultLabel(s.result)}} {{methodLabel(s)}}</small></span>
        </label>
        <button v-if="remaining" :disabled="loading" @click="materials">{{t('加载更多')}}</button>
      </template>
      <template v-if="page==='history'">
        <p>{{t('选择旧版本查看差异。恢复会创建新版本，保留已有历史。')}}</p>
        <p v-if="!versions.length">{{t('暂无图谱更新。')}}</p>
        <button v-if="versions.length" class="option" :disabled="loading" @click="history(versions[1]?.seq??0)">{{t('撤销上次更新')}}</button>
        <button v-for="v in versions" class="line" :key="v.seq" :disabled="loading||v.seq===data.revision" @click="history(v.seq)">
          <span>#{{v.seq}} · {{date(v.at)}}
            <small v-if="v.restore!=null">{{t('恢复至版本')}} {{v.restore}}</small>
            <small v-else>{{v.count}} {{t('项变更')}}</small>
          </span>
        </button>
        <button v-if="versions.length" class="line" :disabled="loading" @click="history(0)">{{t('初始状态')}}</button>
      </template>
      <template v-if="page==='restore'">
        <p>{{t('恢复至版本')}} {{restore}} · {{t('恢复后，练习在图谱中的教学使用权限关闭，已撤回的原经历保持停用。')}}</p>
        <p v-if="!diff.length">{{t('与当前图谱相同。')}}</p>
        <div v-for="row in diff" :key="row.id" class="delta">
          <p v-if="row.old" class="minus">− {{ row.old }}</p>
          <p v-if="row.value" class="plus">+ {{row.value}}</p>
        </div>
      </template>
      <template v-if="page==='review'">
        <p>{{t('核对内容、来源和去向。取消不会写入，撤回后原日志仍保留。')}}</p>
        <div v-if="edits.length>1" class="all">
          <button @click="selectAll(true)">{{t('全选')}}</button><button @click="selectAll(false)">{{t('全部取消')}}</button>
          <small>{{t('取消新节点会排除依赖它的联系。')}}</small>
        </div>
        <section v-for="c in edits" :key="c.id">
          <label class="line">
            <input type="checkbox" :checked="selectedIDs.has(c.id)" @change="toggle(c)"
              :disabled="!excluded.has(c.id)&&!selectedIDs.has(c.id)">
            {{translateMapped(labels, c.action)}} · {{t(destination(c)?'领域图谱':'我的知识图谱')}}
          </label>
          <small v-if="saved.has(c.id)">{{saved.get(c.id)}}</small>
          <button v-if="edits.length>4" class="summary" :aria-expanded="editing===c.id" :disabled="!selectedIDs.has(c.id)"
            @click="editing=editing===c.id?'':c.id">
            <span>{{summary(c)}}</span><small>{{t(editing===c.id?'收起':'编辑')}}</small>
          </button>
          <template v-if="selectedIDs.has(c.id) && (edits.length<=4 || editing===c.id)">
            <template v-if="c.mention">
              <input v-model.trim="c.mention.name" :aria-label="t('知识点名称')">
              <select v-model="c.mention.scale" :aria-label="t('认知尺度')">
                <option v-for="(v,k) in scales" :key="k" :value="k">{{t(v)}}</option>
              </select>
              <textarea v-model="c.mention.statement" rows="2" :aria-label="t('说明')"/>
              <div class="columns">
                <input v-model.trim="c.mention.subject" :placeholder="t('学科')" maxlength="48">
                <input v-model.trim="c.mention.chapter" :placeholder="t('章节')" maxlength="64">
              </div>
              <input v-model.trim="c.mention.condition" :placeholder="t('适用条件（可选）')">
              <input v-model.trim="c.mention.source" :aria-label="t('来源')">
              <small v-if="c.mention.question">{{c.mention.question}} {{c.mention.answer}}</small>
            </template>
            <template v-if="c.note">
              <template v-if="c.note.ref">
                <strong>{{sourceFor(c.note)?.text}}</strong>
                <small>{{noteSourceMeta(c.note)}}</small>
              </template>
              <select v-else v-model="c.note.kind" :aria-label="t('记录类型')" @change="changeKind(c.note)">
                <option v-for="k in ['understanding','reflection','teaching','task']" :key="k" :value="k">{{t(noteKinds[k])}}</option>
              </select>
              <p v-if="c.note.edge">{{t('关联关系')}} · {{(data.graph.relations[c.note.edge]||data.domain.relations[c.note.edge])?.kind}}</p>
              <select v-model="c.note.point" :aria-label="t('记录到知识点')" :disabled="!!c.note.edge||c.note.kind==='practice'" @change="changePoint(c.note)">
                <option value="" disabled>{{t('请选择知识点')}}</option>
                <option v-for="p in points" :key="p.id" :value="p.id">{{[p.name,p.subject].filter(Boolean).join(' · ')}}</option>
              </select>
              <div v-if="c.note.also?.length" class="all">
                <button v-for="id in c.note.also" :key="id" :disabled="!!c.note.edge" @click="c.note.also=c.note.also?.filter(p=>p!==id)">{{points[id]?.name}} {{c.note.edge?'':'×'}}</button>
              </div>
              <select v-if="!c.note.edge && (c.note.also?.length??0)<32" :aria-label="t('关联更多知识点')" @change="also(c.note,$event.target as HTMLSelectElement)">
                <option value="">{{t('关联更多知识点')}}</option>
                <option v-for="p in points" :key="p.id" :value="p.id" :disabled="p.id===c.note.point||c.note.also?.includes(p.id)">{{p.name}}</option>
              </select>
              <template v-if="experiences.length && ['understanding','reflection'].includes(c.note.kind??'')">
                <div v-if="c.note.experiences?.length" class="all">
                  <button v-for="id in c.note.experiences" :key="id"
                    @click="c.note.experiences=c.note.experiences?.filter(k=>k!==id)">{{data.graph.notes?.[id]?.text}} ×</button>
                </div>
                <select v-if="(c.note.experiences?.length??0)<32" :aria-label="t('引用经历')" @change="cite(c.note,$event.target as HTMLSelectElement)">
                  <option value="">{{t('引用经历（可选）')}}</option>
                  <option v-for="e in experiences" :key="e.id" :value="e.id" :disabled="c.note.experiences?.includes(e.id)||e.id===c.note.id">{{e.text}} · {{e.source}}</option>
                </select>
              </template>
              <template v-if="!c.note.ref">
                <input v-if="c.note.kind==='teaching'" v-model.trim="c.note.method" :placeholder="t('实际用过的教法')">
                <textarea v-model="c.note.text" :placeholder="t('保留你的原话或猜想')" rows="2"/>
                <input v-model.trim="c.note.source" :aria-label="t('来源')">
              </template>
              <label v-if="c.note.kind==='practice'" class="consent"><input type="checkbox" v-model="c.note.reuse">{{t('允许图谱教学使用')}}</label>
            </template>
            <template v-if="c.relation">
              <strong>{{names[c.relation.from]?.name}} → {{names[c.relation.to]?.name}}</strong>
              <select v-model="c.relation.network" :aria-label="t('关系网络')">
                <option value="">{{ t('知识关系') }}</option>
                <option v-if="!c.relation.domain" value="path">{{t('我的理解路径')}}</option>
                <option value="structure">{{t('组成与展开')}}</option>
              </select>
              <input v-model.trim="c.relation.kind" :aria-label="t('关系')" maxlength="24">
              <input v-model.trim="c.relation.condition" :placeholder="t('适用条件（可选）')">
              <input v-model.trim="c.relation.source" :aria-label="t('来源')">
            </template>
            <template v-if="c.mapping">
              <strong>{{names[c.mapping.left]?.name}} ↔ {{names[c.mapping.right]?.name}}</strong>
              <input v-model.trim="c.mapping.reason" :aria-label="t('依据或出处')">
            </template>
            <p v-if="c.action==='reuse'">{{t(c.allow?'允许图谱教学使用':'停止图谱教学使用')}}</p>
            <small v-if="c.action==='reuse'||c.note?.kind==='practice'">{{ t('只用于选择先修练习。不会据此判定长期掌握，也不会把作答发给 Agent。') }}</small>
            <template v-if="c.action==='explain'">
              <p>{{t(c.allow?'允许用于讲解':'停止用于讲解')}}</p>
              <small>{{t('仅在此工作区调整白板和练习的讲解步骤。发送前可核对问题，作答记录不会自动发给 Agent。')}}</small>
            </template>
            <p v-if="c.action==='withdraw'">{{t('撤回此项，同时停用依赖它的联系和记录。')}}</p>
          </template>
        </section>
      </template>
    </div>
    <footer v-if="page==='review'||page==='sources'||page==='restore'">
      <template v-if="page==='review'">
        <small>{{selected.length}} / {{edits.length}} {{t('项变更')}}</small>
        <button class="primary" :disabled="!selected.length||!selected.every(canSubmit)" @click="confirm"><Check :size="16"/>{{t('确认更新')}}</button>
      </template>
      <button v-if="page==='sources'" class="primary" :disabled="!edits.length||loading" @click="page='review'">{{t('核对选中项')}} · {{edits.length}}</button>
      <button v-if="page==='restore'" class="primary" :disabled="!diff.length" @click="emit('confirm',[],restore)">{{t('确认恢复')}}</button>
    </footer>
  </div>
</template>

<style scoped>
.updates{height:100%;min-height:0;display:flex;flex-direction:column;box-sizing:border-box;width:min(100%,820px);margin:auto;color:var(--ink-primary)}
header,footer,.all,.columns,.consent,.back,.primary{display:flex;gap:10px;align-items:center}
header,footer{justify-content:space-between;padding:12px 16px}
header{border-bottom:1px solid var(--line)}
footer{border-top:1px solid var(--line);justify-content:flex-end}
h2{font-size:18px;margin:0}.scroll{min-height:0;overflow:auto;padding:14px 18px;flex:1;overflow-wrap:anywhere}
p{margin:6px 0 12px}
input,textarea,select,button{font:inherit;font-size:14px;padding:9px 12px;box-sizing:border-box;min-width:0;max-width:100%;color:inherit;border:1px solid var(--line);border-radius:8px;background:var(--bg-surface)}
select,button,label{cursor:pointer}
button:hover{background:var(--bg-hover)}button:disabled{opacity:.55;cursor:default}
input[type=checkbox]{width:18px;height:18px;accent-color:var(--link-color);flex-shrink:0;margin:0}
input:not([type=checkbox]),select,textarea{width:100%;font-size:16px}
small{font-size:13px;color:var(--ink-secondary);display:block}
.summary{display:flex;gap:12px;align-items:center;text-align:left;justify-content:space-between;white-space:normal;overflow-wrap:anywhere}
.summary small{flex:none;color:var(--link-color)}
section{display:grid;grid-template-columns:minmax(0,1fr);gap:9px;padding-bottom:16px}
.option,.line{display:flex;align-items:center;gap:12px;text-align:left;padding:14px 0;width:100%;border:0;border-radius:0;border-top:1px solid var(--line);font-size:16px}
.option svg,.plus{color:var(--link-color)}.minus,.warning{color:var(--ink-secondary)}
.primary{background:var(--link-color);color:var(--ink-inverse);font-weight:600}
.primary:hover{background:var(--link-hover)}.all{flex-wrap:wrap;margin-bottom:8px}
.delta{border-top:1px solid var(--line);padding:8px}
@media(max-width:540px){header small{display:none}header,footer,.scroll{padding:10px}h2{font-size:16px}}
</style>
