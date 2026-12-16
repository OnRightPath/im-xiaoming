<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { ChevronRight, FolderOpen, FolderPlus, GitBranch, Loader2 } from 'lucide-vue-next'
import { dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { handleEnterKey } from '@/utils/imeGuard'
import GlassSwitch from '../settings/GlassSwitch.vue'
import DirectoryBrowser from './DirectoryBrowser.vue'
import { cleanPath, type WorkspacePathInfo } from './workspacePath'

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
}>()

const studio = useStudioStore()
const newNameInput = ref<HTMLInputElement | null>(null)
const browserRef = ref<InstanceType<typeof DirectoryBrowser> | null>(null)

const newName = ref('')
const parentDir = ref(props.defaultProjectRoot)
const showParentBrowser = ref(false)
const initGit = ref(true)
const creating = ref(false)
const createErr = ref('')

const targetPathPreview = computed(() => {
  const n = newName.value.trim()
  const base = cleanPath(
    props.isAdmin ? parentDir.value.trim() || props.defaultProjectRoot : props.personalWorkspaceRoot,
  )
  if (!n) return base ? tr('{0}/<项目名称>', [base]) : tr('<项目名称>')
  return base ? `${base}/${n}` : n
})

const existingCreateTarget = computed<WorkspacePathInfo | null>(() => {
  const n = newName.value.trim()
  if (!n || n === '.' || n === '..' || /[\\/]/.test(n)) return null
  const key = cleanPath(targetPathPreview.value)
  return key ? props.workspacePathMap.get(key) || null : null
})

