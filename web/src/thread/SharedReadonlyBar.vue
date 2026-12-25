<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, ref } from 'vue'
import { CopyPlus, Eye, Loader2, MessageCircleQuestion } from 'lucide-vue-next'
import MemberAvatar from '@/components/MemberAvatar.vue'
import { useBtwStore } from '@/stores/btwStore'
import { useScratchStore } from '@/stores/scratchStore'
import { useStudioStore } from '@/stores/studio'

const studio = useStudioStore()
const btw = useBtwStore()
const scratch = useScratchStore()
const forking = ref(false)

const thread = computed(() => studio.activeThread)
const ownerName = computed(() => thread.value?.ownerName || thread.value?.ownerUsername || tr('家庭成员'))

async function forkToMine() {
  const th = thread.value
  if (!th || !th.ownerUserId || forking.value) return
  forking.value = true
  try {
    const newId = await studio.forkSharedThread({
      ownerUserId: th.ownerUserId,
      threadId: th.id,
    })
    if (newId) {
      scratch.flash(tr('已复制到你的对话'))
    }
  } catch (e: unknown) {
    studio.setError(e instanceof Error && e.message ? e.message : tr('复制对话失败'))
  } finally {
    forking.value = false
  }
}

function openPrivateBtw() {
  btw.open()
}
</script>

<template>
  <div class="composer-shell readonly-shell">
    <div class="composer-glass-veil" aria-hidden="true">
      <span class="veil-tint" />
    </div>

    <div class="composer-inner">
      <div class="readonly-card" role="region" :aria-label="tr('只读共享状态栏')">
        <div class="ro-left">
          <MemberAvatar
            :name="ownerName"
            :username="thread?.ownerUsername"
            :user-id="thread?.ownerUserId"
            :size="24"
          />
          <div class="ro-copy">
            <span class="ro-label">
              <Eye :size="13" class="ro-ic" />
              <span>{{ tr('由 {0} 共享（仅查看）', [ownerName]) }}</span>
            </span>
          </div>
        </div>

        <div class="ro-actions">
          <button
            type="button"
            class="glass-pill-btn ro-btw-btn"
            :title="tr('私密旁路提问（仅自己可见，不写入主对话）')"
            @click="openPrivateBtw"
          >
            <MessageCircleQuestion :size="14" />
            <span>{{ tr('私密问 /btw') }}</span>
          </button>

          <button
            type="button"
            class="btn btn-primary ro-fork-btn"
            :disabled="forking"
            @click="forkToMine"
          >
            <Loader2 v-if="forking" :size="14" class="spin" />
            <CopyPlus v-else :size="14" />
            <span>{{ tr('复制到我的对话继续') }}</span>
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.composer-shell {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  width: 100%;
  pointer-events: none;
}
.composer-glass-veil {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(44px + var(--safe-bottom));
  z-index: 14;
  pointer-events: none;
  overflow: hidden;
}
.composer-glass-veil .veil-tint {
  position: absolute;
  inset: 0;
  display: block;
  background: var(--glass-edge-bottom-tint);
  -webkit-mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
  mask-image: linear-gradient(to top, #000 0%, rgba(0, 0, 0, 0.45) 52%, transparent 100%);
}
.composer-inner {
  position: relative;
  z-index: 16;
  width: 100%;
  max-width: calc(var(--chat-content-max-width, 900px) + 44px);
  margin: 0 auto;
  padding: 4px 22px calc(16px + var(--safe-bottom));
  pointer-events: none;
}
.composer-inner > * {
  pointer-events: auto;
}
.readonly-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 10px 14px;
  padding: 11px 14px 11px 15px;
  border-radius: 20px;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-composer-rim-top) var(--glass-composer-rim-side) var(--glass-composer-rim-bottom);
  background: var(--glass-composer-bg);
  background-clip: padding-box;
  box-shadow: var(--glass-composer-shadow);
  backdrop-filter: var(--glass-composer-blur);
  -webkit-backdrop-filter: var(--glass-composer-blur);
}
.ro-left {
  display: flex;
  align-items: center;
  gap: 9px;
  min-width: 0;
}
.ro-copy {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.ro-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  font-weight: 560;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.ro-ic {
  color: var(--accent-color);
  flex-shrink: 0;
}
.ro-actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-left: auto;
}
.ro-btw-btn {
  height: var(--ui-control-h);
  padding: 0 12px;
  font-size: 12.5px;
}
.ro-fork-btn {
  border-radius: var(--radius-pill);
  padding: 0 15px;
  font-size: 12.5px;
  font-weight: 600;
}
.spin {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to { transform: rotate(360deg); }
}

@media (max-width: 768px) {
  .composer-inner {
    padding: 4px 10px calc(10px + var(--safe-bottom));
  }
  .readonly-card {
    padding: 10px 12px;
    border-radius: 18px;
  }
  .ro-actions {
    width: 100%;
    justify-content: flex-end;
  }
  .ro-fork-btn {
    flex: 1;
  }
}
</style>
