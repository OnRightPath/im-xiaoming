// @vitest-environment jsdom
import { describe, expect, it } from 'vitest'

async function loadNodeHelpers() {
  const fsMod: any = await import(/* @vite-ignore */ `${'node:'}fs`)
  const urlMod: any = await import(/* @vite-ignore */ `${'node:'}url`)
  const pathMod: any = await import(/* @vite-ignore */ `${'node:'}path`)
  const stylesDir = pathMod.dirname(urlMod.fileURLToPath(import.meta.url))
  const srcDir = pathMod.resolve(stylesDir, '..')
  const fontsDir = pathMod.join(srcDir, 'assets', 'fonts')
  return { fs: fsMod, path: pathMod, stylesDir, srcDir, fontsDir }
}

describe('cross-platform unified typography contract', () => {
  it('bundles local Inter, JetBrains Mono, and two-tier Noto Sans SC WOFF2 files within budget', async () => {
    const { fs, path, fontsDir } = await loadNodeHelpers()
    const requiredFiles = [
      'inter-latin-vf.woff2',
      'jetbrains-mono-latin-vf.woff2',
      'noto-sans-sc-core-vf.woff2',
      'noto-sans-sc-ext-vf.woff2',
      'LICENSE-OFL.txt',
    ]
    let totalWoff2Bytes = 0
    for (const file of requiredFiles) {
      const fullPath = path.join(fontsDir, file)
      expect(fs.existsSync(fullPath), `${file} must exist`).toBe(true)
      const size = fs.statSync(fullPath).size
      expect(size, `${file} must be non-empty`).toBeGreaterThan(1024)
      if (file.endsWith('.woff2')) totalWoff2Bytes += size
    }
    // Keep embedded binary footprint well below 2.5 MiB
    expect(totalWoff2Bytes).toBeLessThan(2.5 * 1024 * 1024)
  })

  it('registers bundled font faces first in tokens.css and loads fonts.css in main.ts', async () => {
    const { fs, path, stylesDir, srcDir } = await loadNodeHelpers()
    const mainTs = fs.readFileSync(path.join(srcDir, 'main.ts'), 'utf8')
    const fontsCss = fs.readFileSync(path.join(stylesDir, 'fonts.css'), 'utf8')
    const tokensCss = fs.readFileSync(path.join(stylesDir, 'tokens.css'), 'utf8')

    expect(mainTs.indexOf("import '@/styles/fonts.css'")).toBeGreaterThan(-1)
    expect(mainTs.indexOf("import '@/styles/fonts.css'")).toBeLessThan(
      mainTs.indexOf("import '@/styles/tokens.css'"),
    )

    expect(fontsCss).toContain("font-family: 'Inter'")
    expect(fontsCss).toContain("font-family: 'JetBrains Mono'")
    expect(fontsCss).toContain("font-family: 'Noto Sans SC'")
    expect(fontsCss).toContain("font-family: 'Noto Sans SC Ext'")

    // Bundled cross-platform faces must take priority over OS-specific system fonts
    expect(tokensCss).toMatch(/--font-sans:\s*'Inter',\s*'Noto Sans SC',\s*'Noto Sans SC Ext',/)
    expect(tokensCss).toMatch(/--font-mono:\s*'JetBrains Mono',\s*'Noto Sans SC',\s*'Noto Sans SC Ext',/)
  })

  it('uses crisp discrete weights and readable 16px prose rhythm in dialogue.css and prose.css', async () => {
    const { fs, path, stylesDir } = await loadNodeHelpers()
    const dialogueCss = fs.readFileSync(path.join(stylesDir, 'dialogue.css'), 'utf8')
    const proseCss = fs.readFileSync(path.join(stylesDir, 'prose.css'), 'utf8')

    expect(dialogueCss).toContain('font-size: calc(16px * var(--ui-prose-scale));')
    expect(dialogueCss).toContain('max-inline-size: 40em;')
    expect(dialogueCss).not.toMatch(/font-weight:\s*630\b/)
    expect(proseCss).not.toMatch(/font-weight:\s*620\b/)
    expect(proseCss).toContain('text-wrap: balance;')
    expect(proseCss).toContain('text-wrap: pretty;')
  })
})
