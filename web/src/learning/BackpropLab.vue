<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { t } from '@/i18n'
const x = ref(3)
const w = ref(2)
const step = ref(0)
const z = computed(() => x.value * w.value)
const grad = computed(() => z.value * x.value)
watch([x,w], () => { step.value = 0 })
</script>
<template>
  <div class="lab">
    <div class="sheet">
      <div class="parameters">
        <label v-for="key in ['x','w']" :key="key">{{ key }} = {{ key === 'x' ? x : w }}
          <input v-if="key === 'x'" v-model.number="x" aria-label="x" type="range" min="-5" max="5" />
          <input v-else v-model.number="w" aria-label="w" type="range" min="-5" max="5" />
        </label>
      </div>
      <svg viewBox="0 0 520 218" role="img" :aria-label="t('前向传播与反向传播')">
        <g class="forward">
          <text x="260" y="22">{{ t('前向传播') }}</text>
          <path d="M111 67H184l-8 -5m8 5-8 5M330 67H403l-8 -5m8 5-8 5" />
          <text x="147" y="52">× {{ x < 0 ? '('+x+')' : x }}</text><text x="367" y="52">z² / 2</text>
          <text class="value" x="57" y="75">w = {{ w }}</text>
          <text class="value" x="260" y="75">z = {{ z }}</text>
          <text class="value" x="461" y="75">L = {{ z*z/2 }}</text>
        </g>
        <path d="M57 93V126 M260 93V126 M461 93V126" class="guide" />
        <g class="reverse">
          <path d="M403 153H330l8 -5m-8 5 8 5M184 153H111l8 -5m-8 5 8 5"/>
          <text x="367" y="137">× {{ step ? 'z' : '?' }}</text><text x="147" y="137">× {{ step > 1 ? 'x' : '?' }}</text>
          <text x="461" y="160">∂L/∂L = 1</text>
          <text x="260" y="160">∂L/∂z = {{ step ? z : '?' }}</text>
          <text x="57" y="160">∂L/∂w = {{ step > 1 ? grad : '?' }}</text>
          <text x="260" y="207">{{ t('反向传播') }}</text>
        </g>
      </svg>
      <div aria-live="polite">
        <p v-if="step === 0">{{ t('固定 x，先预测损失 L 对权重 w 的导数。') }}</p>
        <p v-else-if="step === 1">∂L/∂z = z = {{ z }}　{{ t('再看 z 对 w 的导数。') }}</p>
        <p v-else>∂L/∂w = (∂L/∂z)(∂z/∂w) = {{ z }} × ({{ x }}) = {{ grad }}</p>
      </div>
      <button type="button" @click="step = (step+1)%3">{{ step === 2 ? t('再推一次') : t('往回推一步') }}</button>
    </div>
  </div>
</template>
<style scoped>
.lab{height:100%;box-sizing:border-box;overflow:auto;display:grid;align-items:center;justify-items:center;padding:10px;background:var(--bg-surface);color:var(--ink-primary)}
.sheet{width:min(100%,690px);min-width:0;text-align:center}
.parameters,label{display:flex;justify-content:center;gap:14px;align-items:center}
label{flex:1;min-width:0;font:600 15px system-ui;gap:8px}
input{width:50%;min-width:44px;accent-color:var(--link-color)}
svg{width:100%;max-height:41vh;margin:20px 0}
text{text-anchor:middle;font:600 17px system-ui;fill:currentColor}
.value{font-size:21px}
.forward{color:var(--link-color)}
.reverse{color:var(--personal,#118579)}
path{stroke:currentColor;stroke-width:2;fill:none}
.guide{color:var(--ink-secondary);opacity:.4;stroke-dasharray:4 5}
p{margin:0 0 12px}
button{border:none;border-radius:9px;color:white;background:#116b60;padding:9px 18px;font:inherit;cursor:pointer}
@media(max-width:700px){svg{margin:8px 0}p{font-size:13px;margin-bottom:6px}button{font-size:13px;padding:6px 12px}}
</style>
