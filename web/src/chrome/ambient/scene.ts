import type { SwitchWaveTimings, ThreadScenePose } from '../ambientDirector'

export interface SceneMotion {
  threadPose: ThreadScenePose
  activeWave: SwitchWaveTimings | null
  switchActive: boolean
  switchKey: number
  ignitionActive: boolean
  ignitionKey: number
  finishActive: boolean
  finishKey: number
}
