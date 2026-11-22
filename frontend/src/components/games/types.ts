import type { DueCard } from '../../api/types'

/** A word as a game gets it: one with a translation, its first variant only (GamePage picks them). */
export type GameWord = DueCard

/** What a finished game reports: the score to save, and what the result screen shows. */
export interface FinishedGame {
  score: number // articles: the points; assemble: the words right without a mistake
  of: number | null // assemble: the words played; null for articles
  words: number // the words played
  mistakes: GameWord[] // each once, in the order they were missed
  level?: number // articles: the level reached
  hints?: number // assemble: the hints taken
}

/** The props of every game: its words, their language, the title, and the two ways out. */
export interface GameProps {
  words: GameWord[]
  lang: string
  title: string
  onFinish: (result: FinishedGame) => void
  onClose: () => void
}
