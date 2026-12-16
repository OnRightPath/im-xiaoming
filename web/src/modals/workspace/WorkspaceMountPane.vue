<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref, watch } from 'vue'
import { Folder, HardDrive, Loader2, X } from 'lucide-vue-next'
import { dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { handleEnterKey } from '@/utils/imeGuard'
import DirectoryBrowser from './DirectoryBrowser.vue'
import { baseNameOf, cleanPath, type WorkspacePathInfo, type WorkspaceToast } from './workspacePath'

const props = defineProps<{
  isAdmin: boolean
  defaultProjectRoot: string
  personalWorkspaceRoot: string
  workspacePathMap: Map<string, WorkspacePathInfo>
  sameSession: () => boolean
}>()

const emit = defineEmits<{
  close: []
  'open-project': [workspaceId: string]
  'batch-mounted': [toast: WorkspaceToast]
  toast: [payload: WorkspaceToast]
}>()

const studio = useStudioStore()
const browserRef = ref<InstanceType<typeof DirectoryBrowser> | null>(null)

const selectedPaths = ref<string[]>([])
const browsedDir = ref('')
const customName = ref('')
const mounting = ref(false)
const mountErr = ref('')

const currentBrowsedInfo = computed(() => {
  const key = cleanPath(browsedDir.value)
  return key ? props.workspacePathMap.get(key) || null : null
})

const canMountCurrentBrowsed = computed(() => {
  if (selectedPaths.value.length > 0) return false
  const cur = cleanPath(browsedDir.value)
  if (!cur) return false
  const existing = currentBrowsedInfo.value
  return !existing || existing.archived
})

const singleMountTarget = computed(() => {
  if (selectedPaths.value.length === 1) return selectedPaths.value[0]
  if (canMountCurrentBrowsed.value) return browsedDir.value
  return ''
})

function removeSelectedPath(target: string) {
  const key = cleanPath(target)
  selectedPaths.value = selectedPaths.value.filter((p) => cleanPath(p) !== key)
}

async function onRestoreFromBrowser(wsId: string) {
  const ws = studio.workspaceById[wsId]
  const ok = await studio.setWorkspaceArchived(wsId, false)
  if (!props.sameSession()) return
  if (ok) {
    emit('toast', { text: tr('已恢复「{0}」', [ws?.name || wsId]), tone: 'ok' })
  } else {
    emit('toast', { text: studio.lastError || tr('恢复项目失败'), tone: 'err' })
  }
}

async function submitMount() {
  if (mounting.value) return
  const targets =
    selectedPaths.value.length > 0
      ? selectedPaths.value
      : canMountCurrentBrowsed.value
        ? [browsedDir.value]
        : []

  if (!targets.length) {
    mountErr.value = tr('请选择至少一个目录')
    return
  }

  mountErr.value = ''
  mounting.value = true
  try {
    if (targets.length === 1) {
      const targetPath = targets[0]
      const res = await dispatchCommand<{ id?: string }>('workspace.register', {
        name: customName.value.trim(),
        path: targetPath,
        createNew: false,
      })
      if (!props.sameSession()) return
      if (res.id) {
        if (studio.railFilterWorkspaceId) {
          await studio.setRailFilterWorkspace(res.id)
        } else {
          await studio.selectWorkspace(res.id)
        }
      }
      emit('close')
      return
    }

    let okCount = 0
    let lastErr = ''
    for (const targetPath of targets) {
      try {
        await dispatchCommand('workspace.register', {
          name: '',
          path: targetPath,
          createNew: false,
        })
        if (!props.sameSession()) return
        okCount++
      } catch (e: unknown) {
        lastErr = e instanceof Error ? e.message : tr('挂载目录失败')
      }
    }
    if (!props.sameSession()) return
    selectedPaths.value = []
    if (okCount > 0) {
      emit('batch-mounted', {
        text: lastErr
          ? tr('已挂载 {0} 个项目（部分失败：{1}）', [okCount, lastErr])
          : tr('已批量挂载 {0} 个项目', [okCount]),
        tone: lastErr ? 'err' : 'ok',
      })
    } else {
      mountErr.value = lastErr || tr('挂载目录失败')
    }
  } catch (e: unknown) {
    mountErr.value = e instanceof Error ? e.message : tr('挂载目录失败')
  } finally {
    mounting.value = false
  }
}

watch(selectedPaths, (list) => {
  mountErr.value = ''
  if (list.length !== 1) {
    customName.value = ''
  }
})

defineExpose({
  hasActiveEdit: () => Boolean(browserRef.value?.editingPath),
  cancelActiveEdit: () => browserRef.value?.cancelEditPath(),
})
</script>

<template>
  <div class="ws-mount-pane">
    <div class="ws-mount-body">
      <DirectoryBrowser
        ref="browserRef"
        mode="mount"
        :selected-paths="selectedPaths"
        :workspace-path-map="workspacePathMap"
        :is-admin="isAdmin"
        :default-project-root="defaultProjectRoot"
        :personal-workspace-root="personalWorkspaceRoot"
        @update:selected-paths="selectedPaths = $event"
        @update:current-dir="browsedDir = $event"
        @open-workspace="emit('open-project', $event)"
        @restore-workspace="onRestoreFromBrowser"
      />

      <!-- Compact 1-Line Multi-Select Chip Strip (Only when >= 2 folders checked) -->
      <div v-if="selectedPaths.length > 1" class="ws-batch-strip">
        <div class="ws-picked-chips">
          <span v-for="p in selectedPaths" :key="p" class="ws-picked-chip" :title="p">
            <span class="ws-picked-chip-txt">{{ baseNameOf(p) }}</span>
            <button
              type="button"
              class="ws-picked-chip-x"
              :aria-label="tr('移除 {0}', [baseNameOf(p)])"
              @click="removeSelectedPath(p)"
            >
              <X :size="11" />
            </button>
          </span>
        </div>
        <button type="button" class="ws-clear-link" @click="selectedPaths = []">
          {{ tr('清空') }}
        </button>
      </div>

      <div v-if="mountErr" class="ws-inline-err" role="alert">{{ mountErr }}</div>
    </div>

    <!-- Single-Row Sticky Footer: Inline Target & Alias + Primary Action -->
    <footer class="ws-pane-foot">
      <div class="ws-mount-foot-left">
        <template v-if="singleMountTarget">
          <span class="ws-target-badge" :title="singleMountTarget">
            <Folder :size="12.5" class="ws-target-ic" />
            <span class="ws-target-name">{{ baseNameOf(singleMountTarget) || singleMountTarget }}</span>
            <button
              v-if="selectedPaths.length === 1"
              type="button"
              class="ws-target-clear"
              :aria-label="tr('取消选择')"
              @click="selectedPaths = []"
            >
              <X :size="11" />
            </button>
          </span>
          <input
            id="ws-mount-alias"
            v-model="customName"
            type="text"
            class="ws-alias-input"
            :aria-label="tr('显示名称（可选）')"
            :placeholder="tr('自定义名称（可选）')"
            autocomplete="off"
            @keydown.enter="handleEnterKey($event, submitMount)"
          />
        </template>

        <span v-else-if="selectedPaths.length > 1" class="ws-foot-meta">
          {{ tr('已选 {0} 个目录，将使用各自文件夹名挂载', [selectedPaths.length]) }}
        </span>

        <div v-else-if="currentBrowsedInfo && !currentBrowsedInfo.archived" class="ws-foot-existing">
          <span class="ws-foot-meta">
            {{ tr('当前目录已挂载为「{0}」', [currentBrowsedInfo.name]) }}
          </span>
          <button
            type="button"
            class="ws-foot-link"
            @click="emit('open-project', currentBrowsedInfo.id)"
          >
            {{ tr('直接打开') }}
          </button>
        </div>

        <span v-else class="ws-foot-meta">
          {{ tr('单击勾选挂载，双击进入子目录') }}
        </span>
      </div>

      <div class="ws-pane-foot-ops">
        <button type="button" class="btn btn-ghost" @click="emit('close')">
          {{ tr('取消') }}
        </button>
        <button
          type="button"
          class="btn btn-primary"
          :disabled="mounting || (!selectedPaths.length && !canMountCurrentBrowsed)"
          @click="submitMount"
        >
          <Loader2 v-if="mounting" :size="13.5" class="cb-spin" />
          <HardDrive v-else :size="13.5" />
          <span>
            {{
              mounting
                ? tr('挂载中…')
                : selectedPaths.length > 1
                  ? tr('批量挂载 ({0})', [selectedPaths.length])
                  : selectedPaths.length === 1
                    ? tr('挂载并打开')
                    : canMountCurrentBrowsed
                      ? tr('挂载当前目录')
                      : tr('请选择目录')
            }}
          </span>
        </button>
      </div>
    </footer>
  </div>
</template>

<style scoped>
.ws-mount-pane {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.ws-mount-body {
  flex: 1;
  min-height: 0;
  padding: 12px 20px 10px;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ws-batch-strip {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border-radius: 11px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  flex-shrink: 0;
}

.ws-picked-chips {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 6px;
  overflow-x: auto;
  scrollbar-width: none;
}
.ws-picked-chips::-webkit-scrollbar {
  display: none;
}

.ws-picked-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 160px;
  height: 24px;
  padding: 0 5px 0 9px;
  border-radius: 999px;
  font-size: 11.5px;
  font-weight: 550;
  background: color-mix(in srgb, var(--accent-color) 12%, var(--mon-card-bg));
  color: var(--accent-color);
  border: 1px solid color-mix(in srgb, var(--accent-color) 28%, transparent);
  flex-shrink: 0;
}
.ws-picked-chip-txt {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ws-picked-chip-x {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: inherit;
}
.ws-picked-chip-x:hover {
  background: color-mix(in srgb, var(--accent-color) 20%, transparent);
}

.ws-clear-link {
  font-size: 12px;
  font-weight: 600;
  color: var(--accent-color);
  flex-shrink: 0;
  padding: 2px 4px;
}

.ws-inline-err {
  font-size: 12px;
  color: var(--danger);
  padding: 7px 11px;
  border-radius: 10px;
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 24%, transparent);
  flex-shrink: 0;
}

.ws-pane-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 11px 20px 14px;
  border-top: 1px solid var(--mon-grid-line);
  flex-shrink: 0;
}

.ws-mount-foot-left {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  gap: 8px;
}

.ws-target-badge {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  max-width: 190px;
  height: 30px;
  padding: 0 8px 0 9px;
  border-radius: 9px;
  background: color-mix(in srgb, var(--accent-color) 11%, var(--mon-subcard-bg));
  border: 1px solid color-mix(in srgb, var(--accent-color) 28%, transparent);
  color: var(--accent-color);
  font-size: 12px;
  font-weight: 600;
  flex-shrink: 0;
}
.ws-target-ic {
  flex-shrink: 0;
}
.ws-target-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ws-target-clear {
  width: 16px;
  height: 16px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: inherit;
  flex-shrink: 0;
}
.ws-target-clear:hover {
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
}

.ws-alias-input {
  flex: 1;
  min-width: 110px;
  max-width: 210px;
  height: 30px;
  padding: 0 10px;
  border-radius: 9px;
  border: 1px solid var(--mon-card-border);
  background: var(--mon-card-bg);
  font-size: 12.5px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  outline: none;
  transition: border-color 130ms ease, box-shadow 130ms ease;
}
.ws-alias-input:focus {
  border-color: color-mix(in srgb, var(--accent-color) 52%, var(--mon-card-border));
  box-shadow: 0 0 0 2.5px color-mix(in srgb, var(--accent-color) 13%, transparent);
  background: var(--field-focus-bg);
}
.ws-alias-input::placeholder {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0.8;
}

.ws-foot-existing {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.ws-foot-meta {
  font-size: 12px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.ws-foot-link {
  font-size: 12px;
  font-weight: 600;
  color: var(--accent-color);
  flex-shrink: 0;
}
.ws-foot-link:hover {
  text-decoration: underline;
}

.ws-pane-foot-ops {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

@media (max-width: 680px) {
  .ws-mount-body {
    padding: 10px 14px 8px;
  }
  .ws-pane-foot {
    flex-direction: column;
    align-items: stretch;
    gap: 10px;
    padding: 10px 14px 12px;
  }
  .ws-alias-input {
    max-width: none;
  }
  .ws-pane-foot-ops {
    justify-content: flex-end;
  }
}
</style>
