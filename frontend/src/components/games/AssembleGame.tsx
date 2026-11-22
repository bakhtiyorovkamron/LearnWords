import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Lightbulb, Volume2, X, Zap } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ARTICLE_COLOR, splitArticle, type Article } from '../../lib/article'
import { fillGap } from '../../lib/gap'
import { learningVars } from '../../lib/learningLang'
import { shuffle } from '../../lib/quiz'
import { speak, useCanSpeak } from '../../lib/speech'
import { GameHeader } from './GameHeader'
import type { GameProps, GameWord } from './types'

export const ASSEMBLE_WORDS = 10 // words in one game (fewer when the folder has fewer)
const MIN_LETTERS = 2
const MAX_LETTERS = 14
const LONG = 8 // more letters than this: smaller slots
export const HINT_COST = 3
const WORD_POINTS = 10
const MIN_POINTS = 2 // a right word is worth at least this, however many hints
export const WRONG_MS = 600 // the slots shake in red this long before the right word shows
const ARTICLES: Article[] = ['der', 'die', 'das']
const ONLY_LETTERS = /^\p{L}+$/u

/**
 * A word as "Build the word" plays it: a German noun's article split off, and its letters. null when
 * it does not fit: 2..14 letters, letters only (no spaces, digits or punctuation).
 */
export function assembleParts(card: Pick<GameWord, 'word' | 'article' | 'language'>): { article: Article | null; letters: string[] } | null {
  const { article, rest } = card.language === 'de' ? splitArticle(card.word, card.article) : { article: null, rest: card.word.trim() }
  const text = rest.normalize('NFC')
  const letters = Array.from(text)
  if (letters.length < MIN_LETTERS || letters.length > MAX_LETTERS || !ONLY_LETTERS.test(text)) return null
  return { article, letters }
}

type Tile = { id: number; ch: string }

/** The letters as tiles, shuffled — never in the word's own order (unless every letter is the same). */
export function scramble(letters: string[]): Tile[] {
  const tiles = letters.map((ch, id) => ({ id, ch }))
  if (new Set(letters).size < 2) return tiles
  const word = letters.join('')
  for (let i = 0; i < 20; i++) {
    const s = shuffle(tiles)
    if (s.map((tile) => tile.ch).join('') !== word) return s
  }
  return [...tiles.slice(1), tiles[0]] // moved by one: differs from the word, as not every letter is the same
}

type Phase = 'play' | 'wrong' | 'right' | 'shown' // wrong: the red flash; shown: the right word after it

// The article chips; chosen = in the article's colour.
const CHIP: Record<Article, string> = {
  der: 'border-der/50 bg-der/12 text-der',
  die: 'border-die/50 bg-die/12 text-die',
  das: 'border-das/50 bg-das/12 text-das',
}

/**
 * Build the word (every learning language): the translation, the word's letters shuffled as tiles;
 * a tap puts a tile into the next empty slot, a tap on a filled slot gives its letter back. A German
 * noun also needs its article. Once every slot is filled (and the article chosen) it is checked:
 * right → 10 points less 3 per hint (at least 2); wrong → the slots shake, the right word shows and
 * it goes with the mistakes. The score is the words right without a mistake (hints allowed), out of
 * the words played.
 */
