<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, ref } from 'vue'
import { ChevronRight, Search, Sparkles, Trash2 } from 'lucide-vue-next'

export interface SkillItem {
  name: string
  content: string
}

const props = defineProps<{
  skills: SkillItem[]
}>()

const emit = defineEmits<{
  open: [skill: SkillItem]
  delete: [name: string]
}>()

const query = ref('')
const confirmName = ref('')
let confirmTimer: ReturnType<typeof setTimeout> | null = null

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return props.skills
  return props.skills.filter(
    (s) => s.name.toLowerCase().includes(q) || s.content.toLowerCase().includes(q),
  )
})

function excerptOf(content: string) {
  const lines = content
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter((l) => l && l !== '---' && !l.startsWith('name:'))
  const descLine = lines.find((l) => l.startsWith('description:'))
  if (descLine) {
    return descLine.replace(/^description:\s*/, '').replace(/^["']|["']$/g, '')
  }
  const heading = lines.find((l) => !l.startsWith('version:') && !l.startsWith('#'))
  return heading || lines[0] || tr("点击查看与编辑 SKILL.md")
}

function lineCountOf(content: string) {
  if (!content) return 0
  return content.split(/\r?\n/).length
}

function requestDelete(name: string) {
  if (confirmName.value === name) {
    confirmName.value = ''
    if (confirmTimer) clearTimeout(confirmTimer)
    emit('delete', name)
    return
  }
  confirmName.value = name
  if (confirmTimer) clearTimeout(confirmTimer)
  confirmTimer = setTimeout(() => {
    confirmName.value = ''
    confirmTimer = null
  }, 3200)
}

onBeforeUnmount(() => {
  if (confirmTimer) clearTimeout(confirmTimer)
})
</script>

<template>
  <div class="set-stack">
    <div v-if="skills.length > 3" class="set-search-bar">
      <Search :size="14" class="set-search-ic" />
      <input
        v-model="query"
        type="text"
        class="set-search-input"
        :placeholder="tr('搜索技能名称或指令关键词')"
        autocomplete="off"
      />
    </div>

    <div v-if="filtered.length > 0" class="set-group">
      <div
        v-for="s in filtered"
        :key="s.name"
        class="set-row interactive"
        role="button"
        tabindex="0"
        @click="emit('open', s)"
        @keydown.enter.prevent="emit('open', s)"
        @keydown.space.prevent="emit('open', s)"
      >
        <div class="set-row-left">
          <span class="set-icon-plinth"><Sparkles :size="15" /></span>
          <div class="set-row-body">
            <div class="set-row-title-line">
              <span class="set-row-title mono">{{ s.name }}</span>
              <span class="set-tag mono">{{ lineCountOf(s.content) }} {{ tr("行") }}</span>
            </div>
            <div class="set-row-sub">{{ excerptOf(s.content) }}</div>
          </div>
        </div>

        <div class="set-row-ops" @click.stop>
          <button
            type="button"
            class="set-del-btn"
            :class="{ confirming: confirmName === s.name }"
            :title="confirmName === s.name ? tr('再次点击确认删除') : tr('删除 Skill')"
            @click="requestDelete(s.name)"
          >
            <Trash2 :size="13" />
            <span v-if="confirmName === s.name">{{ tr("确认删除") }}</span>
          </button>
          <ChevronRight :size="15" class="skill-chev" />
        </div>
      </div>
    </div>

    <div v-else class="set-empty">
      <Sparkles :size="22" />
      <div class="set-empty-title">{{ query ? tr("没有匹配的 Skill") : tr("尚未创建个人 Skill") }}</div>
      <div class="set-empty-sub">{{ tr("点击右上角新建，编写个人可复用的 SKILL.md 工作流指令") }}</div>
    </div>
  </div>
</template>

<style scoped>
.skill-chev {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.72;
}
</style>
