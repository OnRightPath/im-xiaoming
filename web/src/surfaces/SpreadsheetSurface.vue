<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, defineAsyncComponent, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Code2, Download, Loader2, Printer, Search, Table2 } from 'lucide-vue-next'
import { colIndexToLabel, parseDelimitedTable } from '@/utils/fileRenderers'
const PdfSurface = defineAsyncComponent(() => import('./PdfSurface.vue'))

interface SheetData {
  name: string
  rows: string[][] | null
  colCount: number
}

const props = withDefaults(
  defineProps<{
    filePath: string
    format: string
    rawUrl: string
    previewUrl?: string
    content?: string
    allowSourceToggle?: boolean
  }>(),
  {
    previewUrl: '',
    content: '',
    allowSourceToggle: false,
  },
)

const emit = defineEmits<{
  toggleSource: []
}>()

const viewMode = ref<'table' | 'pdf'>('table')
const loading = ref(true)
const error = ref('')
const sheets = shallowRef<SheetData[]>([])
const activeSheetIdx = ref(0)
const query = ref('')
const debouncedQuery = ref('')
const rowLimit = ref(500)
const copiedCell = ref('')

let loadAbort: AbortController | null = null
let loadSeq = 0
let copiedTimer: ReturnType<typeof setTimeout> | null = null
let queryTimer: ReturnType<typeof setTimeout> | null = null
let cachedXlsx: typeof import('xlsx') | null = null
let cachedWorkbook: any = null

watch(query, (val) => {
  if (queryTimer) clearTimeout(queryTimer)
  if (!val.trim()) {
    debouncedQuery.value = ''
    return
  }
  queryTimer = setTimeout(() => {
    debouncedQuery.value = val
    queryTimer = null
  }, 150)
})

function ensureSheetParsed(idx: number) {
  const list = sheets.value
  const target = list[idx]
  if (!target || target.rows !== null || !cachedWorkbook || !cachedXlsx) return
  const ws = cachedWorkbook.Sheets[target.name]
  const rawRows = cachedXlsx.utils.sheet_to_json<any[]>(ws, { header: 1, defval: '', raw: false })
  const rows = rawRows.map((r) => (Array.isArray(r) ? r.map((cell) => (cell == null ? '' : String(cell))) : []))
  const next = list.slice()
  next[idx] = { name: target.name, rows, colCount: computeColCount(rows) }
  sheets.value = next
}

watch(activeSheetIdx, (idx) => {
  rowLimit.value = 500
  ensureSheetParsed(idx)
})

const currentSheet = computed<SheetData | null>(() => sheets.value[activeSheetIdx.value] || null)

const filteredRows = computed(() => {
  const sheet = currentSheet.value
  if (!sheet || !sheet.rows) return []
  const q = debouncedQuery.value.trim().toLowerCase()
  if (!q) {
    return sheet.rows.map((cells, idx) => ({ rowNum: idx + 1, cells }))
  }
  const out: { rowNum: number; cells: string[] }[] = []
  for (let i = 0; i < sheet.rows.length; i++) {
    const r = sheet.rows[i]
    if (i === 0 || r.some((c) => c.toLowerCase().includes(q))) {
      out.push({ rowNum: i + 1, cells: r })
    }
  }
  return out
})

const visibleRows = computed(() => filteredRows.value.slice(0, rowLimit.value))
const hasMoreRows = computed(() => filteredRows.value.length > rowLimit.value)

const colHeaders = computed(() => {
  const count = Math.max(1, currentSheet.value?.colCount || 0)
  return Array.from({ length: count }, (_, i) => colIndexToLabel(i))
})

const downloadHref = computed(() => {
  if (!props.rawUrl) return ''
  return `${props.rawUrl}${props.rawUrl.includes('?') ? '&' : '?'}download=1`
})

function computeColCount(rows: string[][]): number {
  let max = 0
  for (let i = 0; i < rows.length; i++) {
    if (rows[i].length > max) max = rows[i].length
  }
  return max
}

