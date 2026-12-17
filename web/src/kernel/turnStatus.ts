import { t as tr } from '@/i18n'

// Used by the message header and by thread summaries (including search).
export function turnStopLabel(status?: string): string {
  switch (status) {
    case 'interrupted': return tr('已中断')
    case 'cancelled': return tr('已中止')
    case 'error': return tr('异常')
    case 'paused': return tr('已暂停')
    case 'blocked': return tr('任务受阻')
    case 'limited': return tr('已达限额')
    default: return ''
  }
}
