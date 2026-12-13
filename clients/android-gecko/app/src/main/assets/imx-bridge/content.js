(() => {
  if (window.top !== window) return;
  if (window.__cbGeckoBridgeInstalled) return;
  window.__cbGeckoBridgeInstalled = true;

  const root = document.documentElement;
  root.classList.add('cb-android-app', 'cb-gecko-app');

  let port = null;
  let reqSeq = 0;

  function safePost(payload) {
    try {
      if (port) port.postMessage(payload);
    } catch (_) {}
  }

  function cloneDetail(obj) {
    return typeof cloneInto === 'function' ? cloneInto(obj, window) : obj;
  }

  function applyInsets(t, b, l, r) {
    root.style.setProperty('--safe-top', Math.max(0, t) + 'px');
    root.style.setProperty('--safe-bottom', Math.max(0, b) + 'px');
    root.style.setProperty('--safe-left', Math.max(0, l) + 'px');
    root.style.setProperty('--safe-right', Math.max(0, r) + 'px');
    window.dispatchEvent(
      new CustomEvent('cb-native:insets', {
        detail: cloneDetail({ top: t, bottom: b, left: l, right: r }),
      }),
    );
  }

  let lastTheme = '';
  function emitTheme(val, force) {
    const cur = val === 'dark' ? 'dark' : 'light';
    if (force || cur !== lastTheme) {
      lastTheme = cur;
      safePost({ type: 'theme', value: cur });
    }
  }

  function syncThemeFallback(force) {
    const attr = root.getAttribute('data-theme');
    if (attr === 'dark' || attr === 'light') {
      emitTheme(attr, force);
      return;
    }
    let stored = null;
    try { stored = localStorage.getItem('imx_theme'); } catch (_) {}
    emitTheme(stored === 'dark' ? 'dark' : 'light', force);
  }

  function tryCloseOverlay() {
    let answered = false;
    let handled = false;
    const requestId = `gecko-${++reqSeq}`;
    const onResult = (ev) => {
      const d = ev && ev.detail;
      if (!d || d.requestId !== requestId) return;
      answered = true;
      handled = Boolean(d.handled);
    };
    window.addEventListener('cb-native:overlay-result', onResult);
    try {
      window.dispatchEvent(
        new CustomEvent('cb-native:close-overlay', {
          detail: cloneDetail({ requestId }),
        }),
      );
    } finally {
      window.removeEventListener('cb-native:overlay-result', onResult);
    }
    if (answered) return handled;

    // Legacy fallback if connected to an older Web build without __cbNativeBridge
    const dialog = document.querySelector('[role="dialog"], [data-native-overlay="true"]');
    if (dialog) {
      document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', code: 'Escape', bubbles: true }));
      return true;
    }
    return false;
  }

  function connectPort() {
    try {
      port = browser.runtime.connectNative('imxBridge');
      port.onMessage.addListener((msg) => {
        if (!msg || typeof msg !== 'object') return;
        if (msg.type === 'insets') {
          applyInsets(msg.top || 0, msg.bottom || 0, msg.left || 0, msg.right || 0);
        } else if (msg.type === 'tryCloseOverlay') {
          const handled = tryCloseOverlay();
          safePost({ type: 'backResult', handled });
        }
      });
      port.onDisconnect.addListener(() => {
        port = null;
      });
      safePost({ type: 'ready' });
      window.dispatchEvent(new CustomEvent('cb-native:query-theme'));
      syncThemeFallback(true);
    } catch (_) {
      port = null;
    }
  }

  window.addEventListener('cb-native:theme', (ev) => {
    const theme = ev && ev.detail && ev.detail.theme;
    if (theme === 'dark' || theme === 'light') {
      emitTheme(theme, false);
    }
  });
  window.addEventListener('cb-native-bridge-ready', () => {
    window.dispatchEvent(new CustomEvent('cb-native:query-theme'));
  });

  let lpTimer = null;
  window.addEventListener('touchstart', (e) => {
    if (e.touches.length !== 1) return;
    const t = e.touches[0];
    const safeTop = parseFloat(getComputedStyle(root).getPropertyValue('--safe-top')) || 0;
    if (safeTop > 0 && t.clientY <= safeTop + 6) {
      lpTimer = setTimeout(() => {
        lpTimer = null;
        safePost({ type: 'openSettings' });
      }, 650);
    }
  }, { passive: true });

  function cancelLp() {
    if (lpTimer) {
      clearTimeout(lpTimer);
      lpTimer = null;
    }
  }
  window.addEventListener('touchend', cancelLp, { passive: true });
  window.addEventListener('touchmove', cancelLp, { passive: true });
  window.addEventListener('touchcancel', cancelLp, { passive: true });

  new MutationObserver(() => syncThemeFallback(false)).observe(root, {
    attributes: true,
    attributeFilter: ['data-theme'],
  });
  window.addEventListener('storage', () => syncThemeFallback(false));

  connectPort();
})();
