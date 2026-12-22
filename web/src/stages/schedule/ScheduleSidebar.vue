<script setup lang="ts">
import { computed } from 'vue'
import {
  Bell,
  Bot,
  CalendarDays,
  CalendarRange,
  CheckCircle2,
  Hash,
  Inbox,
  Layers,
  ShieldAlert,
  Sun,
  X,
} from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import type { ScheduleSelection, ScheduleViewId } from './planning'

export interface SidebarCounts {
  today: number
  week: number
  inbox: number
  tracking: number
  pending: number
  done: number
  all: number
}

const props = defineProps<{
  selection: ScheduleSelection
  counts: SidebarCounts
  tags: { name: string; count: number }[]
  inDrawer?: boolean
  canEnableNotif?: boolean
}>()

const emit = defineEmits<{
  select: [selection: ScheduleSelection]
  closeDrawer: []
  enableNotif: []
}>()

const primaryViews = computed<{ id: ScheduleViewId; label: string; count?: number; icon: unknown }[]>(() => [
  { id: 'today', label: '今日', count: props.counts.today, icon: Sun },
  { id: 'week', label: '最近七天', count: props.counts.week, icon: CalendarRange },
  { id: 'inbox', label: '收集箱', count: props.counts.inbox, icon: Inbox },
  { id: 'calendar', label: '日历', icon: CalendarDays },
])

const aiViews = computed<{ id: ScheduleViewId; label: string; count?: number; icon: unknown; warn?: boolean }[]>(() => [
  { id: 'tracking', label: 'AI 跟进', count: props.counts.tracking, icon: Bot },
  { id: 'pending', label: '待确认', count: props.counts.pending, icon: ShieldAlert, warn: props.counts.pending > 0 },
])

const archiveViews = computed<{ id: ScheduleViewId; label: string; count?: number; icon: unknown }[]>(() => [
  { id: 'done', label: '已完成', count: props.counts.done, icon: CheckCircle2 },
  { id: 'all', label: '全部', count: props.counts.all, icon: Layers },
])

function isViewActive(id: ScheduleViewId) {
  return props.selection.kind === 'view' && props.selection.id === id
}

function isTagActive(tag: string) {
  return props.selection.kind === 'tag' && props.selection.tag === tag
}

function choose(sel: ScheduleSelection) {
  emit('select', sel)
  if (props.inDrawer) emit('closeDrawer')
}
</script>

<template>
  <aside class="sch-sidebar" :class="{ 'in-drawer': inDrawer }" :aria-label="tr('日程视图')">
    <div v-if="inDrawer" class="sch-sidebar-drawer-head">
      <span class="sch-sidebar-title">{{ tr('日程') }}</span>
      <button type="button" class="sch-icon-btn" :aria-label="tr('关闭')" @click="emit('closeDrawer')">
        <X :size="16" />
      </button>
    </div>

    <div class="sch-sidebar-scroll">
      <div class="sch-nav-group">
        <button
          v-for="item in primaryViews"
          :key="item.id"
          type="button"
          class="sch-nav-item"
          :class="{ active: isViewActive(item.id) }"
          :aria-pressed="isViewActive(item.id)"
          :data-view-id="item.id"
          @click="choose({ kind: 'view', id: item.id })"
        >
          <span class="sch-nav-left">
            <component :is="item.icon" :size="15" />
            <span>{{ tr(item.label) }}</span>
          </span>
          <span v-if="item.count" class="sch-nav-count">{{ item.count }}</span>
        </button>
      </div>

      <div class="sch-nav-divider" />
      <div class="sch-nav-section-label">{{ tr('AI 与自动化') }}</div>
      <div class="sch-nav-group">
        <button
          v-for="item in aiViews"
          :key="item.id"
          type="button"
          class="sch-nav-item"
          :class="{ active: isViewActive(item.id), warn: item.warn }"
          :aria-pressed="isViewActive(item.id)"
          :data-view-id="item.id"
          @click="choose({ kind: 'view', id: item.id })"
        >
          <span class="sch-nav-left">
            <component :is="item.icon" :size="15" />
            <span>{{ tr(item.label) }}</span>
          </span>
          <span v-if="item.count" class="sch-nav-count" :class="{ 'badge-warn': item.warn }">{{ item.count }}</span>
        </button>
      </div>

      <template v-if="tags.length">
        <div class="sch-nav-divider" />
        <div class="sch-nav-section-label">{{ tr('标签') }}</div>
        <div class="sch-nav-group">
          <button
            v-for="tag in tags"
            :key="tag.name"
            type="button"
            class="sch-nav-item"
            :class="{ active: isTagActive(tag.name) }"
            :aria-pressed="isTagActive(tag.name)"
            :data-tag-name="tag.name"
            @click="choose({ kind: 'tag', tag: tag.name })"
          >
            <span class="sch-nav-left">
              <Hash :size="14" />
              <span class="sch-nav-label-trunc">{{ tag.name }}</span>
            </span>
            <span v-if="tag.count" class="sch-nav-count">{{ tag.count }}</span>
          </button>
        </div>
      </template>

      <div class="sch-nav-divider" />
      <div class="sch-nav-group">
        <button
          v-for="item in archiveViews"
          :key="item.id"
          type="button"
          class="sch-nav-item"
          :class="{ active: isViewActive(item.id) }"
          :aria-pressed="isViewActive(item.id)"
          :data-view-id="item.id"
          @click="choose({ kind: 'view', id: item.id })"
        >
          <span class="sch-nav-left">
            <component :is="item.icon" :size="15" />
            <span>{{ tr(item.label) }}</span>
          </span>
          <span v-if="item.count" class="sch-nav-count">{{ item.count }}</span>
        </button>
      </div>
    </div>

    <div v-if="canEnableNotif" class="sch-sidebar-foot">
      <button type="button" class="sch-notif-btn" @click="emit('enableNotif')">
        <Bell :size="14" />
        <span>{{ tr('开启桌面通知') }}</span>
      </button>
    </div>
  </aside>
</template>
