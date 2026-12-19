import { computed, reactive, ref, watch } from 'vue'
import { t as tr } from '@/i18n'
import { dispatchCommand } from '@/kernel/protocol'
import { useStudioStore } from '@/stores/studio'
import { vibrateTap } from '@/utils/touchHaptics'
import { useAuthStore } from '@/stores/auth'
import { defaultApproval, loadUserPrefs, type PermissionProfile } from '@/utils/userPrefs'
import { buildEffortChoices, formatEffortLabel } from './composerEffort'
import { useComposerPulse } from './useComposerPulse'

export function useComposerAgent(closeAgentMenu: () => void, scheduleMenuClose: (enabled: boolean) => void) {
  const studio = useStudioStore()
  const { value: modelUpdatedPulse, trigger: pulseModel } = useComposerPulse<boolean>(false, 520)
  const { value: refreshPulse, trigger: pulseRefresh } = useComposerPulse<boolean>(false, 520)
  const activeThread = computed(() => studio.activeThread)
  const switchingAgentThreads = reactive(new Set<string>())
  const switchingAgent = computed(() => switchingAgentThreads.has(activeThread.value?.id || ''))
  const meta = computed(() => studio.activeAgentMeta)
  const isGroupThread = computed(() => activeThread.value?.kind === 'group')

  const currentAgent = computed(() => {
    const id = activeThread.value?.agentId || studio.draftAgentId || studio.agents[0]?.id
    return (id ? studio.agentById.get(id) : null) || studio.agents[0] || null
  })

  const modelOption = computed(() =>
    meta.value?.configOptions?.find((o) => o.id === 'model' || o.category === 'model') || null,
  )

  const modelChanged = computed(() => {
    const live = modelOption.value?.currentValue
    return Boolean(live && studio.selectedModel && live !== studio.selectedModel)
  })

  const fastMode = computed(() => {
    if (isGroupThread.value) return
    if (modelChanged.value) return
    const option = meta.value?.configOptions?.find(o => o.id === 'fast-mode')
    if (!option) return
    const thread = activeThread.value
    return ((thread ? thread.fastMode : studio.draftFastMode) || option.currentValue) === 'on'
  })

  async function toggleFastMode() {
    const next = fastMode.value ? 'off' : 'on'
    const thread = activeThread.value
    if (!thread) {
      studio.draftFastMode = next
      return
    }
    try {
      const { seq } = await dispatchCommand<{ seq: number }>('thread.update', {
        threadId: thread.id, fastMode: next,
      })
      await studio.syncThrough(seq)
    } catch (error) {
      studio.setError(error instanceof Error ? error.message : tr('切换高速模式失败'))
    }
  }

  const effortOption = computed(() => {
    if (modelChanged.value) return null
    return meta.value?.configOptions?.find(
      (o) =>
        o.category === 'thought_level' ||
        o.id === 'thought_level' ||
        o.id === 'reasoning_effort' ||
        o.id === 'thinking_effort' ||
        o.id === 'effort',
    ) || null
  })

  const effortChoices = computed(() => buildEffortChoices(effortOption.value?.options))

  const defaultModelValue = computed(() => currentAgent.value?.defaultModel || '')
  const defaultEffortValue = computed(() => currentAgent.value?.defaultEffort || '')
  const savingDefault = ref(false)

  const currentModelValue = computed(() =>
    studio.selectedModel ||
    modelOption.value?.currentValue ||
    '',
  )

  const currentModelLabel = computed(() => {
    const val = currentModelValue.value
    const match = modelOption.value?.options?.find((m) => m.value === val)
    return match?.name || val || tr("默认模型")
  })

  const currentEffortValue = computed(() =>
    (activeThread.value ? activeThread.value.thinkingEffort : studio.draftThinkingEffort) ||
    currentAgent.value?.defaultEffort ||
    effortOption.value?.currentValue ||
    '',
  )

  const currentEffortLabel = computed(() => {
    const val = currentEffortValue.value
    if (!val) return ''
    const match = effortChoices.value.find((o) => o.value === val)
    return match?.label || formatEffortLabel(val)
  })

  const modeChoices = computed(() => {
    if (meta.value?.modes?.length) return meta.value.modes
    const opt = meta.value?.configOptions?.find((o) => o.id === 'mode' || o.category === 'mode')
    return opt?.options || []
  })

  const currentModeValue = computed(() =>
    activeThread.value?.mode || studio.draftMode || meta.value?.currentMode || modeChoices.value[0]?.value || '',
  )

  const currentApproval = computed<PermissionProfile>(() => {
    const thread = activeThread.value
    if (thread) return thread.permissionProfile ?? (thread.autoApprove ? 'auto' : 'strict')
    const saved = studio.workspaceApprovals[studio.activeWorkspace?.id || '']
    if (saved) return saved
    const prefs = loadUserPrefs(useAuthStore().user?.username || 'default')
    const legacy = prefs.agentPrefs?.[currentAgent.value?.id || '']?.autoApprove ?? prefs.lastAutoApprove
    return defaultApproval(legacy)
  })

  watch(
    [() => currentAgent.value?.id, () => studio.activeWorkspace?.id, () => studio.selectedModel, () => studio.activeThreadId],
    ([aid]) => {
      if (aid) void studio.loadAgentMeta(aid)
    },
    { immediate: true },
  )

  async function selectAgent(agentId: string) {
    if (switchingAgent.value) return
    closeAgentMenu()
    const pref = studio.getAgentPref(agentId)
    const nextAgent = studio.agentById.get(agentId)
    const config = {
      model: nextAgent?.defaultModel || '',
      mode: pref.mode || '',
      thinkingEffort: nextAgent?.defaultEffort || '',
    }
    const thread = activeThread.value
    if (!thread) {
      studio.draftAgentId = agentId
      studio.draftModel = ''
      studio.draftMode = config.mode
      studio.draftFastMode = undefined
      studio.draftThinkingEffort = ''
      studio.rememberAgentConfig(agentId, { mode: config.mode })
      return
    }
    if (thread.agentId === agentId) return

    switchingAgentThreads.add(thread.id)
    try {
      const { seq } = await dispatchCommand<{ seq: number }>('thread.update', {
        threadId: thread.id,
        agentId,
        model: config.model,
        mode: config.mode,
        thinkingEffort: config.thinkingEffort,
      })
      await studio.syncThrough(seq)
      if (activeThread.value?.id === thread.id && activeThread.value.agentId === agentId) {
        studio.rememberAgentConfig(agentId, { mode: config.mode })
      }
    } catch (error) {
      studio.setError(error instanceof Error && error.message ? error.message : tr("切换 Agent 失败"))
    } finally {
      switchingAgentThreads.delete(thread.id)
    }
  }

  async function selectModel(model: string) {
    pulseModel(true)
    if (!activeThread.value) {
      studio.draftModel = model
      return
    }
    activeThread.value.model = model
    await dispatchCommand('thread.update', {
      threadId: activeThread.value.id,
      model,
    })
  }

  async function toggleDefault(field: 'defaultModel' | 'defaultEffort', value: string) {
    const agent = currentAgent.value
    if (!agent || savingDefault.value) return
    const epoch = studio.sessionEpoch
    const next = agent[field] === value ? '' : value
    vibrateTap(8)
    savingDefault.value = true
    try {
      await studio.setAgentDefaults(agent.id, { [field]: next })
      if (epoch !== studio.sessionEpoch || currentAgent.value?.id !== agent.id) return
      if (!activeThread.value) {
        if (field === 'defaultModel') studio.draftModel = ''
        else studio.draftThinkingEffort = ''
      }
      pulseModel(true)
    } catch (error) {
      if (epoch === studio.sessionEpoch) studio.setError(error instanceof Error && error.message ? error.message : tr("保存默认设定失败"))
    } finally {
      savingDefault.value = false
    }
  }

  const toggleDefaultModel = (model: string) => toggleDefault('defaultModel', model)
  const toggleDefaultEffort = (effort: string) => toggleDefault('defaultEffort', effort)

  async function selectThinkingEffort(thinkingEffort: string, opts: { autoClose?: boolean } = {}) {
    const { autoClose = true } = opts
    vibrateTap(8)
    pulseModel(true)
    if (activeThread.value) {
      activeThread.value.thinkingEffort = thinkingEffort
      void dispatchCommand('thread.update', {
        threadId: activeThread.value.id,
        thinkingEffort,
      })
    } else {
      studio.draftThinkingEffort = thinkingEffort
    }
    scheduleMenuClose(autoClose)
  }

  async function selectMode(mode: string) {
    if (currentAgent.value) {
      studio.rememberAgentConfig(currentAgent.value.id, { mode })
    }
    if (!activeThread.value) return
    await dispatchCommand('thread.update', {
      threadId: activeThread.value.id,
      mode,
    })
  }

  async function selectApproval(permissionProfile: PermissionProfile) {
    const thread = activeThread.value
    if (thread) {
      await dispatchCommand('thread.update', { threadId: thread.id, permissionProfile })
    } else {
      studio.rememberWorkspaceApproval(studio.activeWorkspace?.id || '', permissionProfile)
    }
  }

  function refreshModelOptions() {
    pulseRefresh(true)
    if (currentAgent.value) void studio.loadAgentMeta(currentAgent.value.id, true)
  }

  return {
    currentAgent, isGroupThread, switchingAgent, modelOption, fastMode, effortChoices,
    defaultModelValue, defaultEffortValue, savingDefault, currentModelValue, currentModelLabel,
    currentEffortValue, currentEffortLabel, modeChoices, currentModeValue, currentApproval,
    modelUpdatedPulse, refreshPulse, toggleFastMode, selectAgent, selectModel, selectThinkingEffort,
    toggleDefaultModel, toggleDefaultEffort, selectMode, selectApproval, refreshModelOptions,
  }
}
