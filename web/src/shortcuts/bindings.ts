import { t } from '@/i18n'

export type Platform = 'mac-app' | 'mac' | 'other'
export const scopes = {
  global: '工作台', composer: '对话输入框', dialogue: '对话阅读区', selection: '划选工具栏',
  file: '文件编辑器', canvas: '文件画布', note: '批注输入框', scratch: '随记编辑器', board: '分步白板',
}

type Definition = readonly [scope: keyof typeof scopes, title: string, chord: string]
export const bindings = {
  'search.toggle': ['global', '全局搜索', 'Mod+K'],
  'composer.focus': ['global', '聚焦对话输入框', 'Mod+Slash'],
  'thread.new': ['global', '新建对话', 'Mod+Shift+Enter'],
  'thread.previous': ['global', '上一个对话', 'Alt+ArrowUp'],
  'thread.next': ['global', '下一个对话', 'Alt+ArrowDown'],
  'thread.last': ['global', '切回上次对话', 'Mod+Shift+L'],
  'thread.pending': ['global', '定位下一项审批或提问', 'F8'],
  'thread.stop': ['global', '停止当前执行', 'Mod+Shift+Period'],
  'thread.rename': ['global', '重命名会话', 'F2'],
  'thread.btw': ['global', '私密旁路提问 (/btw)', ''],
  'rail.toggle': ['global', '切换侧边栏', 'Mod+Backslash'],
  'canvas.files': ['global', '打开文件工作面', 'Mod+Shift+E'],
  'canvas.terminal': ['global', '打开沙箱终端', 'Ctrl+Backquote'],
  'scratch.toggle': ['global', '切换随记', 'Mod+Shift+Semicolon'],
  'composer.agent': ['composer', '切换 Agent', 'Mod+Alt+A'],
  'composer.model': ['composer', '切换模型与思考强度', 'Mod+Alt+M'],
  'composer.queue': ['composer', '查看执行队列', 'Mod+Alt+Q'],
  'canvas.diff': ['global', '查看 Git 变更', ''],
  'canvas.monitor': ['global', '服务器监测', ''],
  'schedule.toggle': ['global', '日程', ''],
  'workspace.manage': ['global', '管理工作目录', ''],
  'group.create': ['global', '新建协作组', ''],
  'settings.open': ['global', '打开设置', ''],
  'settings.shortcuts': ['global', '快捷键设置', ''],
  'composer.send': ['composer', '发送或加入队列', 'Enter'],
  'composer.stash': ['composer', '存入随记', 'Mod+S'],
  'dialogue.latest': ['dialogue', '回到最新消息', 'End'],
  'selection.explain': ['selection', '白板讲解', 'W'],
  'selection.quote': ['selection', '引用到对话框追问', 'Q'],
  'selection.stash': ['selection', '存入随记', 'D'],
  'file.save': ['file', '保存文件', 'Mod+S'],
  'canvas.apply': ['canvas', '执行全部待处理批注', 'Mod+Enter'],
  'note.add': ['note', '挂批', 'Enter'],
  'note.apply': ['note', '立即执行当前批注', 'Mod+Enter'],
  'scratch.save': ['scratch', '存入随记', 'Mod+Enter'],
  'board.previous': ['board', '上一步', 'ArrowLeft'],
  'board.next': ['board', '下一步', 'ArrowRight'],
} as const satisfies Record<string, Definition>

export type CommandId = keyof typeof bindings
export type Overrides = Partial<Record<CommandId, string>>
export const ids = Object.keys(bindings) as CommandId[]
export const globalIds = ids.filter(id => bindings[id][0] === 'global')

export function currentPlatform(): Platform {
  if (typeof document !== 'undefined' && document.documentElement.classList.contains('cb-mac-app')) return 'mac-app'
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform) ? 'mac' : 'other'
}

export function defaultKey(id: CommandId, platform: Platform): string {
  if (id === 'canvas.terminal') return platform === 'other' ? 'Mod+Backquote' : 'Ctrl+Backquote'
  if (id === 'scratch.toggle' && platform === 'mac-app') return 'Mod+Shift+D'
  return bindings[id][2]
}

const symbols: Record<string, string> = {
  Backquote: '`', Backslash: '\\', Semicolon: ';', BracketLeft: '[', BracketRight: ']',
  Minus: '-', Equal: '=', Period: '.', Comma: ',', Slash: '/', Quote: "'", Space: 'Space',
  ArrowUp: '↑', ArrowDown: '↓', ArrowLeft: '←', ArrowRight: '→',
}
const physicalKeys: Record<string, string> = Object.fromEntries(
  Object.keys(symbols).filter(key => key.length > 1).map(key => [key, key]),
)

