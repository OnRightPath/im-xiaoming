import AppKit
import WebKit

final class WebBridge: NSObject, WKScriptMessageHandler {
    static let shared = WebBridge()
    static let handlerName = "cbNative"

    let userContentController = WKUserContentController()

    private let owners = NSMapTable<WKWebView, BrowserWindowController>.weakToWeakObjects()

    private override init() {
        super.init()
        userContentController.add(self, name: Self.handlerName)
        let script = WKUserScript(
            source: Self.injectedScript,
            injectionTime: .atDocumentStart,
            forMainFrameOnly: true
        )
        userContentController.addUserScript(script)
    }

    func makeConfiguration() -> WKWebViewConfiguration {
        let config = WKWebViewConfiguration()
        config.userContentController = userContentController
        config.websiteDataStore = .default()
        config.applicationNameForUserAgent = "IMXiaoming/1.0"
        config.defaultWebpagePreferences.allowsContentJavaScript = true
        config.preferences.javaScriptCanOpenWindowsAutomatically = true
        config.preferences.setValue(true, forKey: "developerExtrasEnabled")
        return config
    }

    func register(webView: WKWebView, owner: BrowserWindowController) {
        owners.setObject(owner, forKey: webView)
    }

    func unregister(webView: WKWebView) {
        owners.removeObject(forKey: webView)
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        let origin = message.frameInfo.securityOrigin
        guard message.name == Self.handlerName, message.frameInfo.isMainFrame,
              AppConfig.shared.matchesServer(scheme: origin.protocol, host: origin.host,
                                             port: origin.port == 0 ? nil : origin.port),
              let webView = message.webView,
              let owner = owners.object(forKey: webView),
              let body = message.body as? [String: Any],
              let type = body["type"] as? String else {
            return
        }

        DispatchQueue.main.async {
            switch type {
            case "theme":
                if let value = body["value"] as? String {
                    owner.applyTheme(value)
                }
            case "windowDrag":
                owner.performHeaderDrag()
            case "windowZoom":
                owner.performHeaderDoubleClick()
            default:
                break
            }
        }
    }

