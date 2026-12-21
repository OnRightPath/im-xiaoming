<script setup lang="ts">
import { t as tr } from '@/i18n'
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { AlertCircle, ArrowRight, Check, Eye, EyeOff, KeyRound, Moon, Sun, User } from 'lucide-vue-next'
import { useAuthStore } from '@/stores/auth'
import { extractErrorMessage } from '@/utils/errorMessage'
import LoginNarrativeScene from './LoginNarrativeScene.vue'

const props = withDefaults(
  defineProps<{
    exiting?: boolean
  }>(),
  {
    exiting: false,
  },
)

const emit = defineEmits<{
  igniting: [value: boolean]
  loginStart: []
}>()

const auth = useAuthStore()
const username = ref('')
const password = ref('')
const showPassword = ref(false)
const capsLockOn = ref(false)
const focusedField = ref<'username' | 'password' | null>(null)
const error = ref('')
const errorKey = ref(0)
const loading = ref(false)

const sceneRef = ref<InstanceType<typeof LoginNarrativeScene> | null>(null)
const passwordInputEl = ref<HTMLInputElement | null>(null)
const impulseTick = ref(0)

// Direct GPU layer transform on rAF (zero Vue re-renders, zero CSS custom property cascade!)
let rafId = 0
let pendingPx = 0
let pendingPy = 0

function flushParallax() {
  rafId = 0
  sceneRef.value?.setParallax(pendingPx, pendingPy)
}

function scheduleParallax(nx: number, ny: number) {
  if (!sceneRef.value) return
  pendingPx = nx
  pendingPy = ny
  if (!rafId && typeof requestAnimationFrame === 'function') {
    rafId = requestAnimationFrame(flushParallax)
  }
}

const clockText = ref('')
const pageHidden = ref(typeof document !== 'undefined' ? document.visibilityState === 'hidden' : false)
let clockTimer: number | null = null

function updateClock() {
  const now = new Date()
  const hh = String(now.getHours()).padStart(2, '0')
  const mm = String(now.getMinutes()).padStart(2, '0')
  clockText.value = `${hh}:${mm}`
}

function stopClockTimer() {
  if (clockTimer !== null) {
    window.clearInterval(clockTimer)
    clockTimer = null
  }
}

function startClockTimer() {
  stopClockTimer()
  if (pageHidden.value || typeof window === 'undefined') return
  clockTimer = window.setInterval(updateClock, 15000)
}

function onVisibilityChange() {
  if (typeof document === 'undefined') return
  const hidden = document.visibilityState === 'hidden'
  pageHidden.value = hidden
  if (hidden) {
    stopClockTimer()
    if (rafId && typeof cancelAnimationFrame === 'function') {
      cancelAnimationFrame(rafId)
      rafId = 0
    }
  } else {
    updateClock()
    startClockTimer()
  }
}

const isDark = computed(() => auth.theme === 'dark')
const isReadyToSubmit = computed(() => Boolean(username.value.trim() && password.value))

const sceneReadiness = computed(() => {
  if (props.exiting || loading.value) return 3
  if (isReadyToSubmit.value) return 2
  if (focusedField.value !== null || Boolean(username.value.trim() || password.value)) return 1
  return 0
})

const editorialCopy = computed(() =>
  isDark.value
    ? {
        place: tr("极地星盘"),
        lineTop: tr("星盘就位"),
        lineLead: tr("点灯"),
        lineAccent: tr("开工"),
      }
    : {
        place: tr("冰川前哨"),
        lineTop: tr("天光微亮"),
        lineLead: tr("推门"),
        lineAccent: tr("开工"),
      },
)

watch([username, password], () => {
  if (error.value) error.value = ''
})

function onPagePointerMove(e: PointerEvent) {
  if (!sceneRef.value || props.exiting || e.pointerType !== 'mouse') return
  const vw = window.innerWidth || 1440
  const vh = window.innerHeight || 900
  const nx = Math.max(-1, Math.min(1, (e.clientX / vw) * 2 - 1))
  const ny = Math.max(-1, Math.min(1, (e.clientY / vh) * 2 - 1))
  scheduleParallax(nx, ny)
}

function onPagePointerLeave() {
  scheduleParallax(0, 0)
}

function onSceneClick(e: MouseEvent) {
  if (!sceneRef.value || props.exiting) return
  const target = e.target as HTMLElement | null
  if (target?.closest('.login-card, .theme-orb')) return
  impulseTick.value++
}

function onPasswordKeyState(e: KeyboardEvent) {
  if (typeof e.getModifierState === 'function') {
    capsLockOn.value = e.getModifierState('CapsLock')
  }
}

function onUsernameEnter(e: KeyboardEvent) {
  if (username.value.trim() && !password.value) {
    e.preventDefault()
    passwordInputEl.value?.focus()
  }
}

async function submit() {
  if (loading.value || props.exiting) return
  error.value = ''
  loading.value = true
  emit('loginStart')
  emit('igniting', true)
  try {
    await auth.login(username.value.trim(), password.value)
  } catch (e: unknown) {
    error.value = extractErrorMessage(e, tr("用户名或密码不正确"))
    errorKey.value++
    emit('igniting', false)
  } finally {
    loading.value = false
  }
}

onMounted(() => {
  pageHidden.value = typeof document !== 'undefined' ? document.visibilityState === 'hidden' : false
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
  updateClock()
  startClockTimer()
})

onBeforeUnmount(() => {
  if (typeof document !== 'undefined') {
    document.removeEventListener('visibilitychange', onVisibilityChange)
  }
  if (rafId && typeof cancelAnimationFrame === 'function') cancelAnimationFrame(rafId)
  stopClockTimer()
  emit('igniting', false)
})
</script>