export function AssembleGame({ words, lang, title, onFinish, onClose }: GameProps) {
  const { t } = useTranslation()
  const canSpeak = useCanSpeak(lang)
  const items = useMemo(() => words.flatMap((card) => {
    const parts = assembleParts(card)
    return parts ? [{ card, ...parts }] : []
  }), [words])
  const of = items.length
  const [index, setIndex] = useState(0)
  const item = items[index]
  const tiles = useMemo(() => (item ? scramble(item.letters) : []), [item])
  const charOf = useMemo(() => new Map(tiles.map((tile) => [tile.id, tile.ch])), [tiles])
  const [slots, setSlots] = useState<(number | null)[]>(() => new Array(items[0]?.letters.length ?? 0).fill(null))
  const [chosen, setChosen] = useState<Article | null>(null)
  const [hints, setHints] = useState(0) // this word's
  const [phase, setPhase] = useState<Phase>('play')
  const [points, setPoints] = useState(0)
  const [right, setRight] = useState(0)
  const [hintsTotal, setHintsTotal] = useState(0)
  const mistakes = useRef<GameWord[]>([])

  const timers = useRef(new Set<ReturnType<typeof setTimeout>>())
  const later = useCallback((fn: () => void, ms: number) => {
    const id = setTimeout(() => { timers.current.delete(id); fn() }, ms)
    timers.current.add(id)
  }, [])
  useEffect(() => () => { timers.current.forEach(clearTimeout) }, [])

  if (!item) return null
  const card = item.card
  const word = item.letters.join('')
  const say = () => { if (canSpeak) speak(item.article ? `${item.article} ${word}` : word, card.language) }

  /** The new slots and article; once both are complete, the check. */
  function settle(next: (number | null)[], article: Article | null, wordHints: number) {
    setSlots(next)
    setChosen(article)
    if (next.some((id) => id === null) || (item.article && !article)) return
    const ok = next.map((id) => charOf.get(id!)).join('') === word && article === item.article
    if (ok) {
      setPhase('right')
      setPoints((p) => p + Math.max(MIN_POINTS, WORD_POINTS - HINT_COST * wordHints))
      setRight((r) => r + 1)
      say()
      return
    }
    setPhase('wrong')
    if (!mistakes.current.some((m) => m.id === card.id)) mistakes.current = [...mistakes.current, card]
    later(() => setPhase('shown'), WRONG_MS)
  }

  function put(tile: Tile) {
    const i = slots.indexOf(null)
    if (phase !== 'play' || i < 0 || slots.includes(tile.id)) return
    const next = [...slots]
    next[i] = tile.id
    settle(next, chosen, hints)
  }
  function takeBack(i: number) {
    if (phase !== 'play' || slots[i] === null) return
    setSlots(slots.map((id, k) => (k === i ? null : id)))
  }
  function clear() {
    if (phase === 'play') setSlots(slots.map(() => null))
  }
  function choose(a: Article) {
    if (phase === 'play') settle(slots, a, hints)
  }

  // The first slot that is empty or wrong: the hint fills it.
  const hintAt = slots.findIndex((id, k) => id === null || charOf.get(id) !== item.letters[k])
  /** The right letter into the next slot (a wrong one there goes back first), taken from the tiles. */
  function hint() {
    if (phase !== 'play' || hintAt < 0) return
    const want = item.letters[hintAt]
    const next = [...slots]
    next[hintAt] = null
    const used = new Set(next.filter((id): id is number => id !== null))
    let tile = tiles.find((tl) => tl.ch === want && !used.has(tl.id))
    if (!tile) {
      // Every such tile sits in a later slot: take one from where it is wrong (there always is one).
      const from = next.findIndex((id, k) => k > hintAt && id !== null && charOf.get(id) === want && item.letters[k] !== want)
      tile = tiles.find((tl) => tl.id === next[from])
      if (!tile) return
      next[from] = null
    }
    next[hintAt] = tile.id
    setHints(hints + 1)
    setHintsTotal((n) => n + 1)
    settle(next, chosen, hints + 1)
  }

  function nextWord() {
    if (index + 1 >= of) {
      onFinish({ score: right, of, words: of, mistakes: mistakes.current, hints: hintsTotal })
      return
    }
    setIndex(index + 1)
    setSlots(new Array(items[index + 1].letters.length).fill(null))
    setChosen(null)
    setHints(0)
    setPhase('play')
  }

  const done = phase === 'right' || phase === 'shown'
  const long = item.letters.length > LONG
  const slotSize = long ? 'h-12 w-9 text-2xl' : 'h-14 w-[46px] text-[28px]'
  const slotLook = (filled: boolean) => phase === 'right' ? 'border-accent bg-accent/12'
    : phase === 'wrong' ? 'border-danger bg-danger/10 text-danger'
    : filled ? 'border-accent/45 bg-surface' : 'border-line bg-surface'
  const shownArticle = phase === 'shown' ? item.article : chosen
  const pillButton = 'inline-flex h-9 items-center gap-1.5 rounded-full bg-surface-2 px-3 text-[13.5px] font-semibold text-muted transition hover:text-fg disabled:opacity-50'

  return (
    <>
      <GameHeader title={title} onClose={onClose} sub={t('games.progress', { n: index + 1, total: of })}
        pill={{ icon: Zap, text: String(points) }} progress={(index + (phase === 'play' ? 0 : 1)) / of} />

      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        <div className="mt-11 text-center">
          <p data-testid="assemble-translation" lang={card.translation_language ?? undefined}
            className="break-words text-[32px] font-bold leading-tight text-fg">{card.translation}</p>
          {phase === 'right'
            ? <p data-testid="assemble-verdict" className="mt-1.5 font-bold text-accent-text">{t('games.assemble.right')}</p>
            : phase === 'shown'
              ? <p data-testid="assemble-verdict" className="mt-1.5 font-bold text-danger">{t('games.assemble.wrong')}</p>
              : <p className="mt-1.5 text-sm text-muted">{t('games.assemble.prompt', learningVars(lang))}</p>}
        </div>

        {item.article && (
          <div className="mt-4 flex justify-center gap-2" role="group" aria-label={t('games.articles.name')}>
            {ARTICLES.map((a) => (
              <button key={a} type="button" onClick={() => choose(a)} disabled={phase !== 'play'} aria-pressed={shownArticle === a}
                data-testid={`assemble-article-${a}`}
                className={`rounded-xl border px-[18px] py-2 font-serif text-xl font-semibold transition ${
                  shownArticle === a ? CHIP[a] : 'border-line text-muted'}`}>
                {a}
              </button>
            ))}
          </div>
        )}

        <div data-testid="assemble-slots" className={`mt-[18px] flex flex-wrap justify-center gap-2 ${phase === 'wrong' ? 'game-shake' : ''}`}>
          {slots.map((id, k) => {
            const ch = phase === 'shown' ? item.letters[k] : id === null ? '' : charOf.get(id) ?? ''
            return (
              <button key={k} type="button" onClick={() => takeBack(k)} disabled={phase !== 'play' || id === null}
                data-testid="assemble-slot" lang={card.language} aria-label={ch || '_'}
                className={`grid place-items-center rounded-xl border font-serif text-fg transition ${slotSize} ${slotLook(ch !== '')}`}>
                {ch}
              </button>
            )
          })}
        </div>

        {done ? (
          <div data-testid="assemble-reveal" className="mt-7 text-center">
            <div className="flex items-center justify-center gap-2.5">
              <p lang={card.language} className="font-serif text-[26px] text-fg">
                {item.article && <span className={ARTICLE_COLOR[item.article]}>{item.article} </span>}{word}
              </p>
              {canSpeak && (
                <button type="button" onClick={say} aria-label={t('quiz.listenTitle')} title={t('quiz.listenTitle')}
                  className="grid h-10 w-10 shrink-0 place-items-center rounded-full border border-line text-fg transition hover:bg-surface-2">
                  <Volume2 size={18} aria-hidden="true" />
                </button>
              )}
            </div>
            {card.example_sentence?.trim() && (
              <div data-testid="assemble-example" className="mt-3 space-y-0.5 text-[15px] text-muted">
                <p lang={card.language}>{fillGap(card)}</p>
                {card.example_translation?.trim() && <p lang={card.translation_language ?? undefined}>{card.example_translation}</p>}
              </div>
            )}
          </div>
        ) : (
          <>
            <div className="mt-[30px] flex flex-wrap justify-center gap-2">
              {tiles.map((tile) => {
                const used = slots.includes(tile.id)
                return (
                  <button key={tile.id} type="button" onClick={() => put(tile)} disabled={used || phase !== 'play'}
                    data-testid="assemble-tile" data-used={used || undefined} lang={card.language}
                    className={`h-[58px] w-[52px] rounded-[14px] border border-b-[3px] border-line bg-surface-2 font-serif text-[28px] text-fg transition active:translate-y-px ${
                      used ? 'opacity-20' : ''}`}>
                    {tile.ch}
                  </button>
                )
              })}
            </div>
            <div className="mt-[26px] flex justify-center gap-2">
              <button type="button" onClick={hint} disabled={phase !== 'play' || hintAt < 0} className={pillButton}>
                <Lightbulb size={15} aria-hidden="true" />{t('games.assemble.hint')}
              </button>
              <button type="button" onClick={clear} disabled={phase !== 'play' || slots.every((id) => id === null)} className={pillButton}>
                <X size={15} aria-hidden="true" />{t('games.assemble.clear')}
              </button>
            </div>
          </>
        )}

        {done && (
          <div className="mt-auto pb-1 pt-6">
            <button type="button" onClick={nextWord} className="btn-primary h-[52px] w-full">{t('games.assemble.next')}</button>
          </div>
        )}
      </div>
    </>
  )
}
