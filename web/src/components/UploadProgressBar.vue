<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed } from 'vue'
import { Loader2, Upload, X } from 'lucide-vue-next'
import type { UploadProgress } from '@/kernel/protocol'

const props = defineProps<{
  progress: UploadProgress
  fileCount: number
  fileName?: string
  compact?: boolean
}>()

const emit = defineEmits<{
  cancel: []
}>()

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
  if (bytes < 1024) return `${Math.round(bytes)} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

const fileSummary = computed(() => {
  if (props.fileCount <= 1) {
    return props.fileName || tr("文件")
  }
  return props.fileName ? tr("{0} 等 {1} 个文件", [props.fileName, props.fileCount]) : tr("{0} 个文件", [props.fileCount])
})

const isProcessing = computed(() => props.progress.phase === 'processing')
const hasTotal = computed(() => props.progress.total > 0)
const clampedPercent = computed(() => Math.min(100, Math.max(0, Math.round(props.progress.percent))))

const statusTitle = computed(() =>
  isProcessing.value ? tr("正在保存 {0}…", [fileSummary.value]) : tr("正在上传 {0}", [fileSummary.value]),
)

const speedText = computed(() => {
  if (isProcessing.value || props.progress.speedBps <= 0) return ''
  return `${formatBytes(props.progress.speedBps)}/s`
})
</script>

<template>
  <div class="upload-progress-card" :class="{ compact, processing: isProcessing }" role="status" aria-live="polite">
    <div class="up-head">
      <div class="up-title-wrap">
        <Loader2 v-if="isProcessing" :size="12.5" class="up-ic spin" />
        <Upload v-else :size="12.5" class="up-ic" />
        <span class="up-title" :title="statusTitle">{{ statusTitle }}</span>
      </div>

      <div class="up-meta mono">
        <span class="up-pct">{{ clampedPercent }}%</span>
        <span v-if="isProcessing" class="up-sep">{{ tr("· 写入服务器") }}</span>
        <template v-else-if="hasTotal">
          <span class="up-bytes">{{ formatBytes(progress.loaded) }} / {{ formatBytes(progress.total) }}</span>
          <span v-if="speedText" class="up-speed">{{ speedText }}</span>
        </template>
        <button
          type="button"
          class="up-cancel"
          :title="tr('取消上传')"
          :aria-label="tr('取消上传')"
          @click="emit('cancel')"
        >
          <X :size="11.5" />
        </button>
      </div>
    </div>

    <div
      class="up-track"
      role="progressbar"
      :aria-valuenow="clampedPercent"
      aria-valuemin="0"
      aria-valuemax="100"
    >
      <div
        class="up-fill"
        :class="{ indeterminate: isProcessing || !hasTotal }"
        :style="{ width: hasTotal || isProcessing ? `${clampedPercent}%` : '35%' }"
      />
    </div>
  </div>
</template>

<style scoped>
.upload-progress-card {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 10px;
  border-radius: 12px;
  background: var(--glass-inline-chip-sheen), var(--glass-bg-subtle);
  border: 1px solid color-mix(in srgb, var(--accent-color) 28%, var(--glass-border));
  box-shadow: var(--glass-inline-chip-shadow);
  margin-bottom: 6px;
}

.upload-progress-card.compact {
  margin: 0;
  border-radius: 0;
  border-left: none;
  border-right: none;
  border-top: none;
  padding: 8px 12px;
  box-shadow: none;
  background: color-mix(in srgb, var(--accent-color) 7%, var(--glass-bg-subtle));
}

.up-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
}

.up-title-wrap {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex: 1;
}

.up-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}

.spin {
  animation: up-spin 1s linear infinite;
}

@keyframes up-spin {
  to {
    transform: rotate(360deg);
  }
}

.up-title {
  font-size: 12px;
  font-weight: 500;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.up-meta {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
  font-size: 11px;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
}

.up-pct {
  font-weight: 600;
  color: var(--accent-color);
  min-width: 30px;
  text-align: right;
}

.up-bytes,
.up-speed,
.up-sep {
  color: var(--vibrancy-text-muted, var(--ink-muted));
  white-space: nowrap;
}

.up-cancel {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: 50%;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  transition: background 120ms ease, color 120ms ease;
}

.up-cancel:hover {
  background: var(--danger-soft);
  color: var(--danger);
}

.up-track {
  position: relative;
  width: 100%;
  height: 5px;
  border-radius: 999px;
  overflow: hidden;
  background: color-mix(in srgb, var(--accent-color) 14%, var(--glass-border));
}

.up-fill {
  position: relative;
  height: 100%;
  border-radius: 999px;
  background: linear-gradient(
    90deg,
    color-mix(in srgb, var(--accent-color) 78%, #ffffff) 0%,
    var(--accent-color) 100%
  );
  transition: width 120ms ease-out;
  overflow: hidden;
}

.up-fill::after {
  content: '';
  position: absolute;
  inset: 0;
  background: linear-gradient(
    90deg,
    transparent 0%,
    rgba(255, 255, 255, 0.42) 50%,
    transparent 100%
  );
  animation: up-sheen 1.4s ease-in-out infinite;
}

.up-fill.indeterminate::after {
  animation-duration: 0.95s;
}

@keyframes up-sheen {
  0% {
    transform: translateX(-100%);
  }
  100% {
    transform: translateX(100%);
  }
}

@media (max-width: 640px) {
  .up-speed {
    display: none;
  }
}
</style>