<template>
  <div
    class="login-page"
    :class="{ 'is-dark': isDark, 'is-exiting': exiting, 'page-hidden': pageHidden }"
    data-native-drag="true"
    @pointermove="onPagePointerMove"
    @pointerleave="onPagePointerLeave"
    @click="onSceneClick"
  >
    <LoginNarrativeScene
      v-if="auth.visualStyle === 'flow'"
      ref="sceneRef"
      :is-dark="isDark"
      :readiness="sceneReadiness"
      :impulse-tick="impulseTick"
      :exiting="exiting"
    />

    <!-- Quiet Viewport-Corner Day/Night Orb -->
    <button
      type="button"
      class="theme-orb"
      data-native-no-drag="true"
      :title="isDark ? tr('切换至日间冰川') : tr('切换至夜间星盘')"
      :aria-label="isDark ? tr('切换至日间冰川') : tr('切换至夜间星盘')"
      @click="auth.toggleTheme"
    >
      <Sun v-if="isDark" :size="15" :stroke-width="1.8" />
      <Moon v-else :size="15" :stroke-width="1.8" />
    </button>

    <main class="login-stage">
      <!-- Left Interwoven Celestial + Editorial Typography Art -->
      <section class="editorial-col" :class="[`stage-level-${sceneReadiness}`]" :aria-label="tr('场景导语')">
        <!-- Daytime: Sculptural Rising Sun & Morning Horizon woven into typography -->
        <svg
          v-if="!isDark"
          class="celestial-emblem emblem-day"
          viewBox="0 0 380 230"
          fill="none"
          aria-hidden="true"
        >
          <defs>
            <radialGradient id="cb-em-sun-halo" cx="50%" cy="50%" r="50%">
              <stop offset="0%" stop-color="rgba(255, 224, 146, 0.56)" />
              <stop offset="46%" stop-color="rgba(252, 206, 120, 0.22)" />
              <stop offset="100%" stop-color="rgba(252, 206, 120, 0)" />
            </radialGradient>
            <linearGradient id="cb-em-sun-disc" x1="50%" y1="0%" x2="50%" y2="100%">
              <stop offset="0%" stop-color="#fff8df" />
              <stop offset="48%" stop-color="#f7c86c" />
              <stop offset="100%" stop-color="rgba(226, 144, 52, 0.48)" />
            </linearGradient>
            <linearGradient id="cb-em-horizon" x1="0%" y1="0%" x2="100%" y2="0%">
              <stop offset="0%" stop-color="rgba(218, 148, 52, 0)" />
              <stop offset="22%" stop-color="rgba(218, 148, 52, 0.72)" />
              <stop offset="68%" stop-color="rgba(76, 118, 168, 0.34)" />
              <stop offset="100%" stop-color="rgba(76, 118, 168, 0)" />
            </linearGradient>
            <linearGradient id="cb-em-cloud" x1="0%" y1="0%" x2="100%" y2="0%">
              <stop offset="0%" stop-color="rgba(255, 255, 255, 0.14)" />
              <stop offset="45%" stop-color="rgba(255, 253, 248, 0.76)" />
              <stop offset="100%" stop-color="rgba(255, 255, 255, 0)" />
            </linearGradient>
            <clipPath id="cb-em-above-horizon">
              <rect x="0" y="-80" width="380" height="202" />
            </clipPath>
          </defs>

          <g class="em-sun-ascent-x">
            <g class="em-sun-ascent-y">
              <circle cx="96" cy="118" r="88" fill="url(#cb-em-sun-halo)" class="em-sun-halo em-halo-breathe" />

              <g class="em-dawn-arc-sway">
                <path
                  d="M 28 122 A 68 68 0 0 1 164 122"
                  stroke="rgba(218, 152, 58, 0.34)"
                  stroke-width="1"
                  stroke-dasharray="3 6"
                />
                <g class="em-sun-rays" stroke="rgba(212, 144, 52, 0.44)" stroke-width="1.15" stroke-linecap="round">
                  <line x1="96" y1="36" x2="96" y2="48" />
                  <line x1="52" y1="50" x2="60" y2="60" />
                  <line x1="140" y1="50" x2="132" y2="60" />
                  <line x1="26" y1="84" x2="37" y2="90" />
                  <line x1="166" y1="84" x2="155" y2="90" />
                </g>
              </g>

              <g :clip-path="exiting ? undefined : 'url(#cb-em-above-horizon)'">
                <g class="em-sun-rise">
                  <circle cx="96" cy="126" r="46" fill="url(#cb-em-sun-disc)" />
                  <circle cx="96" cy="126" r="45.5" stroke="rgba(255, 250, 232, 0.78)" stroke-width="1" />
                </g>
              </g>
            </g>
          </g>

          <g class="em-horizon-base">
            <line x1="12" y1="122" x2="348" y2="122" stroke="url(#cb-em-horizon)" stroke-width="1.3" />
            <line x1="60" y1="130" x2="132" y2="130" stroke="rgba(232, 166, 68, 0.36)" stroke-width="1.5" stroke-linecap="round" />
            <line x1="74" y1="137" x2="118" y2="137" stroke="rgba(232, 166, 68, 0.22)" stroke-width="1.1" stroke-linecap="round" />
            <path
              d="M 16 116 C 34 114, 48 106, 66 106 C 78 106, 86 111, 98 113 C 114 115, 128 117, 144 118 C 112 121, 56 121, 16 119 Z"
              fill="url(#cb-em-cloud)"
              class="em-cloud-drift"
            />
          </g>
        </svg>

        <!-- Nighttime: Sculpted Crescent Moon & Starlight Orbit -->
        <svg
          v-else
          class="celestial-emblem emblem-night"
          viewBox="0 0 380 230"
          fill="none"
          aria-hidden="true"
        >
          <defs>
            <radialGradient id="cb-em-moon-halo" cx="50%" cy="50%" r="50%">
              <stop offset="0%" stop-color="rgba(182, 198, 255, 0.32)" />
              <stop offset="46%" stop-color="rgba(150, 166, 245, 0.12)" />
              <stop offset="100%" stop-color="rgba(150, 166, 245, 0)" />
            </radialGradient>
            <linearGradient id="cb-em-moon-fill" x1="18%" y1="12%" x2="88%" y2="88%">
              <stop offset="0%" stop-color="#fff8e0" />
              <stop offset="52%" stop-color="#dce6ff" />
              <stop offset="100%" stop-color="#96a6f5" />
            </linearGradient>
            <linearGradient id="cb-em-orbit" x1="0%" y1="100%" x2="100%" y2="0%">
              <stop offset="0%" stop-color="rgba(246, 196, 102, 0)" />
              <stop offset="28%" stop-color="rgba(246, 196, 102, 0.56)" />
              <stop offset="66%" stop-color="rgba(158, 174, 248, 0.44)" />
              <stop offset="100%" stop-color="rgba(158, 174, 248, 0)" />
            </linearGradient>
            <linearGradient id="cb-em-night-axis" x1="0%" y1="0%" x2="100%" y2="0%">
              <stop offset="0%" stop-color="rgba(150, 166, 245, 0)" />
              <stop offset="24%" stop-color="rgba(184, 198, 255, 0.38)" />
              <stop offset="72%" stop-color="rgba(246, 196, 102, 0.24)" />
              <stop offset="100%" stop-color="rgba(246, 196, 102, 0)" />
            </linearGradient>
            <mask id="cb-em-crescent-mask">
              <rect x="0" y="0" width="380" height="230" fill="#ffffff" />
              <circle cx="106" cy="70" r="35" fill="#000000" />
            </mask>
          </defs>

          <g class="em-moon-ascent-x">
            <g class="em-moon-ascent-y">
              <circle cx="88" cy="84" r="82" fill="url(#cb-em-moon-halo)" class="em-moon-halo em-halo-breathe" />

              <path
                d="M 18 148 C 72 142, 162 114, 248 64 C 282 44, 314 30, 344 24"
                stroke="url(#cb-em-orbit)"
                stroke-width="1.15"
                stroke-linecap="round"
              />
              <g class="em-orbit-ring-drift">
                <circle
                  cx="88"
                  cy="84"
                  r="60"
                  stroke="rgba(176, 194, 248, 0.16)"
                  stroke-width="0.95"
                  stroke-dasharray="3 7"
                />
              </g>

              <g class="em-orbit-bead">
                <circle cx="0" cy="0" r="5" fill="rgba(255, 232, 168, 0.24)" />
                <circle cx="0" cy="0" r="1.9" fill="#fff4cf" />
              </g>

              <circle cx="88" cy="84" r="40" fill="url(#cb-em-moon-fill)" mask="url(#cb-em-crescent-mask)" />

              <g class="em-star-glint">
                <path d="M 118 68 L 120.2 73.8 L 126 76 L 120.2 78.2 L 118 84 L 115.8 78.2 L 110 76 L 115.8 73.8 Z" fill="#fff4cf" />
              </g>
              <g class="em-star-glint em-star-delay">
                <path d="M 304 28 L 305.4 31.6 L 309 33 L 305.4 34.4 L 304 38 L 302.6 34.4 L 299 33 L 302.6 31.6 Z" fill="#dce6ff" opacity="0.88" />
              </g>
              <circle cx="152" cy="112" r="1.8" fill="rgba(255, 232, 168, 0.85)" />
              <circle cx="42" cy="144" r="1.5" fill="rgba(186, 202, 255, 0.72)" />
            </g>
          </g>

          <line x1="18" y1="142" x2="338" y2="142" stroke="url(#cb-em-night-axis)" stroke-width="1" class="em-horizon-base" />
        </svg>

        <div class="coord-spine">
          <span class="coord-rule" aria-hidden="true" />
          <span class="coord-place">{{ editorialCopy.place }}</span>
          <span class="coord-sep" aria-hidden="true">/</span>
          <span class="coord-time">{{ clockText }}</span>
        </div>

        <h2 class="poster-title">
          <span class="poster-line-top">{{ editorialCopy.lineTop }}</span>
          <span class="poster-line-bottom">
            <span class="poster-lead">{{ editorialCopy.lineLead }}</span>
            <span class="poster-accent">{{ editorialCopy.lineAccent }}</span>
          </span>
        </h2>
      </section>

      <!-- Right Pure Liquid Glass Crystal Card (GPU-light frosted blur, zero repaint overlays) -->
      <form
        class="login-card"
        :class="{ 'is-loading': loading, 'is-confirmed': exiting }"
        data-native-no-drag="true"
        @submit.prevent="submit"
      >
        <header class="card-brand">
          <svg class="brand-mark" viewBox="14 14 92 92" fill="none" aria-hidden="true">
            <defs>
              <linearGradient id="cb-brand-day" x1="15%" y1="5%" x2="85%" y2="95%">
                <stop offset="0%" stop-color="#21426d" />
                <stop offset="56%" stop-color="#3c6ea8" />
                <stop offset="100%" stop-color="#699fd4" />
              </linearGradient>
              <linearGradient id="cb-brand-orb-day" x1="15%" y1="10%" x2="85%" y2="90%">
                <stop offset="0%" stop-color="#f2c465" />
                <stop offset="100%" stop-color="#cf8f2c" />
              </linearGradient>
              <linearGradient id="cb-brand-night" x1="15%" y1="5%" x2="85%" y2="95%">
                <stop offset="0%" stop-color="#f2f6ff" />
                <stop offset="58%" stop-color="#cfdff8" />
                <stop offset="100%" stop-color="#9db8e8" />
              </linearGradient>
              <linearGradient id="cb-brand-orb-night" x1="15%" y1="10%" x2="85%" y2="90%">
                <stop offset="0%" stop-color="#fff0bc" />
                <stop offset="52%" stop-color="#f5c96e" />
                <stop offset="100%" stop-color="#dfa442" />
              </linearGradient>
            </defs>
            <path
              d="M24.20,51.13 C27.13,33.71 44.06,21.25 61.36,21.88 C79.19,22.53 94.77,36.73 95.76,54.79 C96.62,70.57 84.89,86.56 68.20,86.30 C64.28,86.39 61.03,83.28 60.94,79.36 C60.85,75.44 63.95,72.19 67.87,72.10 C75.59,71.45 79.74,62.97 79.00,55.99 C78.00,46.51 69.66,39.45 60.41,38.59 C49.42,37.56 40.12,44.62 35.94,54.42 C35.04,57.66 31.67,59.56 28.42,58.65 C25.18,57.74 23.29,54.37 24.20,51.13 Z"
              :fill="isDark ? 'url(#cb-brand-night)' : 'url(#cb-brand-day)'"
            />
            <circle
              cx="43.12"
              cy="88.55"
              r="9.60"
              :fill="isDark ? 'url(#cb-brand-orb-night)' : 'url(#cb-brand-orb-day)'"
            />
          </svg>
          <h1 class="brand-title">im 小明</h1>
        </header>

        <div class="slots-group">
          <div class="slot-box" :class="{ focused: focusedField === 'username' }">
            <User :size="15.5" :stroke-width="1.8" class="slot-icon" aria-hidden="true" />
            <input
              v-model="username"
              class="slot-input"
              :aria-label="tr('用户名')"
              autocomplete="username"
              autocapitalize="none"
              spellcheck="false"
              :placeholder="tr('用户名')"
              :disabled="exiting"
              required
              @focus="focusedField = 'username'"
              @blur="focusedField === 'username' && (focusedField = null)"
              @keydown.enter="onUsernameEnter"
            />
          </div>

          <div
            class="slot-box"
            :class="{
              focused: focusedField === 'password',
              'has-value': Boolean(password),
            }"
          >
            <KeyRound :size="15.5" :stroke-width="1.8" class="slot-icon" aria-hidden="true" />
            <input
              ref="passwordInputEl"
              v-model="password"
              :type="showPassword ? 'text' : 'password'"
              class="slot-input"
              :aria-label="tr('密码')"
              autocomplete="current-password"
              :placeholder="tr('密码')"
              :disabled="exiting"
              required
              @focus="focusedField = 'password'"
              @blur="focusedField === 'password' && (focusedField = null)"
              @keydown="onPasswordKeyState"
              @keyup="onPasswordKeyState"
            />
            <span v-if="capsLockOn" class="caps-dot" :title="tr('大写锁定已开启')">A</span>
            <button
              type="button"
              class="pwd-toggle"
              :aria-label="showPassword ? tr('隐藏密码') : tr('显示密码')"
              :title="showPassword ? tr('隐藏密码') : tr('显示密码')"
              @click="showPassword = !showPassword"
            >
              <EyeOff v-if="showPassword" :size="14" :stroke-width="1.8" />
              <Eye v-else :size="14" :stroke-width="1.8" />
            </button>
          </div>
        </div>

        <Transition name="err-fade">
          <div v-if="error" :key="errorKey" class="err-bar" role="alert">
            <AlertCircle :size="14" :stroke-width="1.9" class="err-icon" />
            <span>{{ error }}</span>
          </div>
        </Transition>

        <button
          type="submit"
          class="btn login-submit"
          :class="{ ready: isReadyToSubmit, loading, confirmed: exiting }"
          :disabled="loading || exiting"
        >
          <span v-if="loading" class="submit-comet" aria-hidden="true" />
          <span v-if="exiting" class="confirm-flash" aria-hidden="true" />
          <Check v-if="exiting" :size="15" :stroke-width="2.4" aria-hidden="true" />
          <span class="submit-label">{{ exiting ? tr("进入中") : loading ? tr("正在进入…") : tr("进入工作台") }}</span>
          <ArrowRight v-if="!loading && !exiting" :size="15" :stroke-width="2" class="submit-arrow" aria-hidden="true" />
        </button>
      </form>
    </main>
  </div>