export function formatKey(chord: string, platform: Platform) {
  if (!chord) return ''
  const mac = platform !== 'other'
  const mods: Record<string, string> = mac
    ? { Mod: '⌘', Ctrl: '⌃', Shift: '⇧', Alt: '⌥', Enter: '↵' }
    : { Mod: 'Ctrl', Enter: 'Enter' }
  return chord.split('+').map(key => mods[key] || symbols[key] || key).join(mac ? '' : '+')
}

export function chordFor(e: KeyboardEvent, platform: Platform): string {
  if (['Meta', 'Control', 'Alt', 'Shift', 'AltGraph'].includes(e.key)) return ''
  if (e.getModifierState?.('AltGraph') || e.key === 'Dead' || e.key === 'Process') return ''
  const mac = platform !== 'other'
  if (!mac && e.metaKey) return ''
  let key = e.code.replace(/^Key/, '')
  if (/^Digit[0-9]$/.test(e.code)) key = e.code.slice(-1)
  else if (/^Numpad[0-9]$/.test(e.code)) key = e.code.slice(-1)
  else if (e.code === 'NumpadEnter') key = 'Enter'
  else if (physicalKeys[e.code]) key = physicalKeys[e.code]
  else if (!key || key === 'Unidentified') key = e.key.length === 1 ? e.key.toUpperCase() : e.key
  if (!key || ['Meta', 'Control', 'Alt', 'Shift', 'AltGraph', 'Unidentified'].includes(key)) return ''
  return [(mac ? e.metaKey : e.ctrlKey) && 'Mod', mac && e.ctrlKey && 'Ctrl',
    e.altKey && 'Alt', e.shiftKey && 'Shift', key].filter(Boolean).join('+')
}

const browserReserved = new Set([
  'Mod+A', 'Mod+C', 'Mod+V', 'Mod+X', 'Mod+Z', 'Mod+Shift+Z', 'Mod+Y',
  'Mod+N', 'Mod+W', 'Mod+T', 'Mod+R', 'Mod+Shift+R', 'Mod+Shift+N',
  'Mod+Shift+T', 'Mod+L', 'Mod+F', 'Mod+P', 'Mod+0', 'Mod+Minus', 'Mod+Equal',
  'Mod+BracketLeft', 'Mod+BracketRight', 'Alt+F4', 'Mod+Q', 'Mod+H', 'Mod+M',
  'Mod+Comma', 'Mod+Shift+Backslash', 'Mod+Shift+Backquote',
  'Mod+Shift+W', 'Mod+Shift+S', 'Alt+ArrowLeft', 'Alt+ArrowRight', 'Alt+Home',
  'Ctrl+Tab', 'Ctrl+Shift+Tab', 'Ctrl+PageUp', 'Ctrl+PageDown', 'Ctrl+Shift+Escape',
  'Ctrl+Alt+Delete', 'Alt+Space', 'F1', 'F3', 'F5', 'F6', 'F11', 'F12',
  'Mod+Shift+I', 'Mod+Shift+J', 'Mod+Shift+C', 'Mod+Shift+K', 'Mod+Shift+M',
  'Mod+Alt+I', 'Mod+Alt+J', 'Mod+Alt+C',
])

export function keyProblem(id: CommandId, chord: string, platform: Platform, keyOf: (other: CommandId) => string) {
  if (!chord) return ''
  const scope = bindings[id][0]
  const last = chord.split('+').at(-1)!
  const standard = chord === defaultKey(id, platform)
  if (!standard && (['Tab', 'Escape', 'CapsLock', 'NumLock', 'ScrollLock', 'ContextMenu'].includes(last)
    || ['Backspace', 'Delete'].includes(last)
    || browserReserved.has(chord)
    || (platform === 'other' && chord === 'Mod+Period')
    || (platform !== 'mac-app' && chord === 'Mod+Shift+D'))) {
    return t('此组合已由系统、浏览器或编辑器使用')
  }
  if (!standard && !/^(Mod|Ctrl|Alt)\+/.test(chord) && !/^F([1-9]|1[0-9]|2[0-4])$/.test(last)
    && !(scope === 'selection' && /^[A-Z]$/.test(chord))) return t('请使用组合键或功能键')
  const overlaps = (left: string, right: string) => left === 'global' || right === 'global'
    || left === right || (left === 'file' && right === 'canvas') || (left === 'canvas' && right === 'file')
  const other = ids.find(candidate => {
    const otherScope = bindings[candidate][0]
    return candidate !== id && overlaps(scope, otherScope)
      && keyOf(candidate) === chord
  })
  return other ? t('此组合已用于「{0}」', [t(bindings[other][1])]) : ''
}