async function loadSpreadsheet() {
  loadAbort?.abort()
  const seq = ++loadSeq
  cachedWorkbook = null
  loading.value = true
  error.value = ''
  sheets.value = []
  activeSheetIdx.value = 0
  rowLimit.value = 500

  const fmt = (props.format || '').toLowerCase()
  if (fmt === 'csv' || fmt === 'tsv') {
    try {
      let text = props.content || ''
      if (!text && props.rawUrl) {
        const ctrl = new AbortController()
        loadAbort = ctrl
        const res = await fetch(props.rawUrl, { credentials: 'include', signal: ctrl.signal })
        if (!res.ok) throw new Error(`HTTP ${res.status}`)
        text = await res.text()
        if (seq !== loadSeq) return
      }
      const rows = parseDelimitedTable(text, fmt === 'tsv' ? '\t' : ',')
      sheets.value = [{ name: fmt.toUpperCase(), rows, colCount: computeColCount(rows) }]
      loading.value = false
      return
    } catch (e: any) {
      if (e?.name === 'AbortError' || seq !== loadSeq) return
      error.value = e?.message || tr("表格解析失败")
      loading.value = false
      return
    }
  }

  if (!props.rawUrl) {
    error.value = tr("缺少表格文件地址")
    loading.value = false
    return
  }

  const ctrl = new AbortController()
  loadAbort = ctrl
  try {
    const res = await fetch(props.rawUrl, { credentials: 'include', signal: ctrl.signal })
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const buf = await res.arrayBuffer()
    if (seq !== loadSeq) return

    const XLSX = await import('xlsx')
    if (seq !== loadSeq) return

    const wb = XLSX.read(buf, { type: 'array', dense: true })
    if (seq !== loadSeq) return
    cachedXlsx = XLSX
    cachedWorkbook = wb
    // Parse only the first sheet eagerly; remaining sheets decode lazily on tab click.
    const parsed: SheetData[] = wb.SheetNames.map((name, idx) => {
      if (idx !== 0) return { name, rows: null, colCount: 0 }
      const ws = wb.Sheets[name]
      const rawRows = XLSX.utils.sheet_to_json<any[]>(ws, { header: 1, defval: '', raw: false })
      const rows = rawRows.map((r) => (Array.isArray(r) ? r.map((cell) => (cell == null ? '' : String(cell))) : []))
      return { name, rows, colCount: computeColCount(rows) }
    })
    sheets.value = parsed
    loading.value = false
  } catch (e: any) {
    if (e?.name === 'AbortError' || seq !== loadSeq) return
    error.value = e?.message || tr("工作簿解析失败")
    loading.value = false
  }
}

function copyCellValue(val: string) {
  if (!val) return
  void navigator.clipboard?.writeText(val).catch(() => {})
  copiedCell.value = val.length > 24 ? `${val.slice(0, 24)}…` : val
  if (copiedTimer) clearTimeout(copiedTimer)
  copiedTimer = setTimeout(() => {
    copiedCell.value = ''
  }, 1500)
}

watch(
  () => [props.filePath, props.rawUrl, props.content, props.format],
  () => {
    viewMode.value = 'table'
    query.value = ''
    void loadSpreadsheet()
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  loadSeq++
  loadAbort?.abort()
  cachedWorkbook = null
  if (copiedTimer) clearTimeout(copiedTimer)
  if (queryTimer) clearTimeout(queryTimer)
})
</script>

