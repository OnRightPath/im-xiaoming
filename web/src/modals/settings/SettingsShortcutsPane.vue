<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { t as tr } from '@/i18n'
import { keyProblem, type CommandId, chordFor } from '@/shortcuts/bindings'
import { keyFor, resetKeys, setKey, shortcutPreferences, shortcutRows } from '@/shortcuts/preferences'

const recording = ref<CommandId | null>(null)
const status = ref('')
const rows = shortcutRows
const platform = computed(() => shortcutPreferences.value.platform)

function assign(id: CommandId, chord: string) {
  const issue = keyProblem(id, chord, platform.value, keyFor)
  if (issue) {
    status.value = issue
    return false
  }
  setKey(id, chord)
  status.value = tr('快捷键已保存')
  return true
}

function onKeydown(event: KeyboardEvent) {
  if (!recording.value) return
  event.preventDefault()
  event.stopPropagation()
  if (event.key === 'Escape') {
    recording.value = null
    status.value = tr('已取消录制')
    return
  }
  if (event.key === 'Backspace' || event.key === 'Delete') {
    assign(recording.value, '')
    recording.value = null
    return
  }
  const chord = chordFor(event, platform.value)
  if (!chord) return
  if (assign(recording.value, chord)) recording.value = null
}

function clear(id: CommandId) {
  assign(id, '')
  if (recording.value === id) recording.value = null
}

function reset() {
  resetKeys()
  recording.value = null
  status.value = tr('已恢复默认快捷键')
}

onMounted(() => window.addEventListener('keydown', onKeydown, true))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown, true))
</script>

<template>
  <section class="shortcut-settings">
    <header class="shortcut-head">
      <div>
        <h3>{{ tr('快捷键') }}</h3>
        <p>{{ tr('点击按键录入新组合。修改保存在当前账号的此设备中。') }}</p>
      </div>
      <button type="button" class="btn btn-ghost btn-sm" @click="reset">{{ tr('恢复默认') }}</button>
    </header>
    <p class="shortcut-platform">{{ platform === 'other' ? tr('Ctrl 代替 ⌘，遵循当前浏览器与系统的按键习惯。') : platform === 'mac-app' ? tr('macOS 原生客户端') : tr('macOS 浏览器') }}</p>
    <p v-if="status" class="shortcut-status" role="status">{{ status }}</p>
    <div v-for="group in [...new Set(rows.map(row => row.scope))]" :key="group" class="shortcut-group">
      <h4>{{ tr(group) }}</h4>
      <div v-for="row in rows.filter(item => item.scope === group)" :key="row.id" class="shortcut-row">
        <span class="shortcut-title">{{ tr(row.title) }}<small v-if="row.global">{{ tr('可从搜索命令面板运行') }}</small></span>
        <input
          class="shortcut-key"
          :class="{ recording: recording === row.id, invalid: recording === row.id && status !== tr('快捷键已保存') }"
          :value="recording === row.id ? tr('按下快捷键…') : row.label || tr('未设置')"
          :aria-label="tr('快捷键 {0}', [tr(row.title)])"
          readonly
          @focus="recording = row.id; status = ''"
          @blur="recording === row.id && (recording = null)"
          @click="recording = row.id; status = ''"
        />
        <button v-if="row.chord" type="button" class="shortcut-clear" :aria-label="tr('清除快捷键 {0}', [tr(row.title)])" :title="tr('清除快捷键')" @click="clear(row.id)">×</button>
        <span v-else class="shortcut-clear-space" aria-hidden="true" />
      </div>
    </div>
    <p class="shortcut-foot">{{ tr('输入框、终端和中文输入法会优先保留自己的按键。浏览器保留的系统组合无法绑定。') }}</p>
  </section>
</template>

<style scoped>
.shortcut-settings { display:grid; gap:18px; max-width:760px; padding:4px 2px 30px; }
.shortcut-head { display:flex; justify-content:space-between; align-items:flex-start; gap:14px; }
.shortcut-head h3 { margin:0 0 5px; font-size:16px; }
.shortcut-head p,.shortcut-platform,.shortcut-foot { margin:0; color:var(--ink-secondary); font-size:13px; line-height:1.55; }
.shortcut-group { display:grid; gap:2px; }
.shortcut-group h4 { margin:0 0 5px; padding:0 8px; color:var(--ink-muted); font-size:12px; font-weight:650; }
.shortcut-row { display:flex; align-items:center; min-height:48px; gap:8px; padding:4px 8px; border-bottom:1px solid var(--glass-border); }
.shortcut-title { display:flex; flex:1; min-width:0; flex-direction:column; gap:2px; font-size:13px; }
.shortcut-title small { color:var(--ink-muted); font-size:10.5px; }
.shortcut-key { width:146px; min-height:36px; border:1px solid var(--glass-border-strong); border-radius:10px; background:var(--glass-frosted-card-bg); color:var(--ink-primary); text-align:center; font:600 12px ui-monospace,monospace; cursor:pointer; }
.shortcut-key.recording { border-color:var(--accent-color); box-shadow:0 0 0 2px color-mix(in srgb,var(--accent-color) 18%,transparent); }
.shortcut-key.invalid { border-color:var(--danger); }
.shortcut-clear,.shortcut-clear-space { width:34px; height:34px; display:grid; place-items:center; color:var(--ink-muted); font-size:18px; }
.shortcut-clear:hover { color:var(--danger); }
.shortcut-status { margin:-6px 0 0; color:var(--accent-color); font-size:12px; }
@media (max-width:480px) { .shortcut-key { width:112px; } .shortcut-head { align-items:center; } }
</style>