</template>

<style scoped>
.login-page {
  position: relative;
  z-index: 2;
  min-height: 100%;
  min-height: 100dvh;
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: max(28px, var(--safe-top)) max(32px, var(--safe-right)) max(28px, var(--safe-bottom)) max(32px, var(--safe-left));
  overflow-y: auto;
  overflow-x: hidden;
  background: transparent;
}
.login-page.is-exiting {
  position: fixed;
  inset: 0;
  z-index: 30;
  pointer-events: none;
  overflow: hidden;
}

.theme-orb {
  position: fixed;
  top: max(18px, var(--safe-top));
  right: max(20px, var(--safe-right));
  z-index: 20;
  width: 36px;
  height: 36px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-secondary, var(--ink-secondary));
  background: var(--glass-pill-bg);
  background-clip: padding-box;
  border-width: 1px;
  border-style: solid;
  border-color: var(--glass-rim-border-top) var(--glass-rim-border-side) var(--glass-rim-border-bottom);
  box-shadow: var(--glass-pill-shadow);
  backdrop-filter: blur(10px) saturate(140%);
  -webkit-backdrop-filter: blur(10px) saturate(140%);
  opacity: 0.84;
  transition: opacity 200ms var(--ease-out), transform 220ms var(--ease-tactile), color 160ms var(--ease-out);
}
.theme-orb:hover {
  opacity: 1;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: var(--glass-pill-bg-hover);
  box-shadow: var(--glass-pill-shadow-hover);
}
.login-page.is-exiting .theme-orb {
  opacity: 0;
  transform: translateY(-8px) scale(0.92);
}

