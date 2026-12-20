// The host resolves permission and evidence at one journal sequence. Only a
// learner-selected instruction belongs in the editable outgoing question.
export interface LessonPlan {
  version: string
  goal: string
  focus: string
  action: string
  instruction: string
  reason: string
  steps: {
    relation?: string
    topic: string
    title: string
    state: string
    basis?: {
      task: string
      version: string
      step: string
      contraryStep?: string
      at: string
      result: string
      assisted?: boolean
      current?: boolean
      focus?: string
    }[]
  }[]
}

export interface BoardDraft {
  question: string
  instruction: string
  lesson?: LessonPlan
  domain?: boolean
  seq?: number
}