    static let injectedScript: String = #"""
    (() => {
      if (window.__cbMacNativeInstalled) return;
      window.__cbMacNativeInstalled = true;

      const root = document.documentElement;
      root.classList.add('cb-mac-app');

      const styleCSS = `
        html.cb-mac-app {
          --safe-top: var(--cb-mac-titlebar-height, 28px);
        }
        html.cb-mac-app.cb-mac-fullscreen {
          --safe-top: 0px;
        }
        /* Match the Kyant lens presets with WebKit's native filters. Keep the
           existing masked rim, sweep and focus shadows on the web side. */
        @media (prefers-reduced-motion: no-preference) {
          html.cb-mac-app[data-theme="light"] {
            --cb-lens-light: 1.04;
            --cb-lens-tint: rgb(110 218 255 / 14%);
          }
          html.cb-mac-app:not(.cb-mac-reduced-transparency)[data-visual-style="flow"][data-kyant-refract="css"]
          :is(.login-page:not(.is-exiting) .login-card, .composer-card, .agent-welcome,
              .crystal-island, .top-context-island, .mobile-title-island) {
            /* Tint beneath the site's translucent gradients, never over text. */
            background-color: var(--cb-lens-tint, transparent);
            -webkit-backdrop-filter: var(--cb-lens, saturate(185%) blur(1.35px)) brightness(var(--cb-lens-light, 1));
            backdrop-filter: var(--cb-lens, saturate(185%) blur(1.35px)) brightness(var(--cb-lens-light, 1));
          }
          html.cb-mac-app .login-card {
            --cb-lens: saturate(175%) blur(1px);
          }
          html.cb-mac-app :is(.top-context-island, .mobile-title-island) {
            --cb-lens: saturate(188%) blur(1.1px);
          }
        }
        @media (min-width: 769px) {
          html.cb-mac-app .left-rail {
            padding-top: var(--safe-top) !important;
          }
        }
        @media (min-width: 961px) {
          html.cb-mac-app .live-canvas {
            padding-top: calc(var(--topbar-height) + var(--safe-top)) !important;
          }
          html.cb-mac-app .live-canvas::before {
            height: calc(var(--topbar-height) + var(--safe-top)) !important;
          }
        }
        html.cb-mac-app [data-native-drag="true"],
        html.cb-mac-app .top-bar,
        html.cb-mac-app .rail-head,
        html.cb-mac-app .ff-bar,
        html.cb-mac-app .wb-bar {
          -webkit-user-select: none;
          user-select: none;
        }
      `;

      const transparency = matchMedia('(prefers-reduced-transparency: reduce)');
      function syncTransparency() {
        root.classList.toggle('cb-mac-reduced-transparency', transparency.matches);
      }
      syncTransparency();
      transparency.addEventListener('change', syncTransparency);

      function ensureStyle() {
        if (document.getElementById('cb-mac-native-style')) return;
        const style = document.createElement('style');
        style.id = 'cb-mac-native-style';
        style.textContent = styleCSS;
        (document.head || root).appendChild(style);
      }

      if (document.head) {
        ensureStyle();
      } else {
        const headObserver = new MutationObserver(() => {
          if (document.head) {
            ensureStyle();
            headObserver.disconnect();
          }
        });
        headObserver.observe(root, { childList: true });
      }
      document.addEventListener('DOMContentLoaded', ensureStyle, { once: true });

      function postNative(payload) {
        try {
          window.webkit?.messageHandlers?.cbNative?.postMessage(payload);
        } catch (_) {}
      }

      let lastTheme = '';
      function emitTheme(next) {
        const normalized = next === 'dark' ? 'dark' : 'light';
        if (normalized !== lastTheme) {
          lastTheme = normalized;
          postNative({ type: 'theme', value: normalized });
        }
      }

      function syncThemeFallback() {
        const bridge = window.__cbNativeBridge;
        if (bridge && typeof bridge.getTheme === 'function') {
          emitTheme(bridge.getTheme());
          return;
        }
        const attr = root.getAttribute('data-theme');
        if (attr === 'dark' || attr === 'light') {
          emitTheme(attr);
          return;
        }
        try {
          emitTheme(localStorage.getItem('imx_theme') === 'dark' ? 'dark' : 'light');
        } catch (_) {
          emitTheme('light');
        }
      }

      let bridgeSubscribed = false;
      function attachBridge() {
        const bridge = window.__cbNativeBridge;
        if (!bridge || bridgeSubscribed) return;
        bridgeSubscribed = true;
        if (typeof bridge.subscribeTheme === 'function') {
          bridge.subscribeTheme(emitTheme);
        }
      }

      attachBridge();
      syncThemeFallback();
      window.addEventListener('cb-native-bridge-ready', attachBridge);
      new MutationObserver(syncThemeFallback).observe(root, { attributes: true, attributeFilter: ['data-theme'] });
      window.addEventListener('storage', syncThemeFallback);

      const LEGACY_INTERACTIVE = [
        'button', 'a', 'input', 'textarea', 'select', 'option', 'label',
        '[role="button"]', '[role="menuitem"]', '[contenteditable="true"]',
        '[data-native-no-drag="true"]', '.popover-menu', '.login-card'
      ].join(',');

      function isDraggableChromeEvent(e) {
        const bridge = window.__cbNativeBridge;
        if (bridge && typeof bridge.isDraggableTarget === 'function') {
          return Boolean(bridge.isDraggableTarget(e.target, e.clientY));
        }
        const el = e.target instanceof Element ? e.target : null;
        if (!el || el.closest(LEGACY_INTERACTIVE)) return false;
        const safeTop = parseFloat(getComputedStyle(root).getPropertyValue('--safe-top')) || 0;
        if (safeTop > 0 && e.clientY <= safeTop) return true;
        return Boolean(el.closest('[data-native-drag="true"], .top-bar, .rail-head, .ff-bar, .wb-bar, .login-page, .boot-screen'));
      }

      window.addEventListener('mousedown', (e) => {
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.altKey || e.shiftKey) return;
        if (!isDraggableChromeEvent(e)) return;
        postNative({ type: 'windowDrag' });
      }, true);

      window.addEventListener('dblclick', (e) => {
        if (e.button !== 0) return;
        if (!isDraggableChromeEvent(e)) return;
        postNative({ type: 'windowZoom' });
      }, true);

      window.__cbMacUpdateLayout = function(titlebarHeight, isFullScreen) {
        const bridge = window.__cbNativeBridge;
        if (bridge && typeof bridge.applyMacLayout === 'function') {
          bridge.applyMacLayout(titlebarHeight, isFullScreen);
          return;
        }
        root.classList.toggle('cb-mac-fullscreen', Boolean(isFullScreen));
        root.style.setProperty('--cb-mac-titlebar-height', `${Math.max(0, Math.round(titlebarHeight))}px`);
      };
    })();
    """#
}