.login-stage {
  position: relative;
  z-index: 4;
  width: 100%;
  max-width: 1080px;
  display: grid;
  grid-template-columns: minmax(0, 1.24fr) minmax(344px, 384px);
  gap: clamp(32px, 6vw, 96px);
  align-items: center;
  animation: stageEnter 440ms var(--ease-tactile);
}

@keyframes stageEnter {
  from {
    opacity: 0;
    transform: translateY(8px);
  }
  to {
    opacity: 1;
    transform: none;
  }
}

/* ==========================================================================
   LEFT INTERWOVEN CELESTIAL + EDITORIAL TYPOGRAPHY ART
   ========================================================================== */
.editorial-col {
  position: relative;
  padding-top: 28px;
  padding-bottom: clamp(118px, 20vh, 206px);
  padding-left: clamp(14px, 2vw, 30px);
  user-select: none;
  pointer-events: none;
}

.celestial-emblem {
  position: absolute;
  top: -28px;
  left: -26px;
  width: clamp(320px, 31vw, 410px);
  height: auto;
  pointer-events: none;
  z-index: 0;
  overflow: visible;
  will-change: transform, opacity;
}

.em-halo-breathe {
  transform-box: fill-box;
  transform-origin: center;
  animation: emHaloPulse 6.4s ease-in-out infinite alternate;
}
@keyframes emHaloPulse {
  0% { opacity: 0.78; transform: scale(0.97); }
  100% { opacity: 1; transform: scale(1.05); }
}

