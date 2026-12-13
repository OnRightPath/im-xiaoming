<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import { Download, FileText, Folder, Package, Search } from 'lucide-vue-next'
import { formatFileBytes } from '@/utils/fileRenderers'

interface ArchiveEntry {
  name: string
  size: number
  isDir: boolean
  modTime?: string
}

interface ArchiveListing {
  format: string
  total: number
  truncated?: boolean
  entries: ArchiveEntry[]
}

const props = defineProps<{
  filePath: string
  fileSize?: number
  rawUrl: string
  archive: ArchiveListing | null
}>()

const query = ref('')

const filteredEntries = computed(() => {
  const list = props.archive?.entries || []
  const q = query.value.trim().toLowerCase()
  if (!q) return list
  return list.filter((e) => e.name.toLowerCase().includes(q))
})

const downloadHref = computed(() => {
  if (!props.rawUrl) return ''
  return `${props.rawUrl}${props.rawUrl.includes('?') ? '&' : '?'}download=1`
})
</script>

<template>
  <div class="archive-surface">
    <div class="archive-bar">
      <div class="bar-left">
        <Package :size="14" class="arc-ic" />
        <span class="fmt-badge mono">{{ (archive?.format || 'ARCHIVE').toUpperCase() }}</span>
        <span class="arc-meta mono">
          {{ archive?.total || 0 }} {{ tr("项 ·") }} {{ formatFileBytes(fileSize) }}
        </span>
      </div>
      <div class="bar-right">
        <label class="search-box">
          <Search :size="12" class="search-ic" />
          <input v-model="query" class="search-input" :placeholder="tr('筛选文件…')" />
        </label>
        <a v-if="downloadHref" :href="downloadHref" class="btn btn-primary btn-sm" download>
          <Download :size="12.5" />
          <span>{{ tr("下载压缩包") }}</span>
        </a>
      </div>
    </div>

    <div class="archive-scroll">
      <div class="archive-card">
        <div v-for="item in filteredEntries" :key="item.name" class="arc-row">
          <Folder v-if="item.isDir" :size="14" class="ic-dir" />
          <FileText v-else :size="14" class="ic-file" />
          <span class="arc-name mono">{{ item.name }}</span>
          <span v-if="!item.isDir" class="arc-size mono">{{ formatFileBytes(item.size) }}</span>
        </div>
        <div v-if="!filteredEntries.length" class="arc-empty">{{ tr("没有匹配的文件项") }}</div>
        <div v-if="archive?.truncated" class="arc-note"> {{ tr("已展示前") }} {{ archive.entries.length }} / {{ archive.total }} {{ tr("项") }} </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.archive-surface {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.archive-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
  padding: 4px 18px 8px;
  border-bottom: none;
  background: transparent;
  flex-shrink: 0;
}
.bar-left,
.bar-right {
  display: flex;
  align-items: center;
  gap: 6px;
}
.arc-ic {
  color: var(--accent-color);
}
.fmt-badge {
  font-size: 11px;
  font-weight: 700;
  padding: 2px 7px;
  border-radius: var(--radius-pill);
  background: var(--accent-soft);
  color: var(--accent-color);
}
.arc-meta {
  font-size: 11.5px;
  color: var(--ink-muted);
}
.search-box {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 8px;
  border-radius: var(--radius-pill);
  border: 1px solid var(--glass-border);
  background: var(--glass-pill-bg);
}
.search-ic {
  color: var(--ink-muted);
}
.search-input {
  width: 130px;
  border: none;
  outline: none;
  background: transparent;
  color: var(--ink-primary);
  font-size: 12px;
}
.archive-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding: 18px 20px 96px;
}
.archive-card {
  max-width: 840px;
  margin: 0 auto;
  padding: 12px 14px;
  border-radius: 18px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
  backdrop-filter: var(--glass-blur-md);
  -webkit-backdrop-filter: var(--glass-blur-md);
}
.arc-row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 7px 10px;
  border-radius: var(--radius-sm);
  font-size: 13px;
}
.arc-row:hover {
  background: var(--bg-hover);
}
.ic-dir {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ic-file {
  color: var(--ink-muted);
  flex-shrink: 0;
}
.arc-name {
  flex: 1;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.arc-size {
  font-size: 11.5px;
  color: var(--ink-muted);
  flex-shrink: 0;
}
.arc-empty,
.arc-note {
  padding: 20px;
  text-align: center;
  font-size: 12.5px;
  color: var(--ink-muted);
}
</style>
