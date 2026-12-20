<script setup lang="ts">
import { SlidersHorizontal, Brain, ListTree, X } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { Drill } from '@/kernel/whiteboardLesson'

defineProps<{ label: string; disabled: boolean; isStep: boolean; canPractice?: boolean; canCollect?: boolean }>()
defineEmits<{ clear: []; collect: []; practice: []; drill: [mode: Drill] }>()
</script>

<template>
  <div class="tools">
    <button v-if="label" class="label" type="button" :title="label" :aria-label="tr('取消选中「{0}」', [label])"
      @click="$emit('clear')"><span>{{ label }}</span><X :size="14" /></button>
    <button type="button" :disabled="disabled" @click="$emit('drill', 'derive')">
      <ListTree :size="15" />{{ label ? tr('讲讲这里') : isStep ? tr('展开这一步') : tr('展开讲解') }}
    </button>
    <button type="button" :disabled="disabled" @click="$emit('drill', 'example')">{{ tr('换个例子') }}</button>
    <button type="button" :disabled="disabled" @click="$emit('drill', 'verify')">{{ tr('核对图文') }}</button>
    <button type="button" :disabled="disabled" @click="$emit('drill', 'experiment')">
      <SlidersHorizontal :size="15" />{{ tr('动手验证') }}
    </button>
    <button v-if="canCollect" type="button" @click="$emit('collect')">{{ tr('加入知识图谱') }}</button>
    <button v-if="canPractice" type="button" :disabled="disabled" @click="$emit('practice')">
      <Brain :size="15" />{{ tr('我来试') }}
    </button>
  </div>
</template>

<style scoped>
.tools {
  display:flex; align-items:center; justify-content:center; flex-wrap:wrap; gap:0 8px;
  border-top:1px solid var(--glass-header-border); padding:3px 6px; flex:none;
}
button {
  display:inline-flex; align-items:center; justify-content:center; gap:5px;
  min-height:32px; padding:0 9px; font-size:12px; color:var(--accent-color);
  border-radius:var(--radius-pill); white-space:nowrap; max-width:100%;
}
button:hover:not(:disabled), .label { background:var(--glass-pill-bg) }
button:disabled { opacity:.5 }
.label { color:var(--ink-secondary); min-width:0 }
.label span { overflow:hidden; text-overflow:ellipsis; max-width:18ch }
@media (max-width:680px), (pointer:coarse) {
  .tools { padding:0 4px }
  button { min-height:44px; font-size:13px }
}
</style>