.em-dawn-arc-sway {
  transform-box: view-box;
  transform-origin: 96px 122px;
  animation: emArcSway 16s ease-in-out infinite alternate;
}
@keyframes emArcSway {
  0% { transform: rotate(-4.5deg); }
  100% { transform: rotate(4.5deg); }
}

.em-cloud-drift {
  animation: emCloudGlide 12s ease-in-out infinite alternate;
}
@keyframes emCloudGlide {
  0% { transform: translateX(-6px); }
  100% { transform: translateX(8px); }
}

.em-orbit-ring-drift {
  transform-box: view-box;
  transform-origin: 88px 84px;
  animation: emOrbitSpin 44s linear infinite;
}
@keyframes emOrbitSpin {
  0% { transform: rotate(0deg); }
  100% { transform: rotate(360deg); }
}

.em-orbit-bead {
  animation: emOrbitBeadCruise 11.5s ease-in-out infinite;
}
@keyframes emOrbitBeadCruise {
  0% { transform: translate(22px, 147px); opacity: 0; }
  14% { opacity: 0.92; }
  38% { transform: translate(116px, 125px); opacity: 1; }
  66% { transform: translate(222px, 78px); opacity: 0.96; }
  88% { opacity: 0.72; }
  100% { transform: translate(334px, 26px); opacity: 0; }
}

.em-sun-rise {
  transition: transform 520ms var(--ease-tactile);
  transform: translateY(0);
}
.stage-level-1 .em-sun-rise { transform: translateY(-5px); }
.stage-level-2 .em-sun-rise { transform: translateY(-10px); }
.stage-level-3 .em-sun-rise { transform: translateY(-14px); }

.em-sun-rays {
  opacity: 0.72;
  transition: opacity 420ms var(--ease-tactile);
}
.stage-level-2 .em-sun-rays,
.stage-level-3 .em-sun-rays {
  opacity: 1;
}

.em-star-glint {
  transform-box: fill-box;
  transform-origin: center;
  animation: emblemSparkle 3.8s ease-in-out infinite alternate;
}
.em-star-delay {
  animation-delay: 1.5s;
}
@keyframes emblemSparkle {
  0% { opacity: 0.56; transform: scale(0.88); }
  100% { opacity: 1; transform: scale(1.14); }
}

/* ==========================================================================
   CRISP 60FPS EXIT CHOREOGRAPHY (snappy card peel -> GPU sun ascent)
   ========================================================================== */
.login-page.is-exiting .coord-spine,
.login-page.is-exiting .poster-title {
  animation: editorialExit 220ms cubic-bezier(0.4, 0, 0.2, 1) forwards;
}
@keyframes editorialExit {
  0% { transform: translate3d(0, 0, 0); opacity: 1; }
  100% { transform: translate3d(-18px, -12px, 0); opacity: 0; }
}

.login-page.is-exiting .em-horizon-base {
  animation: horizonFadeOut 200ms ease-out forwards;
}
@keyframes horizonFadeOut {
  0% { opacity: 1; }
  100% { opacity: 0; }
}

/* Daytime: Mathematically Continuous Parabolic Sun Ascent (Split X/Y 0%->100%, ZERO mid-flight braking!) */
.login-page.is-exiting .em-sun-ascent-x {
  animation:
    sunAscentX 480ms cubic-bezier(0.30, 0.04, 0.22, 1) 20ms forwards,
    sunAscentFade 480ms linear 20ms forwards;
}
.login-page.is-exiting .em-sun-ascent-y {
  transform-box: fill-box;
  transform-origin: center;
  animation: sunAscentY 480ms cubic-bezier(0.16, 0.88, 0.34, 1) 20ms forwards;
}
@keyframes sunAscentX {
  0% { transform: translateX(0); }
  100% { transform: translateX(920px); }
}
@keyframes sunAscentY {
  0% { transform: translateY(0) scale(1); }
  100% { transform: translateY(-186px) scale(0.66); }
}
@keyframes sunAscentFade {
  0%, 66% { opacity: 1; }
  100% { opacity: 0; }
}

