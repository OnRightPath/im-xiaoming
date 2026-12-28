import PairDevice from './PairDevice.vue'
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import '@/i18n'
import '@/utils/uiScale'
import '@/styles/fonts.css'
import '@/styles/tokens.css'
import '@/styles/base.css'
import '@/styles/prose.css'
import { installAssetRecovery, recoverFromAssetLoadError } from '@/utils/assetRecovery'
import { installImeGuard } from '@/utils/imeGuard'
import { installNativeBridge } from '@/utils/nativeBridge'
import { installKatexCopyHandler } from '@/utils/selectionText'
import { installTouchHaptics } from '@/utils/touchHaptics'
import App from './App.vue'
import '@/styles/dialogue.css'
import '@/styles/ambient.css'
import '@/styles/still.css'

installAssetRecovery()
installNativeBridge()
installImeGuard()
installKatexCopyHandler()
installTouchHaptics()
const isPairPage = () => location.pathname === '/pair' || location.hash === '#pair'
const pairedPage = isPairPage()
window.addEventListener('hashchange', () => {
  if (isPairPage() !== pairedPage) location.reload()
})
const app = createApp(pairedPage ? PairDevice : App)
app.config.errorHandler = (err, _instance, info) => {
  // Prevent uncaught component exceptions from wedging the entire workbench.
  console.error('[im-xiaoming] unhandled component error:', info, err)
  void recoverFromAssetLoadError(err)
}
app.use(createPinia())
app.mount('#app')
