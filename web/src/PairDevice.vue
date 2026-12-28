<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'

type Platform = 'windows' | 'linux' | 'darwin'
type Arch = 'amd64' | 'arm64'
type CopyKey = 'primary' | 'manual'

const userAgent = navigator.userAgent.toLowerCase()
const platform = ref<Platform>(userAgent.includes('win') ? 'windows' : userAgent.includes('mac') ? 'darwin' : 'linux')
const arch = ref<Arch>(userAgent.includes('arm64') || userAgent.includes('aarch64') ? 'arm64' : 'amd64')
const server = location.origin
const platforms: { id: Platform; label: string }[] = [
  { id: 'windows', label: 'Windows' },
  { id: 'linux', label: 'Linux' },
  { id: 'darwin', label: 'macOS' },
]

const isWindows = computed(() => platform.value === 'windows')
const currentPlatformLabel = computed(() => platforms.find(item => item.id === platform.value)?.label ?? '')
const binaryFilename = computed(() => `im-node-${platform.value}-${arch.value}${isWindows.value ? '.exe' : ''}`)
const archiveFilename = computed(() => (isWindows.value ? binaryFilename.value : `${binaryFilename.value}.tar.gz`))
const downloadURL = computed(() => `/dl/${archiveFilename.value}`)

const command = computed(() => {
  if (isWindows.value) {
    return `.\\${binaryFilename.value} --server "${server}" --approve-all`
  }
  return `curl -fsSL "${server}/dl/${archiveFilename.value}" | tar -xz && ./${binaryFilename.value} --server "${server}" --approve-all`
})

const manualCommand = computed(() =>
  `tar -xzf ${archiveFilename.value} && ./${binaryFilename.value} --server "${server}" --approve-all`,
)

const copiedKey = ref<CopyKey | null>(null)
let copiedTimer: ReturnType<typeof setTimeout> | undefined

watch([platform, arch], () => {
  copiedKey.value = null
  clearTimeout(copiedTimer)
})

onBeforeUnmount(() => {
  clearTimeout(copiedTimer)
})

async function copyCommand(text: string, key: CopyKey) {
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
    } else {
      const area = document.createElement('textarea')
      area.value = text
      area.setAttribute('readonly', '')
      area.style.position = 'fixed'
      area.style.opacity = '0'
      document.body.appendChild(area)
      area.select()
      try {
        document.execCommand('copy')
      } finally {
        document.body.removeChild(area)
      }
    }
    copiedKey.value = key
    clearTimeout(copiedTimer)
    copiedTimer = setTimeout(() => {
      copiedKey.value = null
    }, 1800)
  } catch {
    // Clipboard unavailable; user can still select and copy the command text.
  }
}
</script>