/* Nighttime: Continuous Parabolic Moon Ascent (Split X/Y 0%->100%, ZERO mid-flight braking!) */
.login-page.is-exiting .em-moon-ascent-x {
  animation:
    moonAscentX 460ms cubic-bezier(0.28, 0.06, 0.24, 1) 20ms forwards,
    moonAscentFade 460ms linear 20ms forwards;
}
.login-page.is-exiting .em-moon-ascent-y {
  transform-box: fill-box;
  transform-origin: center;
  animation: moonAscentY 460ms cubic-bezier(0.16, 0.86, 0.34, 1) 20ms forwards;
}
@keyframes moonAscentX {
  0% { transform: translateX(0); }
  100% { transform: translateX(210px); }
}
@keyframes moonAscentY {
  0% { transform: translateY(0) scale(1); }
  100% { transform: translateY(-102px) scale(0.82); }
}
@keyframes moonAscentFade {
  0%, 48% { opacity: 1; }
  100% { opacity: 0; }
}

/* Card peels out first (220ms) and drops backdrop-filter immediately so dolly-in is 100% blur-free */
.login-page.is-exiting .login-card {
  backdrop-filter: none;
  -webkit-backdrop-filter: none;
  animation: cardExitOut 230ms cubic-bezier(0.4, 0, 0.2, 1) 40ms forwards;
}
@keyframes cardExitOut {
  0% { transform: translate3d(0, 0, 0) scale(1); opacity: 1; }
  100% { transform: translate3d(28px, -14px, 0) scale(0.96); opacity: 0; }
}

.coord-spine {
  position: relative;
  z-index: 2;
  display: inline-flex;
  align-items: center;
  gap: 10px;
  margin-left: clamp(114px, 10.5vw, 146px);
  margin-bottom: 18px;
  font-size: 11.5px;
  font-weight: 500;
  letter-spacing: 0.18em;
  color: rgba(54, 78, 110, 0.82);
}
.login-page.is-dark .coord-spine {
  color: rgba(182, 198, 232, 0.74);
}

.coord-rule {
  width: 22px;
  height: 1px;
  background: linear-gradient(90deg, rgba(212, 146, 52, 0.85) 0%, rgba(72, 110, 158, 0.25) 100%);
}
.login-page.is-dark .coord-rule {
  background: linear-gradient(90deg, rgba(245, 194, 96, 0.86) 0%, rgba(150, 166, 245, 0.28) 100%);
}

.coord-sep {
  opacity: 0.36;
}
.coord-time {
  font-family: var(--font-mono);
  font-variant-numeric: tabular-nums;
  letter-spacing: 0.08em;
  opacity: 0.82;
}

