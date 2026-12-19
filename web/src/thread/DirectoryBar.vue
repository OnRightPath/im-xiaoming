<script setup lang="ts">
import { ref } from 'vue'
import { t as tr } from '@/i18n'
import { dispatchCommand } from '@/kernel/protocol'
import type { ThreadView } from '@/kernel/types'

const props = defineProps<{
  threadId: string
  access: NonNullable<ThreadView['directory']>
  running: boolean
}>()
const preview = ref<{ files: string[], diff: string, version: string }>()
const dialog = ref<HTMLDialogElement>()
const pending = ref(false)
const notice = ref('')

async function act(action: 'preview' | 'merge' | 'revoke') {
  if (pending.value || (action === 'merge' && !preview.value?.version)) return
  const payload = {
    threadId: props.threadId,
    accessId: props.access.id,
    ...(action === 'merge' ? { version: preview.value?.version } : {}),
  }
  pending.value = true
  notice.value = ''
  try {
    const result = await dispatchCommand('thread.directory.' + action, payload)
    if (action === 'preview') {
      preview.value = result.preview
      if (preview.value?.files.length) dialog.value?.showModal()
      else notice.value = tr('没有待合入的变更')
    } else if (action === 'merge') {
      dialog.value?.close()
      notice.value = tr('已合入主项目，未提交')
    }
  } catch (err) {
    dialog.value?.close()
    notice.value = err instanceof Error ? err.message : tr('操作失败，请重试')
  } finally {
    pending.value = false
  }
}
</script>

<template>
  <div class="directory-bar">
    <span>KVM · {{ access.share }} · {{ access.tree ? tr('独立工作树') + ' ' + access.tree.slice(0, 8) : tr('直写原项目') }}</span>
    <span v-if="access.history">{{ tr('附带最近 6 轮对话') }}</span>
    <button v-if="access.tree" class="btn btn-sm" type="button" :disabled="running || pending" @click="act('preview')">{{ tr('查看合入差异') }}</button>
    <button class="btn btn-sm" type="button" :disabled="pending" @click="act('revoke')">{{ tr('撤销授权') }}</button>
    <span v-if="notice" role="status">{{ notice }}</span>
    <dialog ref="dialog" :aria-label="tr('合入主项目')" @close="preview = undefined">
      <h3>{{ tr('合入主项目') }} · {{ preview?.files.length }} {{ tr('个文件变更') }}</h3>
      <p>{{ tr('将应用自创建或上次合入以来的全部差异，保留暂存区。') }}</p>
      <pre class="mono">{{ preview?.diff }}</pre>
      <button type="button" class="btn" :disabled="pending" @click="dialog?.close()">{{ tr('取消') }}</button>
      <button type="button" class="btn btn-primary" :disabled="pending || running || !preview?.version" @click="act('merge')">{{ tr('确认合入') }}</button>
    </dialog>
  </div>
</template>

<style scoped>
.directory-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  color: var(--ink-primary);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.directory-bar button { min-height: 36px; }
dialog {
  width: min(860px, 94vw);
  max-height: 90dvh;
  margin: auto;
  padding: 16px;
  border: 1px solid var(--glass-border);
  border-radius: var(--radius-lg);
  background: var(--bg-primary, Canvas);
  color: var(--ink-primary);
}
dialog::backdrop { background: rgb(0 0 0 / 35%); }
pre { overflow: auto; max-height: 55dvh; margin: 12px 0; }
@media (pointer: coarse) { .directory-bar button { min-height: 44px; } }
</style>