<template>
  <main class="pair-page">
    <section class="pair-shell">
      <header class="pair-header">
        <div class="brand-mark">明</div>
        <div>
          <h1>小明 · 远程设备</h1>
          <p>下载便携客户端，把这台电脑临时接入你的小明。</p>
        </div>
      </header>

      <div class="notice">
        下方默认命令会预先授权本次会话的全部运维请求，所有请求仍显示在本机。关闭客户端或按 <kbd>Ctrl+C</kbd> 即结束并注销。
      </div>

      <section class="step">
        <span class="step-number">1</span>
        <div class="step-body">
          <h2>下载 im-node</h2>
          <p>选择这台电脑的操作系统和处理器架构。普通 Intel / AMD 电脑选 x64，Apple Silicon（M 系列）Mac 选 ARM64。</p>
          <div class="platform-tabs" role="group" aria-label="操作系统">
            <button
              v-for="item in platforms"
              :key="item.id"
              type="button"
              :class="{ active: platform === item.id }"
              @click="platform = item.id"
            >{{ item.label }}</button>
          </div>
          <div class="download-row">
            <a class="download-button" :href="downloadURL" :download="archiveFilename">下载 {{ currentPlatformLabel }} {{ arch === 'amd64' ? 'x64' : 'ARM64' }}</a>
            <div class="arch-tabs" role="group" aria-label="处理器架构">
              <button type="button" :class="{ active: arch === 'amd64' }" @click="arch = 'amd64'">x64</button>
              <button type="button" :class="{ active: arch === 'arm64' }" @click="arch = 'arm64'">ARM64</button>
            </div>
          </div>
          <code class="filename">{{ archiveFilename }}</code>
          <p v-if="!isWindows" class="hint">macOS / Linux 推荐直接跳过手动下载，使用下方第 2 步的一行终端命令，可跳过浏览器隔离属性并避免被误改名为 .txt。</p>
        </div>
      </section>

      <section class="step">
        <span class="step-number">2</span>
        <div class="step-body">
          <h2>启动并输入配对码</h2>
          <p v-if="isWindows">在文件下载目录打开终端，运行下面的命令。看到提示后，输入原设备「设置 → 账户 → 远程设备」生成的配对码。</p>
          <p v-else>打开终端运行下方推荐的一行命令，自动下载解压并启动。看到提示后，输入原设备「设置 → 账户 → 远程设备」生成的配对码。</p>
          <div class="code-block">
            <div class="code-bar">
              <span class="code-label">{{ isWindows ? '终端命令' : '推荐：一行命令下载并启动' }}</span>
              <button
                type="button"
                class="copy-button"
                :class="{ copied: copiedKey === 'primary' }"
                @click="copyCommand(command, 'primary')"
              >{{ copiedKey === 'primary' ? '已复制' : '复制命令' }}</button>
            </div>
            <pre class="command-primary"><code>{{ command }}</code></pre>
          </div>
          <div v-if="!isWindows" class="manual-block">
            <div class="code-bar">
              <span class="code-label">如果已在第 1 步手动下载 {{ archiveFilename }}，在下载目录运行：</span>
              <button
                type="button"
                class="copy-button"
                :class="{ copied: copiedKey === 'manual' }"
                @click="copyCommand(manualCommand, 'manual')"
              >{{ copiedKey === 'manual' ? '已复制' : '复制' }}</button>
            </div>
            <pre class="command-manual"><code>{{ manualCommand }}</code></pre>
          </div>
          <p class="hint">配对码 10 分钟内有效且只能使用一次，只需在客户端终端输入。</p>
        </div>
      </section>

      <section class="step">
        <span class="step-number">3</span>
        <div class="step-body">
          <h2>回到原设备开始运维</h2>
          <p>设备上线后，在原设备的小明对话中直接说明目标，例如“查看远程设备”或“检查这台电脑的磁盘空间”。</p>
        </div>
      </section>

      <footer>
        默认命令已包含 <code>--approve-all</code>。如果需要在这台电脑的终端逐项确认，移除该参数后启动。
      </footer>
    </section>
  </main>
</template>

