<script setup lang="ts">
import { ref, watch } from 'vue'
import type { AgendaSlot } from '@/kernel/journal.generated'
import { t as tr } from '@/i18n'

const slot = defineModel<AgendaSlot>({ required: true })
const allDay = ref(Boolean((slot.value.start || slot.value.due)?.length === 10))
const dateDue = ref(slot.value.due ? slot.value.due.length === 10 : allDay.value)

watch(slot, value => {
  allDay.value = (value.start || value.due)?.length === 10
  dateDue.value = value.due ? value.due.length === 10 : allDay.value
})

function setMode(field: keyof AgendaSlot, dateOnly: boolean) {
  const value = slot.value[field]
  if (!value) return
  slot.value[field] = dateOnly ? value.slice(0, 10) : value.slice(0, 10) + (field === 'due' ? 'T17:00' : field === 'end' ? 'T10:00' : 'T09:00')
}
function changeMode() {
  setMode('start', allDay.value)
  setMode('end', allDay.value)
  if (!slot.value.due) dateDue.value = allDay.value
}
</script>

<template>
  <div class="grid">
    <label>{{ tr('开始') }}<input v-model="slot.start" :type="allDay ? 'date' : 'datetime-local'" /></label>
    <label>{{ tr('结束') }}<input v-model="slot.end" :type="allDay ? 'date' : 'datetime-local'" :min="slot.start" /></label>
    <label>{{ tr('截止') }}<input v-model="slot.due" :type="dateDue ? 'date' : 'datetime-local'" /></label>
  </div>
  <div class="row">
    <label class="check"><input v-model="allDay" type="checkbox" @change="changeMode" />{{ tr('全天') }}</label>
    <label class="check"><input v-model="dateDue" type="checkbox" @change="setMode('due', dateDue)" />{{ tr('截止只填日期') }}</label>
  </div>
</template>
