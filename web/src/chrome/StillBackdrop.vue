<script setup lang="ts">
defineProps<{ dark: boolean }>()
</script>

<template>
  <div class="still-backdrop" aria-hidden="true">
    <svg v-if="dark" class="sky" viewBox="0 0 240 160" fill="none" stroke="#acbeff" stroke-opacity=".24">
      <circle cx="158" cy="75" r="58" />
      <circle cx="158" cy="75" r="45" stroke-dasharray="1 7" />
      <ellipse cx="158" cy="75" rx="93" ry="22" transform="rotate(-24 158 75)" />
      <circle cx="158" cy="75" r="13" fill="#b4caff" fill-opacity=".32" />
      <circle cx="116" cy="115" r="3" fill="#ffe5a2" />
      <circle cx="192" cy="46" r="2" fill="#dbe9ff" />
    </svg>
    <template v-else>
      <svg class="sky" viewBox="0 0 240 160">
        <circle cx="158" cy="65" r="44" fill="none" stroke="#ecbb5e" stroke-opacity=".26" />
        <circle cx="158" cy="65" r="25" fill="#ffde91" fill-opacity=".5" />
        <circle cx="158" cy="65" r="19" fill="#fff8d8" />
        <path d="M15 143Q18 125 48 128C67 95 103 96 119 125Q151 116 163 137Q119 148 15 143Z" fill="#fff" opacity=".54" />
      </svg>
      <svg class="ridge" viewBox="0 0 540 340">
        <path d="M0 340L150 131L246 244L352 27Q357 19 363 28L522 340Z" fill="#8faed4" opacity=".28" />
        <path d="M357 23L352 134L314 155Z M357 23L363 28L522 340H365Z" fill="#fbfcff" opacity=".54" />
        <path d="M0 340Q88 271 200 276T540 286V340Z" fill="#ddedfc" opacity=".6" />
      </svg>
    </template>
  </div>
</template>

<style scoped>
.still-backdrop {
  position: fixed;
  inset: 0;
  pointer-events: none;
  contain: strict;
}
.sky {
  position: absolute;
  top: 38px;
  right: 0;
  width: clamp(124px, 20vw, 260px);
}
.ridge {
  position: absolute;
  bottom: 0;
  left: 0;
  width: min(62vw, 500px);
}
</style>