<template>
  <div class="sheet-surface">
    <div class="sheet-toolbar">
      <div class="sheet-tb-left">
        <span class="fmt-badge mono">{{ (format || 'SHEET').toUpperCase() }}</span>
        <div v-if="previewUrl" class="mode-seg">
          <button type="button" class="seg-btn" :class="{ active: viewMode === 'table' }" @click="viewMode = 'table'">
            <Table2 :size="12" />
            <span>{{ tr("数据表") }}</span>
          </button>
          <button type="button" class="seg-btn" :class="{ active: viewMode === 'pdf' }" @click="viewMode = 'pdf'">
            <Printer :size="12" />
            <span>{{ tr("打印版") }}</span>
          </button>
        </div>
        <span v-if="currentSheet && viewMode === 'table'" class="sheet-meta mono">
          {{ currentSheet.rows?.length || 0 }} {{ tr("行 ×") }} {{ currentSheet.colCount }} {{ tr("列") }} </span>
        <span v-if="copiedCell" class="copied-pill">{{ tr("已复制：") }}{{ copiedCell }}</span>
      </div>

      <div class="sheet-tb-right">
        <label v-if="viewMode === 'table'" class="search-box">
          <Search :size="12.5" class="search-ic" />
          <input v-model="query" class="search-input" :placeholder="tr('筛选行…')" />
        </label>
        <button v-if="allowSourceToggle" type="button" class="btn btn-ghost btn-sm" @click="emit('toggleSource')">
          <Code2 :size="12.5" />
          <span>{{ tr("源码 / 编辑") }}</span>
        </button>
        <a v-if="downloadHref" :href="downloadHref" class="btn btn-ghost btn-sm" download>
          <Download :size="12.5" />
          <span class="hide-xs">{{ tr("下载") }}</span>
        </a>
      </div>
    </div>

    <div v-if="viewMode === 'table' && sheets.length > 1" class="sheet-tabs">
      <button
        v-for="(s, idx) in sheets"
        :key="s.name"
        type="button"
        class="sheet-tab"
        :class="{ active: idx === activeSheetIdx }"
        @click="activeSheetIdx = idx; rowLimit = 500"
      >
        {{ s.name }}
      </button>
    </div>

    <PdfSurface
      v-if="viewMode === 'pdf' && previewUrl"
      :file-path="filePath"
      :src-url="previewUrl"
      :download-url="rawUrl"
      :badge="tr('表格打印版')"
      :loading-text="tr('正在通过 LibreOffice 生成表格打印预览…')"
    />

    <div v-else class="sheet-body">
      <div v-if="loading" class="sheet-state">
        <Loader2 :size="20" class="spin" />
        <span>{{ tr("正在解析电子表格…") }}</span>
      </div>

      <div v-else-if="error" class="sheet-state sheet-err">
        <div>{{ tr("表格解析失败：") }}{{ error }}</div>
        <div class="err-ops">
          <button v-if="previewUrl" type="button" class="btn btn-primary btn-sm" @click="viewMode = 'pdf'">
            <Printer :size="12.5" />
            <span>{{ tr("切换打印版预览") }}</span>
          </button>
          <a v-if="downloadHref" :href="downloadHref" class="btn btn-outline btn-sm" download>{{ tr("下载原文件") }}</a>
        </div>
      </div>

      <div v-else-if="!currentSheet?.rows?.length" class="sheet-state">{{ tr("工作表为空") }}</div>

      <div v-else class="table-scroll">
        <table class="grid-table">
          <thead>
            <tr>
              <th class="rn-col">#</th>
              <th v-for="col in colHeaders" :key="col" class="col-hdr mono">{{ col }}</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="item in visibleRows"
              :key="item.rowNum"
              :class="{ 'is-first-row': item.rowNum === 1 }"
            >
              <td class="rn-cell mono">{{ item.rowNum }}</td>
              <td
                v-for="(_, cIdx) in colHeaders"
                :key="cIdx"
                class="data-cell"
                :title="item.cells[cIdx] ? tr('点击复制单元格内容') : undefined"
                @click="copyCellValue(item.cells[cIdx] || '')"
              >
                {{ item.cells[cIdx] ?? '' }}
              </td>
            </tr>
          </tbody>
        </table>

        <div v-if="hasMoreRows" class="load-more-bar">
          <button type="button" class="btn btn-outline btn-sm" @click="rowLimit += 1000"> {{ tr("显示更多行（已显示") }} {{ visibleRows.length }} / {{ filteredRows.length }}）
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sheet-surface {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}
.sheet-toolbar {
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
.sheet-tb-left,
.sheet-tb-right {
  display: flex;
  align-items: center;
  gap: 6px;
}
.fmt-badge {
  font-size: 10.5px;
  font-weight: 700;
  padding: 2px 7px;
  border-radius: var(--radius-pill);
  background: var(--success-soft);
  color: var(--success);
}
.mode-seg {
  display: inline-flex;
  padding: 2px;
  border-radius: var(--radius-pill);
  background: var(--glass-seg-track-bg);
  box-shadow: var(--glass-seg-track-shadow);
  backdrop-filter: var(--glass-blur-pill);
  -webkit-backdrop-filter: var(--glass-blur-pill);
}
.seg-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 9px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.seg-btn.active {
  background: var(--glass-seg-active-bg);
  box-shadow: var(--glass-seg-active-shadow);
  color: var(--accent-color);
  font-weight: 600;
}
.sheet-meta {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.copied-pill {
  font-size: 11px;
  padding: 1px 8px;
  border-radius: var(--radius-pill);
  background: var(--success-soft);
  color: var(--success);
}
.search-box {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 26px;
  padding: 0 9px;
  border-radius: var(--radius-pill);
  border: 1px solid color-mix(in srgb, var(--glass-border) 72%, transparent);
  background: color-mix(in srgb, var(--glass-tint) 28%, transparent);
}
.search-ic {
  color: var(--vibrancy-text-muted, var(--ink-muted));
}
.search-input {
  width: 112px;
  border: none;
  outline: none;
  background: transparent;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  font-size: 12px;
}
.sheet-tabs {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 0 18px 8px;
  border-bottom: none;
  background: transparent;
  overflow-x: auto;
  flex-shrink: 0;
}
.sheet-tab {
  height: 24px;
  padding: 0 10px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  white-space: nowrap;
  border: 1px solid transparent;
  transition: background 140ms var(--ease-out), color 140ms var(--ease-out);
}
.sheet-tab:hover {
  background: color-mix(in srgb, var(--glass-tint) 30%, transparent);
}
.sheet-tab.active {
  background: var(--glass-seg-active-bg);
  color: var(--accent-color);
  font-weight: 600;
  box-shadow: var(--glass-seg-active-shadow);
}
.sheet-body {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  padding: 0 18px 18px;
}
.sheet-state {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 10px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  font-size: 13.5px;
  padding: 32px;
}
.sheet-err {
  color: var(--danger);
}
.err-ops {
  display: flex;
  gap: 8px;
}
.table-scroll {
  flex: 1;
  min-height: 0;
  overflow: auto;
  -webkit-overflow-scrolling: touch;
  border-radius: 16px;
  background: var(--glass-frosted-card-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-frosted-card-shadow);
}
.grid-table {
  border-collapse: separate;
  border-spacing: 0;
  width: max-content;
  min-width: 100%;
  font-size: 13px;
}
.grid-table th,
.grid-table td {
  border-right: 1px solid var(--glass-border);
  border-bottom: 1px solid var(--glass-border);
  padding: 6px 10px;
  text-align: left;
  vertical-align: top;
}
.grid-table thead th {
  position: sticky;
  top: 0;
  z-index: 3;
  background: var(--glass-bg-elevated, var(--bg-surface));
  color: var(--ink-muted);
  font-size: 11.5px;
  font-weight: 600;
  text-align: center;
}
.rn-col,
.rn-cell {
  position: sticky;
  left: 0;
  z-index: 2;
  width: 44px;
  min-width: 44px;
  text-align: right !important;
  background: var(--glass-bg-subtle, var(--bg-surface));
  color: var(--ink-muted);
  font-size: 11.5px;
  user-select: none;
}
.grid-table thead .rn-col {
  z-index: 4;
}
.is-first-row .data-cell {
  font-weight: 600;
  background: color-mix(in srgb, var(--accent-soft) 45%, transparent);
}
.data-cell {
  max-width: 340px;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--ink-primary);
  cursor: pointer;
}
.data-cell:hover {
  background: var(--bg-hover);
}
.load-more-bar {
  display: flex;
  justify-content: center;
  padding: 16px;
}
.spin {
  animation: sheet-spin 1s linear infinite;
}
@keyframes sheet-spin {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}
@media (max-width: 640px) {
  .hide-xs {
    display: none;
  }
  .search-input {
    width: 84px;
  }
}
</style>
