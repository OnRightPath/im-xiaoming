<script setup lang="ts">
import { onMounted, onBeforeUnmount, watch } from 'vue'
import type { ConstellationPattern } from '../ambientDirector'
const props = defineProps<{ current: ConstellationPattern }>()
// A reproducible distribution leaves a darker corridor in the text column.
let seed = 18792
function random() {
  seed = (Math.imul(1664525, seed) + 1013904223) >>> 0
  return seed / 4294967296
}
const stars = Array.from({ length: 260 }, (_, i) => {
  const x = random() * 748,
    y = random() * 704,
    r = 0.28 + Math.pow(random(), 3.7) * 1.13
  const opacity = (0.18 + random() * 0.61) * Math.min(1, x / 196) * Math.min(1, (704 - y) / 146)
  return { x, y, r, opacity, ink: ['#e6f1ff', '#9dccff', '#e5e0ff', '#ffebb9'][i % 4], big: i % 15 === 0 }
})
const beam = (s: number) =>
  'M 0 ' + -s + ' Q .8 -.9 ' + 0.83 * s + ' 0 Q .8 .8 0 ' + s + ' Q -.8 .8 ' + -0.83 * s + ' 0 Q -.8 -.9 0 ' + -s

// Place the live chart and its glow together. Avoid moving it between streamed words.
let frame = 0
let ro: ResizeObserver | undefined
let dom: MutationObserver | undefined
let lastPose = ''
let lastAlpha = ''
function measure() {
  frame = 0
  const orbit = document.querySelector<SVGSVGElement>('.orbital-lights')
  const stage = document.querySelector<HTMLElement>('.scene-night')
  if (!orbit || !stage) return
  const svg = orbit.getBoundingClientRect()
  const screen = stage.getBoundingClientRect()
  const pane = document.querySelector('.dialogue-pane:not(.companion)')
  const z = svg.width / 640
  if (!z) return
  const narrow = screen.width < 850
  const cx = narrow
    ? screen.right - Math.min(141, screen.width * 0.37)
    : screen.right - Math.min(284, screen.width * 0.202)
  const cy = narrow
    ? screen.top + Math.max(screen.height * .45, screen.height - 234)
    : screen.top + Math.min(320, Math.max(241, screen.height * 0.355))
  const factor = narrow ? Math.min(1, screen.width / 515) : Math.min(1.23, screen.width / 1110)
  const points = props.current.stars
  const xs = points.map((s) => s.x),
    ys = points.map((s) => s.y)
  const minX = Math.min(...xs),
    maxX = Math.max(...xs),
    minY = Math.min(...ys),
    maxY = Math.max(...ys)
  const dx = (cx - svg.left - (minX + maxX) * factor * 0.5) / z
  const dy = (cy - svg.top - (minY + maxY) * factor * 0.5) / z
  const left = svg.left + z * dx + minX * factor - 25
  const top = svg.top + z * dy + minY * factor - 22
  const bottom = svg.top + z * dy + maxY * factor + 22
  const right = svg.left + z * dx + maxX * factor + 25
  const overlap = (r: DOMRect) => r.right > left && r.left < right && r.bottom > top && r.top < bottom
  const occupied = () =>
    !pane ||
    Array.from(pane.querySelectorAll('.prose,.actor-badge,.user-bubble,.perm-card,.ask-card,.code-card')).some(
      (el) => {
        if (!overlap(el.getBoundingClientRect())) return false
        if (!el.classList.contains('prose')) return true
        const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
        const range = document.createRange()
        while (walk.nextNode()) {
          range.selectNodeContents(walk.currentNode)
          if (Array.from(range.getClientRects()).some(overlap)) return true
        }
        return false
      },
    )
  const busy = occupied()
  const pose = 'translate(' + dx + 'px,' + dy + 'px) scale(' + factor / z + ')'
  const alpha = busy ? '.17' : '1'
  if (pose !== lastPose) {
    lastPose = pose
    stage.style.setProperty('--chart-pose', pose)
  }
  if (alpha !== lastAlpha) {
    lastAlpha = alpha
    stage.style.setProperty('--chart-alpha', alpha)
  }
}
function next() {
  if (!frame) frame = requestAnimationFrame(measure)
}
function isComposerNode(node: Node | null): boolean {
  const el = node instanceof Element ? node : node?.parentElement
  return Boolean(el && (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT' || el.closest('.composer-shell')))
}
function onScroll(e: Event) {
  if (e.target instanceof Node && isComposerNode(e.target)) return
  next()
}
onMounted(() => {
  const main = document.querySelector('.main-col')
  if (!main || typeof ResizeObserver === 'undefined') return
  ro = new ResizeObserver(next)
  for (const el of [main, ...main.querySelectorAll('.timeline-inner')]) ro.observe(el)
  dom = new MutationObserver((mutations) => {
    for (let i = 0; i < mutations.length; i++) {
      if (!isComposerNode(mutations[i].target)) {
        next()
        return
      }
    }
  })
  dom.observe(main.querySelector('.dialogue-pane') ?? main, {
    childList: true,
    subtree: true,
    characterData: true,
  })
  document.addEventListener('scroll', onScroll, { capture: true, passive: true })
  measure()
})
watch(() => props.current, next, { flush: 'post' })
onBeforeUnmount(() => {
  ro?.disconnect()
  dom?.disconnect()
  document.removeEventListener('scroll', onScroll, true)
  if (frame) cancelAnimationFrame(frame)
})
</script>
<template>
  <div class="polar-haze"></div>
  <svg class="sky-specks" viewBox="0 0 748 704" preserveAspectRatio="xMaxYMin meet">
    <defs>
      <radialGradient id="speckHalo">
        <stop stop-color="#a4ddff" stop-opacity=".58" />
        <stop offset=".28" stop-color="#6ca8ff" stop-opacity=".20" />
        <stop offset="1" stop-color="#5495ff" stop-opacity="0" />
      </radialGradient>
      <radialGradient id="goldHalo">
        <stop stop-color="#fffce9" />
        <stop offset=".12" stop-color="#fff2be" stop-opacity=".83" />
        <stop offset=".36" stop-color="#f2cc76" stop-opacity=".26" />
        <stop offset="1" stop-color="#ffb454" stop-opacity="0" />
      </radialGradient>
    </defs>
    <g v-for="(s, i) in stars" :key="i" :transform="'translate(' + s.x + ',' + s.y + ')'" :opacity="s.opacity">
      <circle v-if="s.big" r="11" fill="url(#speckHalo)" />
      <circle :r="s.r" :fill="s.ink" />
      <path
        v-if="s.big"
        :d="beam(4.7)"
        fill="#f6fbff"
        class="star-throb"
        :style="{ animationDelay: -(i % 17) * 0.65 + 's' }"
      />
    </g>
  </svg>
  <svg class="orbit-svg orbital-lights" viewBox="0 0 640 640" preserveAspectRatio="xMaxYMin meet">
    <defs>
      <linearGradient id="sky-limb">
        <stop stop-color="#9cacff" stop-opacity="0" />
        <stop offset=".52" stop-color="#b2e2ff" stop-opacity=".47" />
        <stop offset="1" stop-color="#ffe1a4" stop-opacity=".12" />
      </linearGradient>
      <radialGradient id="goldWash">
        <stop stop-color="#ffd886" stop-opacity=".3" />
        <stop offset="1" stop-color="#ffba82" stop-opacity="0" />
      </radialGradient>
    </defs>
    <g transform="translate(590 52)" class="pole">
      <circle r="66" fill="url(#goldWash)" />
      <circle r="22" fill="none" stroke="#ffedbc" stroke-opacity=".36" stroke-width=".7" />
      <circle r="27" fill="none" stroke="#f9deaa" stroke-dasharray="1 6.07" stroke-opacity=".54" />
      <circle r="16" fill="url(#goldHalo)" />
      <path :d="beam(13)" class="star-throb" fill="#fff5c9" />
    </g>
    <path d="M380 52 A210 210 0 0 0 590 262" fill="none" stroke="url(#sky-limb)" stroke-width="1" />
    <g class="sky-map" :key="current.id">
      <g
        v-for="edge in current.edges"
        :key="edge.id"
        :transform="'translate(' + edge.x1 + ',' + edge.y1 + ') rotate(' + edge.angleDeg + ')'"
      >
        <line :x2="edge.length" stroke="#c6d9ff" stroke-opacity=".30" stroke-width="1.05" />
      </g>
      <g v-for="(s, i) in current.stars" :key="s.id" :transform="'translate(' + s.x + ',' + s.y + ')'">
        <circle :r="s.r * 7" :fill="i < 3 ? 'url(#speckHalo)' : 'url(#goldHalo)'" :opacity="i < 3 ? 0.85 : 0.44" />
        <path
          :d="beam(s.r * 3.3)"
          :fill="i < 3 ? '#a4e0ff' : '#ffe4a1'"
          class="star-throb"
          :style="{ animationDelay: -i * 0.93 + 's' }"
        />
        <circle :r="s.r * 0.9" :fill="i < 3 ? '#d7eeff' : '#fff1c7'" />
      </g>
    </g>
  </svg>
</template>
