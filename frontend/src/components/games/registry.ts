import type { ComponentType } from 'react'
import type { TFunction } from 'i18next'
import type { GameName, GameRecord, LearningLang } from '../../api/endpoints'
import { splitArticle } from '../../lib/article'
import { MIN_PRACTICE_WORDS } from '../../lib/practiceQueue'
import { ArticlesGame } from './ArticlesGame'
import { AssembleGame, assembleParts, ASSEMBLE_WORDS } from './AssembleGame'
import { ArticlesIcon, ArticlesName, AssembleIcon } from './GameArt'
import { formatPoints } from './format'
import type { FinishedGame, GameProps, GameWord } from './types'

/**
 * The folder games. One entry per game: the tile, the start sheet, the game page and the result
 * screen all read it, so a new game is an entry here plus its component.
 */
export interface GameDef {
  id: GameName
  nameKey: string
  ruleKey: string
  Icon: ComponentType<{ size: number }>
  /** The name drawn its own way (der · die · das in the article colours); t(nameKey) without it. */
  Name?: ComponentType<{ className?: string }>
  Play: ComponentType<GameProps>
  minWords: number
  maxWords: number
  /** Only for these learning languages; every language without it. */
  languages?: LearningLang[]
  /** Which words of the folder it can use (they all have a translation already). */
  fits: (word: GameWord) => boolean
  notEnoughKey: string
  /** The start sheet's fact chip: what the game is played with. */
  fact: (t: TFunction, total: number) => string
  lowerIsBetter: boolean
  /** A score (or a record's best) as the screen shows it; `of` for points out of a total. */
  format: (score: number, of: number | null) => string
  /** The three cells under the result. */
  cells: (t: TFunction, r: FinishedGame) => { value: string; label: string }[]
}

const mistakesCell = (t: TFunction, r: FinishedGame) =>
  ({ value: String(r.mistakes.length), label: t('games.stat.mistakes', { count: r.mistakes.length }) })

export const GAMES: GameDef[] = [
  {
    id: 'articles',
    nameKey: 'games.articles.name',
    ruleKey: 'games.articles.rule',
    Icon: ArticlesIcon,
    Name: ArticlesName,
    Play: ArticlesGame,
    minWords: MIN_PRACTICE_WORDS,
    maxWords: 40, // they come round again (reshuffled) until the lives are gone
    languages: ['de'],
    fits: (w) => splitArticle(w.word, w.article).article !== null,
    notEnoughKey: 'games.notEnoughNouns',
    fact: (t) => t('games.articles.fact'),
    lowerIsBetter: false,
    format: formatPoints,
    cells: (t, r) => [
      { value: String(r.score), label: t('games.stat.points') },
      { value: String(r.level ?? 1), label: t('games.stat.level') },
      mistakesCell(t, r),
    ],
  },
  {
    id: 'assemble',
    nameKey: 'games.assemble.name',
    ruleKey: 'games.assemble.rule',
    Icon: AssembleIcon,
    Play: AssembleGame,
    minWords: MIN_PRACTICE_WORDS,
    maxWords: ASSEMBLE_WORDS,
    fits: (w) => assembleParts(w) !== null,
    notEnoughKey: 'games.notEnough',
    fact: (t, total) => t('games.wordsFromFolder', { count: Math.min(ASSEMBLE_WORDS, total) }),
    lowerIsBetter: false,
    format: formatPoints,
    cells: (t, r) => [
      { value: String(r.words), label: t('games.stat.words', { count: r.words }) },
      mistakesCell(t, r),
      { value: String(r.hints ?? 0), label: t('games.stat.hints', { count: r.hints ?? 0 }) },
    ],
  },
]

export const gameById = (id: string | undefined): GameDef | undefined => GAMES.find((g) => g.id === id)

/** The games of a learning language, in catalog order. */
export const gamesFor = (lang: LearningLang): GameDef[] => GAMES.filter((g) => !g.languages || g.languages.includes(lang))

/** A record's best as the screen shows it: articles "340" (points), assemble "7/10". */
export const formatRecord = (game: GameDef, rec: Pick<GameRecord, 'best' | 'best_of'>): string => game.format(rec.best, rec.best_of)