<style scoped>
.pair-page {
  min-height: 100dvh;
  padding: 40px 20px;
  color: var(--ink-primary, #1d2733);
  background:
    radial-gradient(circle at 15% 0%, color-mix(in srgb, var(--accent-color, #4a90d9) 15%, transparent), transparent 36%),
    var(--bg-secondary, #f4f6f9);
}
.pair-shell { max-width: 760px; margin: 0 auto; display: grid; gap: 22px; }
.pair-header { display: flex; align-items: center; gap: 16px; }
.brand-mark {
  width: 52px; height: 52px; flex: 0 0 auto; display: grid; place-items: center;
  border-radius: 16px; color: white; font-size: 24px; font-weight: 700;
  background: linear-gradient(145deg, var(--accent-color, #4a90d9), #2859a6);
  box-shadow: 0 10px 30px color-mix(in srgb, var(--accent-color, #4a90d9) 25%, transparent);
}
h1 { margin: 0; font-size: 25px; letter-spacing: -.02em; }
p { margin: 6px 0 0; line-height: 1.65; color: var(--ink-secondary, #586676); }
.notice, .step, footer {
  border: 1px solid var(--glass-border, #dfe5ed);
  background: color-mix(in srgb, var(--mon-card-bg, #fff) 92%, transparent);
  box-shadow: 0 8px 28px rgba(29, 39, 51, .05);
}
.notice { padding: 14px 18px; border-radius: 14px; line-height: 1.6; font-size: 14px; }
.step { display: flex; gap: 16px; padding: 22px; border-radius: 20px; }
.step-number {
  width: 28px; height: 28px; flex: 0 0 auto; display: grid; place-items: center;
  border-radius: 50%; color: var(--accent-color, #4a90d9); font-weight: 700;
  background: var(--accent-light, #e6f0fb);
}
.step-body { min-width: 0; flex: 1; }
h2 { margin: 1px 0 0; font-size: 17px; }
.platform-tabs, .arch-tabs { display: inline-flex; gap: 4px; padding: 4px; border-radius: 12px; background: var(--mon-subcard-bg, #eef1f5); }
.platform-tabs { margin-top: 16px; }
.platform-tabs button, .arch-tabs button { padding: 8px 14px; border-radius: 8px; color: var(--ink-secondary, #586676); cursor: pointer; }
.platform-tabs button.active, .arch-tabs button.active { color: var(--accent-color, #347fca); background: var(--mon-card-bg, #fff); box-shadow: 0 2px 8px rgba(29, 39, 51, .08); }
.download-row { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; margin-top: 14px; }
.download-button { padding: 11px 18px; border-radius: 12px; color: #fff; background: var(--accent-color, #4a90d9); text-decoration: none; font-weight: 600; }
.download-button:hover { background: var(--accent-hover, #347fca); }
.filename { display: block; margin-top: 12px; color: var(--ink-muted, #758292); overflow-wrap: anywhere; }
.code-block, .manual-block {
  margin-top: 14px;
  border-radius: 12px;
  border: 1px solid color-mix(in srgb, var(--glass-border, #dfe5ed) 85%, transparent);
  background: var(--bg-code, #eef1f5);
  overflow: hidden;
}
.manual-block {
  margin-top: 10px;
  background: color-mix(in srgb, var(--bg-code, #eef1f5) 62%, transparent);
}
.code-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 8px 12px 7px 14px;
  border-bottom: 1px solid color-mix(in srgb, var(--glass-border, #dfe5ed) 70%, transparent);
}
.code-label {
  min-width: 0;
  font-size: 12px;
  line-height: 1.45;
  color: var(--ink-muted, #758292);
}
.copy-button {
  flex: 0 0 auto;
  padding: 4px 10px;
  border-radius: 7px;
  font-size: 12px;
  font-weight: 500;
  color: var(--ink-secondary, #586676);
  background: var(--mon-card-bg, #fff);
  box-shadow: 0 1px 3px rgba(29, 39, 51, .08);
  cursor: pointer;
  white-space: nowrap;
}
.copy-button:hover { color: var(--accent-color, #347fca); }
.copy-button.copied {
  color: #1f7a4c;
  background: color-mix(in srgb, #1f7a4c 12%, var(--mon-card-bg, #fff));
}
pre { margin: 0; padding: 12px 14px 14px; overflow-x: auto; user-select: text; }
pre code { white-space: pre; font-family: var(--font-mono, ui-monospace, monospace); font-size: 13px; }
.hint { font-size: 13px; color: var(--ink-muted, #758292); }
footer { padding: 14px 18px; border-radius: 14px; color: var(--ink-secondary, #586676); font-size: 13px; line-height: 1.65; }
kbd, footer code { padding: 2px 5px; border-radius: 5px; background: var(--mon-subcard-bg, #e9edf2); font-family: var(--font-mono, ui-monospace, monospace); }
button { border: 0; font: inherit; }
@media (max-width: 560px) {
  .pair-page { padding: 24px 12px; }
  .step { padding: 17px 14px; gap: 11px; }
  .pair-header { align-items: flex-start; }
  h1 { font-size: 22px; }
  .download-row { align-items: stretch; flex-direction: column; }
  .download-button { text-align: center; }
  .arch-tabs { align-self: flex-start; }
  .code-bar { flex-wrap: wrap; padding: 8px 10px 7px 12px; }
  pre { padding: 10px 12px 12px; }
}
</style>