.poster-title {
  position: relative;
  z-index: 2;
  margin: 0;
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.poster-line-top {
  display: block;
  padding-left: clamp(54px, 5.2vw, 76px);
  font-size: clamp(32px, 3.5vw, 46px);
  font-weight: 300;
  line-height: 1.16;
  letter-spacing: 0.12em;
  background: linear-gradient(112deg, #273e5f 0%, #446794 54%, #6d90ba 100%);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}
.login-page.is-dark .poster-line-top {
  background: linear-gradient(112deg, #e4ecff 0%, #adbeec 58%, #7e92c8 100%);
  -webkit-background-clip: text;
  background-clip: text;
}

.poster-line-bottom {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  padding-left: clamp(92px, 9.2vw, 134px);
  font-size: clamp(40px, 4.6vw, 60px);
  font-weight: 700;
  line-height: 1.12;
  letter-spacing: -0.02em;
}

.poster-lead {
  background: linear-gradient(165deg, #132238 0%, #2a466b 100%);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}
.login-page.is-dark .poster-lead {
  background: linear-gradient(165deg, #f5f8ff 0%, #c8d6f6 100%);
  -webkit-background-clip: text;
  background-clip: text;
}

.poster-accent {
  position: relative;
  font-family: var(--font-sans);
  font-weight: 700;
  letter-spacing: 0.02em;
  background: linear-gradient(125deg, #b86c16 0%, #e09634 48%, #a65c14 100%);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}
.login-page.is-dark .poster-accent {
  background: linear-gradient(122deg, #ffeaad 0%, #f6c062 48%, #aab8ff 100%);
  -webkit-background-clip: text;
  background-clip: text;
}

/* ==========================================================================
   RIGHT KYANT CRYSTAL LIQUID GLASS CARD
   Ultra-clear low-blur optical lens + strong SDF meniscus refraction + 45° rim
   ========================================================================== */
.login-card {
  position: relative;
  width: 100%;
  padding: 34px 30px 30px;
  border-radius: 28px;
  border: 1px solid rgba(255, 255, 255, 0.34);
  background:
    radial-gradient(ellipse 84% 52% at 20% 0%, rgba(255, 255, 255, 0.36) 0%, transparent 62%),
    radial-gradient(ellipse 76% 50% at 88% 10%, rgba(255, 246, 218, 0.16) 0%, transparent 64%),
    linear-gradient(155deg, rgba(255, 254, 252, 0.22) 0%, rgba(242, 248, 255, 0.11) 54%, rgba(232, 242, 254, 0.20) 100%);
  background-clip: padding-box;
  box-shadow:
    var(--kyant-inner-shadow),
    0 16px 40px -10px rgba(24, 42, 68, 0.16),
    0 30px 64px -20px rgba(20, 36, 62, 0.20);
  backdrop-filter: blur(2.5px) saturate(185%) contrast(1.04);
  -webkit-backdrop-filter: blur(2.5px) saturate(185%) contrast(1.04);
  display: flex;
  flex-direction: column;
  gap: 22px;
  overflow: hidden;
  will-change: transform, opacity;
}

.login-page.is-dark .login-card {
  border-color: rgba(204, 218, 255, 0.14);
  background:
    radial-gradient(ellipse 84% 52% at 20% 0%, rgba(168, 206, 255, 0.11) 0%, transparent 62%),
    radial-gradient(ellipse 68% 54% at 14% 92%, rgba(242, 190, 96, 0.05) 0%, transparent 64%),
    linear-gradient(155deg, rgba(32, 40, 58, 0.32) 0%, rgba(18, 22, 34, 0.20) 54%, rgba(24, 30, 46, 0.30) 100%);
  box-shadow:
    var(--kyant-inner-shadow),
    0 18px 42px -12px rgba(0, 0, 0, 0.56),
    0 32px 70px -20px rgba(0, 0, 0, 0.68);
}

.card-brand {
  display: flex;
  align-items: center;
  gap: 10px;
  margin-bottom: 2px;
}

.brand-mark {
  width: 24px;
  height: 24px;
  flex-shrink: 0;
}

.brand-title {
  margin: 0;
  font-size: 20px;
  font-weight: 600;
  letter-spacing: -0.015em;
  background: linear-gradient(125deg, #16263c 0%, #34547b 100%);
  -webkit-background-clip: text;
  background-clip: text;
  color: transparent;
}
.login-page.is-dark .brand-title {
  background: linear-gradient(125deg, #f0f4ff 0%, #b4c4f4 100%);
  -webkit-background-clip: text;
  background-clip: text;
}

.slots-group {
  display: flex;
  flex-direction: column;
  gap: 13px;
}

.slot-box {
  position: relative;
  height: 46px;
  border-radius: 13px;
  padding: 0 9px 0 14px;
  display: flex;
  align-items: center;
  gap: 11px;
  background: linear-gradient(180deg, rgba(196, 213, 234, 0.30) 0%, rgba(226, 237, 250, 0.26) 100%);
  border: 1px solid rgba(118, 146, 182, 0.24);
  box-shadow:
    inset 0 1.5px 3.5px rgba(20, 38, 66, 0.085),
    inset 0 -1px 0 rgba(255, 255, 255, 0.78);
  transition: background 160ms var(--ease-out), border-color 160ms var(--ease-out), box-shadow 180ms var(--ease-liquid);
}
.slot-box:hover:not(.focused) {
  background: linear-gradient(180deg, rgba(212, 226, 244, 0.38) 0%, rgba(236, 244, 254, 0.36) 100%);
  border-color: rgba(102, 134, 174, 0.34);
}
.slot-box.focused {
  background: rgba(255, 255, 255, 0.88);
  border-color: rgba(66, 108, 158, 0.56);
  box-shadow:
    inset 0 1px 1.5px rgba(20, 38, 66, 0.04),
    0 0 0 3px rgba(74, 120, 176, 0.14);
}

.login-page.is-dark .slot-box {
  background: linear-gradient(180deg, rgba(8, 11, 18, 0.62) 0%, rgba(14, 19, 30, 0.52) 100%);
  border-color: rgba(176, 194, 240, 0.11);
  box-shadow:
    inset 0 2px 5px rgba(0, 0, 0, 0.54),
    inset 0 -1px 0 rgba(194, 210, 255, 0.065);
}
.login-page.is-dark .slot-box:hover:not(.focused) {
  background: linear-gradient(180deg, rgba(11, 15, 24, 0.70) 0%, rgba(18, 24, 38, 0.60) 100%);
  border-color: rgba(176, 194, 240, 0.18);
}
.login-page.is-dark .slot-box.focused {
  background: rgba(15, 20, 32, 0.88);
  border-color: rgba(150, 166, 245, 0.62);
  box-shadow:
    inset 0 1px 2px rgba(0, 0, 0, 0.30),
    0 0 0 3px rgba(150, 166, 245, 0.18);
}

.slot-icon {
  flex-shrink: 0;
  color: rgba(68, 92, 124, 0.68);
  transition: color 160ms var(--ease-out);
}
.slot-box.focused .slot-icon {
  color: #365d8c;
}
.login-page.is-dark .slot-icon {
  color: rgba(164, 178, 212, 0.58);
}
.login-page.is-dark .slot-box.focused .slot-icon {
  color: #a6b6ff;
}

.slot-input {
  width: 100%;
  min-width: 0;
  height: 100%;
  border: none;
  background: transparent;
  outline: none;
  font-size: 14px;
  color: var(--vibrancy-text-primary, var(--ink-primary));
}
.slot-input::placeholder {
  color: rgba(74, 98, 128, 0.56);
  opacity: 1;
}
.login-page.is-dark .slot-input::placeholder {
  color: rgba(168, 182, 214, 0.46);
  opacity: 1;
}

.caps-dot {
  flex-shrink: 0;
  width: 18px;
  height: 18px;
  border-radius: 5px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 10px;
  font-weight: 700;
  color: var(--warn);
  background: var(--warn-soft);
}

.pwd-toggle {
  flex-shrink: 0;
  width: 28px;
  height: 28px;
  border-radius: 7px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--vibrancy-text-muted, var(--ink-muted));
  opacity: 0;
  transition: opacity 150ms var(--ease-out), color 140ms var(--ease-out), background 140ms var(--ease-out);
}
.slot-box:hover .pwd-toggle,
.slot-box.focused .pwd-toggle,
.slot-box.has-value .pwd-toggle {
  opacity: 0.76;
}
.pwd-toggle:hover {
  opacity: 1 !important;
  color: var(--vibrancy-text-primary, var(--ink-primary));
  background: var(--bg-hover);
}

.err-bar {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 9px 12px;
  margin-top: -8px;
  border-radius: 11px;
  font-size: 12.5px;
  line-height: 1.45;
  color: var(--danger);
  background: var(--danger-soft);
  border: 1px solid color-mix(in srgb, var(--danger) 24%, transparent);
  animation: errShake 240ms var(--ease-out);
}
.err-icon {
  flex-shrink: 0;
}
@keyframes errShake {
  0%, 100% { transform: translateX(0); }
  25% { transform: translateX(-4px); }
  75% { transform: translateX(4px); }
}

.err-fade-enter-active,
.err-fade-leave-active {
  transition: opacity 160ms var(--ease-out), transform 160ms var(--ease-out);
}
.err-fade-enter-from,
.err-fade-leave-to {
  opacity: 0;
  transform: translateY(-4px);
}

.login-submit {
  position: relative;
  height: 46px;
  width: 100%;
  margin-top: 2px;
  border-radius: 13px;
  font-size: 14px;
  font-weight: 600;
  letter-spacing: 0.04em;
  gap: 8px;
  color: #f8fbff;
  border: 1px solid rgba(35, 58, 88, 0.42);
  background: linear-gradient(132deg, #243b5a 0%, #375d8c 48%, #5282b6 100%);
  box-shadow:
    inset 0 1px 0 rgba(255, 250, 236, 0.44),
    inset 0 -1px 0 rgba(16, 30, 52, 0.26),
    0 10px 24px -8px rgba(36, 59, 90, 0.46),
    0 2px 6px -1px rgba(36, 59, 90, 0.24);
  transition: background 200ms var(--ease-out), box-shadow 200ms var(--ease-liquid), opacity 160ms var(--ease-out);
}
.login-submit:hover:not(:disabled) {
  background: linear-gradient(132deg, #1f3552 0%, #325785 48%, #4d7eb3 100%);
  box-shadow:
    inset 0 1px 0 rgba(255, 251, 240, 0.56),
    inset 0 -1px 0 rgba(16, 30, 52, 0.30),
    0 14px 30px -8px rgba(36, 59, 90, 0.54),
    0 3px 8px -1px rgba(36, 59, 90, 0.28);
}

.login-page.is-dark .login-submit {
  color: #f6f8ff;
  border-color: rgba(182, 198, 255, 0.26);
  background: linear-gradient(132deg, #2d3e7c 0%, #4d5eb6 50%, #7684e2 100%);
  box-shadow:
    inset 0 1px 0 rgba(232, 240, 255, 0.40),
    inset 0 -1px 0 rgba(14, 18, 42, 0.36),
    0 12px 28px -8px rgba(84, 102, 206, 0.54),
    0 2px 8px -2px rgba(0, 0, 0, 0.42);
}
.login-page.is-dark .login-submit:hover:not(:disabled) {
  background: linear-gradient(132deg, #34478c 0%, #5769c4 50%, #8390ec 100%);
  box-shadow:
    inset 0 1px 0 rgba(242, 246, 255, 0.52),
    inset 0 -1px 0 rgba(14, 18, 42, 0.38),
    0 16px 34px -8px rgba(102, 118, 224, 0.62),
    0 4px 10px -2px rgba(0, 0, 0, 0.46);
}
.login-submit:disabled {
  opacity: 0.92;
}

.submit-arrow {
  opacity: 0.84;
  transition: transform 180ms var(--ease-tactile), opacity 160ms var(--ease-out);
}
.login-submit.ready .submit-arrow {
  opacity: 1;
}
.login-submit:hover:not(:disabled) .submit-arrow {
  transform: translateX(3px);
}

.submit-comet {
  position: absolute;
  top: 0;
  left: -40%;
  width: 48%;
  height: 2px;
  background: linear-gradient(90deg, transparent 0%, rgba(255, 246, 214, 0.94) 55%, transparent 100%);
  animation: cometGlide 1.2s var(--ease-liquid) infinite;
  pointer-events: none;
}
@keyframes cometGlide {
  0% { transform: translateX(0); }
  100% { transform: translateX(340%); }
}

.confirm-flash {
  position: absolute;
  inset: 0;
  background: linear-gradient(112deg, transparent 10%, rgba(255, 250, 232, 0.56) 50%, transparent 90%);
  animation: confirmSweep 220ms var(--ease-tactile) forwards;
  pointer-events: none;
}
@keyframes confirmSweep {
  0% { transform: translateX(-110%); opacity: 1; }
  100% { transform: translateX(120%); opacity: 0; }
}

@media (max-width: 860px) {
  .login-page {
    align-items: center;
    padding: max(60px, calc(var(--safe-top) + 34px)) 22px max(28px, var(--safe-bottom));
  }
  .login-stage {
    max-width: 396px;
    grid-template-columns: 1fr;
    gap: 28px;
  }
  .editorial-col {
    padding-top: 14px;
    padding-bottom: 0;
    padding-left: 4px;
  }
  .celestial-emblem {
    top: -18px;
    left: -18px;
    width: 248px;
  }
  .coord-spine {
    margin-left: 84px;
    margin-bottom: 12px;
  }
  .poster-line-top {
    padding-left: 38px;
    font-size: clamp(24px, 6.2vw, 30px);
  }
  .poster-line-bottom {
    padding-left: 68px;
    font-size: clamp(32px, 8.2vw, 40px);
  }
}

@media (max-width: 480px) {
  .login-page {
    padding: max(54px, calc(var(--safe-top) + 30px)) 16px max(24px, var(--safe-bottom));
  }
  .login-card {
    padding: 28px 22px 24px;
    border-radius: 22px;
    gap: 18px;
  }
  .slot-box {
    height: 48px;
  }
  .slot-input {
    font-size: 16px;
  }
  .pwd-toggle {
    opacity: 0.72;
  }
  .login-submit {
    height: 48px;
    font-size: 14.5px;
  }
}

.login-page.page-hidden * {
  animation-play-state: paused !important;
}

@media (prefers-reduced-motion: reduce) {
  .login-stage,
  .err-bar,
  .submit-comet,
  .confirm-flash,
  .em-star-glint,
  .em-halo-breathe,
  .em-dawn-arc-sway,
  .em-cloud-drift,
  .em-orbit-ring-drift,
  .em-orbit-bead {
    animation: none !important;
  }
  .login-page.is-exiting * {
    animation: none !important;
  }
}
</style>
