import { defineConfig, type Plugin } from 'vite'
import vue from '@vitejs/plugin-vue'
import { fileURLToPath, URL } from 'node:url'
import fs from 'node:fs'
import path from 'node:path'

function pdfjsStaticAssetsPlugin(): Plugin {
  const rootDir = fileURLToPath(new URL('.', import.meta.url))
  const pdfjsRoot = path.join(rootDir, 'node_modules', 'pdfjs-dist')
  const workerSrc = path.join(pdfjsRoot, 'build', 'pdf.worker.min.mjs')
  const cmapsSrc = path.join(pdfjsRoot, 'cmaps')
  const fontsSrc = path.join(pdfjsRoot, 'standard_fonts')

  const copyDir = (src: string, dest: string) => {
    if (!fs.existsSync(src)) return
    fs.mkdirSync(dest, { recursive: true })
    for (const entry of fs.readdirSync(src, { withFileTypes: true })) {
      const s = path.join(src, entry.name)
      const d = path.join(dest, entry.name)
      if (entry.isDirectory()) {
        copyDir(s, d)
      } else {
        fs.copyFileSync(s, d)
      }
    }
  }

  let isBuild = false
  let resolvedOutDir = path.join(rootDir, 'dist')

  return {
    name: 'pdfjs-static-assets',
    configResolved(config) {
      isBuild = config.command === 'build'
      resolvedOutDir = path.resolve(config.root || rootDir, config.build.outDir || 'dist')
    },
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const urlPath = (req.url || '').split('?')[0]
        if (!urlPath.startsWith('/pdfjs/')) return next()
        const rel = urlPath.slice('/pdfjs/'.length)
        let target = ''
        if (rel === 'pdf.worker.min.mjs') {
          target = workerSrc
        } else if (rel.startsWith('cmaps/')) {
          target = path.join(cmapsSrc, path.basename(rel))
        } else if (rel.startsWith('standard_fonts/')) {
          target = path.join(fontsSrc, path.basename(rel))
        }
        if (!target || !fs.existsSync(target) || !fs.statSync(target).isFile()) {
          return next()
        }
        if (target.endsWith('.mjs')) {
          res.setHeader('Content-Type', 'text/javascript; charset=utf-8')
        } else if (target.endsWith('.pfb') || target.endsWith('.ttf') || target.endsWith('.bcmap')) {
          res.setHeader('Content-Type', 'application/octet-stream')
        }
        fs.createReadStream(target).pipe(res)
      })
    },
    closeBundle() {
      if (!isBuild || process.env.VITEST) return
      const outPdfjs = path.join(resolvedOutDir, 'pdfjs')
      fs.mkdirSync(outPdfjs, { recursive: true })
      if (fs.existsSync(workerSrc)) {
        fs.copyFileSync(workerSrc, path.join(outPdfjs, 'pdf.worker.min.mjs'))
      }
      copyDir(cmapsSrc, path.join(outPdfjs, 'cmaps'))
      copyDir(fontsSrc, path.join(outPdfjs, 'standard_fonts'))
    },
  }
}

function katexWoff2OnlyPlugin(): Plugin {
  return {
    name: 'katex-woff2-only',
    enforce: 'pre',
    transform(code, id) {
      if (!id.includes('katex') || !id.endsWith('.css')) return null
      const trimmed = code
        .replace(/,url\(fonts\/[^)]+\.woff\)\s*format\(["']woff["']\)/g, '')
        .replace(/,url\(fonts\/[^)]+\.ttf\)\s*format\(["']truetype["']\)/g, '')
      return trimmed === code ? null : { code: trimmed, map: null }
    },
  }
}

export default defineConfig({
  plugins: [vue(), katexWoff2OnlyPlugin(), pdfjsStaticAssetsPlugin()],
  resolve: {
    alias: {
      '@': fileURLToPath(new URL('./src', import.meta.url)),
    },
  },
  esbuild: {
    legalComments: 'none',
  },
  server: {
    port: 5173,
    // The studio and Go actor share this one prompt outside the web root.
    fs: { allow: ['.', '../internal/kernel/actor/whiteboard'] },
    proxy: {
      '/api': {
        target: 'http://127.0.0.1:20200',
        changeOrigin: true,
        ws: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    assetsInlineLimit: (filePath) => (filePath.endsWith('.woff2') ? false : undefined),
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes('node_modules/vue/') || id.includes('node_modules/@vue/') || id.includes('node_modules/pinia/')) {
            return 'vendor-vue'
          }
          if (id.includes('node_modules/marked/') || id.includes('node_modules/dompurify/')) {
            return 'vendor-markdown'
          }
          if (id.includes('node_modules/lucide-vue-next/')) {
            return 'vendor-icons'
          }
        },
      },
    },
  },
  test: {
    environment: 'jsdom',
  },
})