async function submitCreateProject() {
  if (creating.value) return
  const name = newName.value.trim()
  if (!name) {
    createErr.value = tr('请输入项目名称')
    return
  }
  if (name === '.' || name === '..' || /[\\/]/.test(name)) {
    createErr.value = tr('项目名称不能包含斜杠或 ..')
    return
  }

  if (existingCreateTarget.value) {
    const target = existingCreateTarget.value
    if (target.archived) {
      creating.value = true
      try {
        const ok = await studio.setWorkspaceArchived(target.id, false)
        if (!props.sameSession()) return
        if (ok) {
          emit('open-project', target.id)
        } else {
          createErr.value = studio.lastError || tr('恢复项目失败')
        }
      } finally {
        creating.value = false
      }
      return
    }
    emit('open-project', target.id)
    return
  }

  createErr.value = ''
  creating.value = true
  try {
    const res = await dispatchCommand<{ id?: string; name?: string }>('workspace.register', {
      name,
      parentDir: props.isAdmin ? parentDir.value.trim() : '',
      createNew: true,
      initGit: initGit.value,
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
  } catch (e: unknown) {
    createErr.value = e instanceof Error ? e.message : tr('新建项目失败')
  } finally {
    creating.value = false
  }
}

watch([newName, parentDir], () => {
  createErr.value = ''
})

watch(
  () => props.defaultProjectRoot,
  (next) => {
    if (!parentDir.value && next) parentDir.value = next
  },
)

onMounted(() => {
  if (!parentDir.value) parentDir.value = props.defaultProjectRoot
  if (!studio.isMobile) {
    void nextTick(() => newNameInput.value?.focus())
  }
})

defineExpose({
  hasActiveEdit: () => Boolean(browserRef.value?.editingPath || showParentBrowser.value),
  cancelActiveEdit: () => {
    if (browserRef.value?.editingPath) {
      browserRef.value.cancelEditPath()
      return
    }
    showParentBrowser.value = false
  },
})
</script>

<template>
  <div class="ws-create-pane">
    <div class="ws-create-body">
      <!-- Project Name -->
      <div class="ws-field-group">
        <label class="ws-field-label" for="ws-create-name">{{ tr('项目名称') }}</label>
        <input
          id="ws-create-name"
          ref="newNameInput"
          v-model="newName"
          type="text"
          class="field"
          :placeholder="tr('例如：my-new-app 或 论文写作')"
          autocomplete="off"
          @keydown.enter="handleEnterKey($event, submitCreateProject)"
        />
      </div>

      <!-- Parent Directory (Admin only) -->
      <div v-if="isAdmin" class="ws-field-group">
        <div class="ws-field-label-row">
          <label class="ws-field-label" for="ws-create-parent">{{ tr('存放目录') }}</label>
          <div class="ws-chip-row">
            <button
              v-if="defaultProjectRoot"
              type="button"
              class="ws-mini-chip"
              :class="{ active: cleanPath(parentDir) === cleanPath(defaultProjectRoot) }"
              @click="parentDir = defaultProjectRoot"
            >
              {{ tr('主项目目录') }}
            </button>
            <button
              v-if="personalWorkspaceRoot && cleanPath(personalWorkspaceRoot) !== cleanPath(defaultProjectRoot)"
              type="button"
              class="ws-mini-chip"
              :class="{ active: cleanPath(parentDir) === cleanPath(personalWorkspaceRoot) }"
              @click="parentDir = personalWorkspaceRoot"
            >
              {{ tr('个人工作区') }}
            </button>
          </div>
        </div>

        <div class="ws-parent-row">
          <input
            id="ws-create-parent"
            v-model="parentDir"
            type="text"
            class="field mono ws-parent-input"
            :placeholder="tr('父级绝对路径（默认为主项目目录）')"
            @keydown.enter="handleEnterKey($event, submitCreateProject)"
          />
          <button
            type="button"
            class="btn btn-outline ws-browse-btn"
            :class="{ active: showParentBrowser }"
            @click="showParentBrowser = !showParentBrowser"
          >
            <FolderOpen :size="14" />
            <span>{{ showParentBrowser ? tr('收起') : tr('浏览…') }}</span>
          </button>
        </div>

        <div v-if="showParentBrowser" class="ws-inline-browser">
          <DirectoryBrowser
            ref="browserRef"
            mode="pick-parent"
            hide-presets
            :initial-path="parentDir || defaultProjectRoot"
            :is-admin="isAdmin"
            :default-project-root="defaultProjectRoot"
            :personal-workspace-root="personalWorkspaceRoot"
            @pick-dir="parentDir = $event; showParentBrowser = false"
          />
        </div>
      </div>

      <!-- Live Target Path Preview & Collision Notice -->
      <div class="ws-preview-card" :class="{ warn: Boolean(existingCreateTarget) }">
        <div class="ws-preview-line">
          <span class="ws-preview-lbl">{{ tr('目标路径') }}</span>
          <code class="mono ws-preview-val">{{ targetPathPreview }}</code>
        </div>
        <div v-if="existingCreateTarget" class="ws-collision-note">
          <span>
            {{
              existingCreateTarget.archived
                ? tr('该路径已在归档项目「{0}」中', [existingCreateTarget.name])
                : tr('该路径已挂载为活跃项目「{0}」', [existingCreateTarget.name])
            }}
          </span>
          <button type="button" class="ws-collision-btn" @click="submitCreateProject">
            <span>{{ existingCreateTarget.archived ? tr('恢复并打开') : tr('直接打开') }}</span>
            <ChevronRight :size="12" />
          </button>
        </div>
      </div>

      <!-- Git Init Toggle -->
      <div class="ws-switch-row">
        <div class="ws-switch-meta">
          <span class="ws-switch-title">
            <GitBranch :size="13.5" class="ws-switch-ic" />
            <span>{{ tr('自动初始化 Git 仓库') }}</span>
          </span>
          <span class="ws-switch-sub">{{ tr('支持每轮对话 Diff 对比与快照回滚') }}</span>
        </div>
        <GlassSwitch v-model="initGit" :label="tr('自动初始化 Git 仓库')" />
      </div>

      <div v-if="createErr" class="ws-inline-err" role="alert">{{ createErr }}</div>
    </div>

    <footer class="ws-pane-foot">
      <button type="button" class="btn btn-ghost" @click="emit('close')">
        {{ tr('取消') }}
      </button>
      <button
        type="button"
        class="btn btn-primary"
        :disabled="creating || !newName.trim()"
        @click="submitCreateProject"
      >
        <Loader2 v-if="creating" :size="13.5" class="cb-spin" />
        <FolderPlus v-else :size="13.5" />
        <span>
          {{
            creating
              ? tr('处理中…')
              : existingCreateTarget
                ? existingCreateTarget.archived
                  ? tr('恢复并打开项目')
                  : tr('打开已有项目')
                : tr('创建并打开项目')
          }}
        </span>
      </button>
    </footer>
  </div>
</template>

<style scoped>
.ws-create-pane {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.ws-create-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 18px 22px;
  display: flex;
  flex-direction: column;
  gap: 15px;
}

.ws-field-group {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.ws-field-group .field {
  flex: 0 0 auto;
  height: 36px;
  border-radius: 10px;
}
.ws-field-label-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}
.ws-field-label {
  font-size: 12.5px;
  font-weight: 550;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}
.ws-chip-row {
  display: flex;
  align-items: center;
  gap: 5px;
}
.ws-mini-chip {
  height: 22px;
  padding: 0 9px;
  border-radius: 999px;
  font-size: 11px;
  font-weight: 500;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
  transition: background 120ms ease, color 120ms ease, border-color 120ms ease;
}
.ws-mini-chip:hover,
.ws-mini-chip.active {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 42%, transparent);
  background: color-mix(in srgb, var(--accent-color) 11%, transparent);
}

.ws-parent-row {
  display: flex;
  align-items: center;
  gap: 8px;
}
.ws-parent-input {
  flex: 1 !important;
  min-width: 0;
}
.ws-browse-btn {
  height: 36px;
  padding: 0 12px;
  border-radius: 10px;
  font-size: 12.5px;
}
.ws-browse-btn.active {
  color: var(--accent-color);
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--glass-rim-border-side));
}

