// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import MediaSurface from './MediaSurface.vue'
import PdfSurface from './PdfSurface.vue'

const getDocument = vi.hoisted(() => vi.fn())
vi.mock('pdfjs-dist', () => ({ getDocument, GlobalWorkerOptions: {} }))

afterEach(() => vi.unstubAllGlobals())

it.each([
  ['image', 'img', 'photo.png'],
  ['audio', 'audio', 'sound.mp3'],
  ['video', 'video', 'clip.mp4'],
] as const)('keeps the %s source separate from the forced download URL', (kind, tag, filePath) => {
  const rawUrl = '/api/query/file/raw?workspaceId=ws&path=' + filePath
  const wrapper = mount(MediaSurface, { props: { filePath, kind, rawUrl } })
  expect(wrapper.get(tag).attributes('src')).toBe(rawUrl)
  expect(wrapper.get('a[download]').attributes('href')).toBe(rawUrl + '&download=1')
  wrapper.unmount()
})

it('passes authenticated response bytes to PDF.js even with attachment disposition', async () => {
  const srcUrl = '/api/query/file/raw?workspaceId=ws&path=paper.pdf'
  const bytes = new Uint8Array([37, 80, 68, 70])
  const fetchFile = vi.fn().mockResolvedValue(new Response(bytes, {
    headers: { 'Content-Disposition': 'attachment; filename="paper.pdf"' },
  }))
  vi.stubGlobal('fetch', fetchFile)
  const destroy = vi.fn()
  getDocument.mockReturnValue({ promise: new Promise(() => {}), destroy })
  const wrapper = mount(PdfSurface, { props: { filePath: 'paper.pdf', srcUrl } })
  try {
    await vi.waitFor(() => expect(getDocument).toHaveBeenCalledWith(expect.objectContaining({ data: bytes })))
    expect(fetchFile).toHaveBeenCalledWith(srcUrl, expect.objectContaining({ credentials: 'include' }))
    expect(wrapper.get('a[download]').attributes('href')).toBe(srcUrl + '&download=1')
  } finally {
    wrapper.unmount()
  }
})
