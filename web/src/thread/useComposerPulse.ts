import { nextTick, onScopeDispose, shallowRef } from 'vue'

// Repeated triggers need one render without the class to restart the CSS animation.
export function useComposerPulse<T extends boolean | string>(idle: T, duration: number) {
  const value = shallowRef<T>(idle)
  let timer: ReturnType<typeof setTimeout> | undefined
  let generation = 0

  function trigger(next: T) {
    const current = ++generation
    clearTimeout(timer)
    const start = () => {
      if (generation !== current) return
      value.value = next
      timer = setTimeout(() => { value.value = idle }, duration)
    }
    if (value.value === idle) start()
    else {
      value.value = idle
      void nextTick(start)
    }
  }

  onScopeDispose(() => {
    generation++
    clearTimeout(timer)
  })
  return { value, trigger }
}