.ws-inline-browser {
  margin-top: 2px;
  padding: 10px;
  border-radius: 13px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}

.ws-preview-card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 13px;
  border-radius: 12px;
  background: var(--mon-subcard-bg);
  border: 1px dashed var(--mon-card-border);
}
.ws-preview-card.warn {
  border-style: solid;
  border-color: color-mix(in srgb, var(--accent-color) 36%, var(--mon-card-border));
  background: color-mix(in srgb, var(--accent-color) 7%, var(--mon-subcard-bg));
}
.ws-preview-line {
  display: flex;
  align-items: baseline;
  gap: 10px;
  min-width: 0;
}
.ws-preview-lbl {
  font-size: 11.5px;
  font-weight: 550;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  flex-shrink: 0;
}
.ws-preview-val {
  font-size: 12px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  word-break: break-all;
}

.ws-collision-note {
  padding-top: 6px;
  border-top: 1px solid var(--mon-grid-line);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: 12px;
  color: var(--accent-color);
}
.ws-collision-btn {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  font-size: 12px;
  font-weight: 650;
  color: var(--accent-color);
  flex-shrink: 0;
}
.ws-collision-btn:hover {
  text-decoration: underline;
}

.ws-switch-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 11px 14px;
  border-radius: 13px;
  background: var(--mon-subcard-bg);
  border: 1px solid var(--mon-card-border);
}
.ws-switch-meta {
  display: flex;
  flex-direction: column;
  gap: 2px;
}
.ws-switch-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 550;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ws-switch-ic {
  color: var(--accent-color);
}
.ws-switch-sub {
  font-size: 11.5px;
  color: var(--vibrancy-text-muted, var(--ink-muted));
}

.ws-inline-err {
  font-size: 12px;
  color: var(--danger);
  padding: 8px 11px;
  border-radius: 10px;
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 24%, transparent);
}

.ws-pane-foot {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding: 11px 20px 14px;
  border-top: 1px solid var(--mon-grid-line);
  flex-shrink: 0;
}

@media (max-width: 680px) {
  .ws-create-body {
    padding: 14px;
  }
  .ws-pane-foot {
    padding: 10px 14px 12px;
  }
}
</style>
