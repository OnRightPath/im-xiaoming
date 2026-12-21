<script setup lang="ts">
import { computed, ref } from 'vue'
import { KeyRound, Trash2 } from 'lucide-vue-next'
import { t as tr } from '@/i18n'
import { dispatchCommand } from '@/kernel/protocol'
import type { RelayProfile } from '@/kernel/types'
import { extractErrorMessage } from '@/utils/errorMessage'

const props = defineProps<{ provider: string; relays: RelayProfile[]; sandbox: boolean }>()
const relayId = defineModel<string>({ required: true })
const editing = defineModel<boolean>('editing', { required: true })
const emit = defineEmits<{ relays: [items: RelayProfile[]] }>()
const choices = computed(() => props.relays.filter(p => p.provider === props.provider && p.hasKey))
const selected = computed(() => choices.value.find(p => p.id === relayId.value))
const url = ref('')
const key = ref('')
const error = ref('')
const busy = ref(false)
const mode = ref<'add' | 'update' | 'delete'>('add')

function open(action: typeof mode.value | null) {
  key.value = ''
  url.value = ''
  error.value = ''
  editing.value = !!action
  if (action) mode.value = action
}

async function apply() {
  if (busy.value) return
  const current = mode.value === 'add' ? undefined : selected.value
  busy.value = true
  error.value = ''
  try {
    const removing = mode.value === 'delete'
    const res = await dispatchCommand<{ relay?: RelayProfile; relays: RelayProfile[] }>(
      removing ? 'admin.relay.delete' : 'admin.relay.upsert',
      removing ? { id: current?.id } : {
        id: current?.id,
        provider: props.provider,
        name: current?.name || new URL(url.value.trim()).hostname,
        baseUrl: current?.baseUrl || url.value.trim(),
        apiKey: key.value.trim(),
      },
    )
    emit('relays', res.relays)
    relayId.value = res.relay?.id || ''
    open(null)
  } catch (err: unknown) {
    error.value = extractErrorMessage(err, tr('保存中转站失败'))
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="set-field-group">
    <div class="relay-line">
      <span class="set-field-label">{{ tr('连接方式') }}</span>
      <span v-if="selected && !editing" class="relay-url">{{ selected.baseUrl }}</span>
    </div>
    <div v-if="!editing" class="relay-line">
      <select name="relay" class="field" :aria-label="tr('连接方式')" :value="relayId"
        @change="($event.target as HTMLSelectElement).value === '+'
          ? open('add') : relayId = ($event.target as HTMLSelectElement).value">
        <option value="">{{ sandbox ? tr('沙箱独立凭据') : tr('本机账号') }}</option>
        <option v-if="relayId && !selected" :value="relayId" disabled>{{ tr('中转站不可用') }}</option>
        <option v-for="p in choices" :key="p.id" :value="p.id">{{ p.name }}</option>
        <option value="+">＋ {{ tr('添加中转站') }}</option>
      </select>
      <template v-if="selected && provider === 'claude'">
        <button type="button" class="icon-btn" :aria-label="tr('更新密钥')" :title="tr('更新密钥')" @click="open('update')"><KeyRound :size="15" /></button>
        <button type="button" class="icon-btn" :aria-label="tr('删除中转站')" :title="tr('删除中转站')" @click="open('delete')"><Trash2 :size="15" /></button>
      </template>
    </div>
    <form v-else class="set-field-group" @submit.prevent="apply">
      <input v-if="mode === 'add'" v-model="url" class="field" name="relayUrl" type="url" required autocomplete="off" placeholder="https://relay.example.com" maxlength="1024" />
      <span v-else class="set-field-label">{{ selected?.name }} · {{ selected?.baseUrl }}</span>
      <input v-if="mode !== 'delete'" v-model="key" class="field" name="relayKey" type="password" autocomplete="new-password" required placeholder="API Key" maxlength="4096" />
      <span v-if="error" role="alert">{{ error }}</span>
      <div class="relay-line">
        <button type="submit" class="btn btn-primary btn-sm" :disabled="busy">
          {{ mode === 'delete' ? tr('确认删除') : mode === 'update' ? tr('更新中转站密钥') : tr('保存并选用') }}
        </button>
        <button type="button" class="btn btn-ghost btn-sm" :disabled="busy" @click="open(null)">{{ tr('取消') }}</button>
      </div>
    </form>
  </div>
</template>

<style scoped>
.relay-line { display: flex; align-items: center; gap: 6px; }
.relay-line .set-field-label { flex-shrink: 0; }
.relay-url { font-size: 11px; color: var(--ink-muted); overflow-wrap: anywhere; }
.relay-line select.field { flex: 1; min-width: 0; text-overflow: ellipsis; }
[role="alert"] { color: var(--danger); font-size: 12px; }
</style>
