<script setup lang="ts">
import { computed, ref } from 'vue'
import { Search } from 'lucide-vue-next'
import { t } from '@/i18n'
import type { Mention } from './graph'
const props = defineProps<{ nodes: Record<string,Mention>; focus: string }>()
const emit = defineEmits<{ select: [id: string] }>()
const current = computed(() => props.nodes[props.focus])
const all = computed(() => Object.values(props.nodes))
const subjects = computed(() => [...new Set(all.value.map(n => n.subject || ''))])
const chapters = computed(() => [...new Set(all.value.filter(n => n.subject === current.value?.subject).map(n => n.chapter || ''))])
const query = ref('')
const points = computed(() => {
  const key = query.value.trim().toLowerCase()
  if (!key) return all.value.filter(n => n.subject === current.value?.subject && n.chapter === current.value?.chapter)
  const priority = (n: Mention) => n.name.toLowerCase() === key ? 0 : n.name.toLowerCase().includes(key) ? 1 : 2
  return all.value.filter(n => [n.name, n.subject, n.chapter, n.statement].join(' ').toLowerCase().includes(key))
    .sort((a, b) => priority(a) - priority(b))
})
function change(field: 'subject'|'chapter', value: string) {
  const node = all.value.find(n => (n[field] || '') === value && (field === 'subject' || n.subject === current.value?.subject))
  if (node) choose(node.id)
}
function choose(id: string) {
  query.value = ''
  emit('select', id)
}
</script>
<template>
  <div class="point-nav">
    <template v-if="subjects.some(Boolean)">
      <select :aria-label="t('学科')" :value="current?.subject || ''" @change="change('subject', ($event.target as HTMLSelectElement).value)">
        <option v-for="s in subjects" :key="s" :value="s">{{ s || t('未分类') }}</option>
      </select>
      <select :aria-label="t('章节')" :value="current?.chapter || ''" @change="change('chapter', ($event.target as HTMLSelectElement).value)">
        <option v-for="c in chapters" :key="c" :value="c">{{ c || t('未分类') }}</option>
      </select>
    </template>
    <select :aria-label="t('当前概念')" :value="focus" @change="choose(($event.target as HTMLSelectElement).value)">
      <option v-for="p in points" :key="p.id" :value="p.id">{{ p.name }}{{ !p.subject && p.source ? ' · ' + p.source : '' }}</option>
    </select>
    <label v-if="all.length > 8" class="lookup">
      <Search :size="16" />
      <input v-model="query" type="search" :aria-label="t('查找知识点')" :placeholder="t('查找知识点')" @keydown.esc.stop="query = ''"
        @keydown.enter.prevent="points[0] && choose(points[0].id)" />
      <span v-if="query.trim()" class="hits">
        <small v-if="!points.length">{{ t('未找到知识点') }}</small>
        <button v-for="p in points.slice(0,12)" :key="p.id" type="button" @click="choose(p.id)">{{ p.name }}<small>{{ p.subject || p.source }}</small></button>
      </span>
    </label>
  </div>
</template>
<style scoped>
.point-nav {display:flex;align-items:center;gap:6px;flex:1;min-width:0;flex-wrap:wrap}
select,.lookup{box-sizing:border-box;min-width:0;max-width:100%;flex:1 1 90px;min-height:36px;border:1px solid var(--border-hairline);border-radius:8px;padding:6px;color:var(--ink-primary);background:var(--bg-surface);font:inherit;font-size:14px}
select:nth-child(2){flex-grow:1.55;flex-basis:132px}
.lookup{position:relative;display:flex;gap:5px;align-items:center;background:var(--bg-subtle);color:var(--ink-secondary);padding:4px 10px}
input{font:inherit;min-width:0;flex:1;padding:2px;border:0;background:none;color:var(--ink-primary)}
.hits{position:absolute;top:100%;right:0;z-index:5;background:var(--bg-surface);width:min(310px,78vw);max-height:36vh;overflow:auto;padding:6px;border-radius:10px;box-shadow:0 6px 28px #16335322}
.hits button{display:flex;justify-content:space-between;width:100%;text-align:left;gap:8px;padding:9px;color:var(--ink-primary);background:none;border:none;font:inherit;cursor:pointer}
.hits button:hover{background:var(--bg-subtle)}
small{color:var(--ink-secondary)}
@media(max-width:820px){.point-nav{flex-basis:100%;gap:4px}select,select:nth-child(2){flex:1 1 25%;font-size:13px;padding:4px}.lookup{flex-basis:100%;min-height:32px;font-size:16px}.hits{width:100%}}
</style>
