let audioContext: AudioContext | null = null

function getAudioContext(): AudioContext | null {
  if (typeof window === 'undefined') return null
  if (audioContext && audioContext.state !== 'closed') return audioContext
  try {
    const browserWindow = window as Window & { webkitAudioContext?: typeof AudioContext }
    const AudioContextCtor = window.AudioContext || browserWindow.webkitAudioContext
    if (!AudioContextCtor) return null
    audioContext = new AudioContextCtor()
    return audioContext
  } catch {
    return null
  }
}

/** Resume audio during a real interaction so mobile WebViews allow a later completion chime. */
export function unlockCompletionAudio(): void {
  const context = getAudioContext()
  if (!context || context.state === 'running') return
  void context.resume().catch(() => {})
}

export function playCompletionSound(success: boolean): void {
  const context = getAudioContext()
  if (!context) return
  void context.resume().then(() => {
    if (context.state !== 'running') return
    const notes = success ? [740, 988] : [440, 330]
    const startAt = context.currentTime
    notes.forEach((frequency, index) => {
      const oscillator = context.createOscillator()
      const volume = context.createGain()
      const start = startAt + index * 0.13
      oscillator.type = 'sine'
      oscillator.frequency.value = frequency
      volume.gain.setValueAtTime(0.0001, start)
      volume.gain.exponentialRampToValueAtTime(0.075, start + 0.025)
      volume.gain.exponentialRampToValueAtTime(0.0001, start + 0.24)
      oscillator.connect(volume)
      volume.connect(context.destination)
      oscillator.start(start)
      oscillator.stop(start + 0.25)
    })
  }).catch(() => {
    // Audio remains best-effort under browser autoplay and output-device restrictions.
  })
}
