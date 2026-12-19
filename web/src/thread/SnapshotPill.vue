<script setup lang="ts">
import { t as tr } from '@/i18n'
import { ref } from 'vue'
import { GitCommitHorizontal, RotateCcw } from 'lucide-vue-next'
import { dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import type { SnapshotView } from '@/kernel/types'

const props = defineProps<{ snapshot: SnapshotView }>()
const studio = useStudioStore()
const restoring = ref(false)
const restored = ref(false)

async function rollback() {
  if (!props.snapshot.beforeOid) return
  restoring.value = true
  try {
    await dispatchCommand('workspace.snapshot.restore', {
      workspaceId: props.snapshot.workspaceId,
      snapshotId: props.snapshot.id,
      targetOid: props.snapshot.beforeOid,
    })
    restored.value = true
  } catch (err) {
    studio.setError(err instanceof Error ? err.message : tr("撤回失败"))
  } finally {
    restoring.value = false
  }
}
</script>

<template>
  <div class="snap-bar">
    <GitCommitHorizontal :size="13" class="ic-ok" />
    <span v-if="snapshot.directoryKey">{{ snapshot.label }}</span>
    <span class="snap-label">{{ snapshot.changedFileCount ?? snapshot.changedFiles?.length ?? 0 }} {{ tr("个文件变更") }}</span>
    <span class="mono snap-oid">{{ snapshot.afterOid?.slice(0, 7) }}</span>
    <div class="snap-actions">
      <button type="button" class="snap-link" @click="studio.inspectSnapshot(snapshot)"> {{ snapshot.directoryKey ? tr("查看并选择撤回文件") : tr("查看 Diff") }} </button>
      <button
        v-if="!snapshot.directoryKey"
        type="button"
        class="snap-link"
        :disabled="restoring || restored"
        @click="rollback"
      >
        <RotateCcw :size="11" />
        <span>{{ restored ? tr("已回滚") : restoring ? tr("回滚中…") : tr("回滚") }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
/* Original im 小明 .chat-file-changes-banner frosted glass pill */
.snap-bar {
  margin-top: 11px;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 5px 11px;
  border-radius: var(--radius-pill);
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  background: var(--glass-pill-bg);
  background-clip: padding-box;
  box-shadow: var(--glass-pill-shadow);
  font-size: 12px;
}
.ic-ok { color: var(--success); }
.snap-label { font-weight: 500; color: var(--vibrancy-text-primary, var(--ink-primary)); }
.snap-oid { font-size: 11px; color: var(--vibrancy-text-muted, var(--ink-muted)); }
.snap-actions {
  display: flex;
  align-items: center;
  gap: 4px;
  padding-left: 7px;
  border-left: 1px solid var(--glass-border);
}
.snap-link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--radius-pill);
  font-size: 11.5px;
  font-weight: 500;
  color: var(--link-color);
  transition: background 120ms var(--ease-out), color 120ms var(--ease-out);
}
.snap-link:hover:not(:disabled) {
  background: color-mix(in srgb, var(--link-color) 13%, transparent);
  color: var(--link-hover, var(--link-color));
}

@media (max-width: 640px) {
  .snap-bar {
    max-width: 100%;
    flex-wrap: wrap;
    border-radius: var(--radius-md);
    gap: 6px;
    padding: 7px 10px;
  }
  .snap-actions {
    padding-left: 0;
    border-left: none;
    width: 100%;
    padding-top: 4px;
    border-top: 1px solid var(--glass-border);
  }
  .snap-link {
    height: 28px;
    padding: 0 10px;
  }
}
</style>
