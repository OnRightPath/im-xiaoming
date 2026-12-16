<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { CalendarClock, History, Play, Plus, X } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { ScheduledJob } from '@/kernel/types'
import { useScheduleStore } from '@/stores/scheduleStore'
import { useStageStore } from '@/stores/stageStore'
import { useStudioStore } from '@/stores/studio'
import JobEditor from './schedule/JobEditor.vue'
import './schedule/schedule.css'

const schedule = useScheduleStore()
const stage = useStageStore()
const studio = useStudioStore()
const editor = ref<{ job?: ScheduledJob }>()
const expanded = ref('')
const deleting = ref('')
const busy = ref(false)
const error = ref('')
const scroller = ref<HTMLElement>()
const labels: Record<string, string> = {
  running: '运行中', succeeded: '已完成', failed: '失败', cancelled: '已中止', skipped: '已跳过',
}

function openThread(threadId: string) {
  if (studio.threadById.has(threadId)) void studio.jumpToThread(threadId)
  else error.value = tr('对话不存在或已被删除')
}

function edit(job?: ScheduledJob) {
  error.value = deleting.value = ''
  editor.value = { job }
  if (scroller.value) scroller.value.scrollTop = 0
}

async function act(action: () => Promise<unknown>) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    await action()
  } catch (err) {
    error.value = String(err)
  } finally {
    busy.value = false
  }
}

function history(id: string) {
  expanded.value = expanded.value === id ? '' : id
  if (expanded.value) void act(() => schedule.loadJobRuns(id, 50))
}

function run(id: string) {
  expanded.value = id
  void act(() => schedule.runNow(id))
}

let timer: ReturnType<typeof setInterval>
onMounted(() => {
  void schedule.load()
  timer = setInterval(() => {
    if (!document.hidden && !schedule.loading && (schedule.runningJobCount || !studio.wsConnected)) {
      void schedule.load({ silent: true })
    }
  }, 5000)
})
onUnmounted(() => clearInterval(timer))
</script>

<template>
  <section class="schedule-ui schedule-stage">
    <header class="row">
      <h2><CalendarClock :size="18" />{{ tr('定时任务') }}</h2>
      <button v-if="!editor" class="primary" @click="edit()"><Plus :size="15" />{{ tr('新建任务') }}</button>
      <button :aria-label="tr('关闭')" @click="stage.closeSchedule()"><X :size="17" /></button>
    </header>
    <div ref="scroller" class="scroll">
      <div class="content">
        <div v-if="schedule.error || error" class="row danger" role="alert">
          {{ error || schedule.error }}
          <button @click="error = ''; schedule.load()">{{ tr('刷新') }}</button>
        </div>
        <JobEditor v-if="editor" v-bind="editor" @close="editor = undefined" @saved="id => { editor = undefined; expanded = id }" />
        <template v-else>
          <p v-if="schedule.loading && !schedule.loaded">{{ tr('加载中…') }}</p>
          <template v-if="schedule.jobs.length">
            <h3>{{ tr('我的任务') }} · {{ tr('{0} 个已启用，{1} 个运行中', [schedule.enabledJobCount, schedule.runningJobCount]) }}</h3>
            <article v-for="job in schedule.jobs" :key="job.id" class="card">
              <div class="row">
                <strong>{{ job.name }}</strong>
                <span v-if="job.lastStatus" :class="job.lastStatus">{{ tr(labels[job.lastStatus]) }}</span>
                <button :disabled="busy" @click="act(() => schedule.toggleJob(job.id, !job.enabled))">
                  {{ job.enabled ? tr('暂停') : tr('启用') }}
                </button>
              </div>
              <p>{{ job.executorKind === 'agent_turn' ? tr('智能体') : tr('命令') }} ·
                {{ job.nextRunAt ? tr('下次执行时间（本地）{0}', [new Date(job.nextRunAt).toLocaleString()]) : tr('已停用') }}
              </p>
              <div class="row">
                <button :disabled="busy || schedule.activeJobIdSet.has(job.id)" @click="run(job.id)">
                  <Play :size="13" />{{ tr('立即运行') }}
                </button>
                <button :aria-expanded="expanded === job.id" :disabled="busy" @click="history(job.id)">
                  <History :size="14" />{{ tr('运行记录') }}
                </button>
                <button @click="edit(job)">{{ tr('编辑') }}</button>
                <button class="danger" :disabled="busy" @click="deleting === job.id ? act(() => schedule.deleteJob(job.id)) : deleting = job.id">
                  {{ deleting === job.id ? tr('确认删除任务与记录') : tr('删除') }}
                </button>
                <button v-if="deleting === job.id" @click="deleting = ''">{{ tr('取消') }}</button>
              </div>
              <div v-if="expanded === job.id">
                <p v-if="!schedule.runsByJobId[job.id]?.length">{{ tr('暂无运行记录') }}</p>
                <div v-for="r in schedule.runsByJobId[job.id]" :key="r.id" class="run">
                  <div class="row">
                    <span :class="r.status">{{ tr(labels[r.status]) }}</span>
                    <small>{{ new Date(r.startedAt).toLocaleString() }} · {{ r.triggerKind === 'manual' ? tr('手动') : tr('定时') }}
                      <template v-if="r.finishedAt"> · {{ (r.durationMs / 1000).toFixed(1) }} s</template>
                    </small>
                    <button v-if="r.status === 'running'" class="danger" :disabled="busy" @click="act(() => schedule.cancelRun(r.id, job.id))">{{ tr('中止') }}</button>
                    <button v-if="r.threadId" @click="openThread(r.threadId)">{{ tr('查看对话') }}</button>
                  </div>
                  <pre v-if="r.outputSummary">{{ r.outputSummary }}</pre>
                  <p v-if="r.errorText" class="danger">{{ r.errorText }}</p>
                </div>
              </div>
            </article>
          </template>
          <p v-else-if="schedule.loaded && !schedule.error">{{ tr('暂无定时任务') }}</p>
        </template>
      </div>
    </div>
  </section>
</template>

<style scoped>
.schedule-stage { flex: 1; display: flex; flex-direction: column; min-width: 0; padding-top: calc(var(--topbar-height) + var(--safe-top, 0px)); }
header { padding: 10px 14px; }
.scroll { overflow-y: auto; padding: 0 16px calc(48px + var(--safe-bottom)); }
.content { max-width: 860px; margin: auto; }
.run { border-top: 1px solid var(--glass-border); padding-top: 10px; }
pre { white-space: pre-wrap; margin: 6px 0; max-height: 180px; overflow: auto; font-size: var(--ui-font-meta); }
</style>
