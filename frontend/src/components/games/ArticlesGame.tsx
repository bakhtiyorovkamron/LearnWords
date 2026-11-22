import { useCallback, useEffect, useMemo, useReducer, useRef } from 'react'
import { Check, Zap } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { ARTICLE_COLOR, splitArticle, type Article } from '../../lib/article'
import { shuffle } from '../../lib/quiz'
import { speak, useCanSpeak } from '../../lib/speech'
import { GameHeader } from './GameHeader'
import type { GameProps, GameWord } from './types'

const ARTICLES: Article[] = ['der', 'die', 'das']
export const LIVES = 3
export const POINTS = 10 // × the level, for each right answer
export const LEVEL_EVERY = 8 // right answers per level
const FALL_MS = 7000 // from the top to the ground at level 1
const FALL_FACTOR = 0.85 // each level falls this much faster…
const FALL_MIN_MS = 2200 // …down to this
const MAX_ON_SCREEN = 3
export const FEEDBACK_MS = 900 // a miss stays on screen this long; nothing falls meanwhile
const FLOAT_MS = 800 // the "✓ das Bett +10" (index.css .game-float)
const POP_MS = 220 // the basket of a right answer pops
const MAX_FRAME_MS = 100 // a longer frame (a stall) counts as this much
const WORD_H = 56 // a falling word's height: leading 38 + py-2 + the border

/** Top to ground at a level: 7 s, 15 % faster each level, never under 2.2 s. */
export const fallMs = (level: number) => Math.max(FALL_MIN_MS, FALL_MS * FALL_FACTOR ** (level - 1))
/** The level after this many right answers: one up every LEVEL_EVERY. */
export const levelOf = (right: number) => 1 + Math.floor(right / LEVEL_EVERY)
/** Words on screen at once: 1 at level 1, 2 at level 2, 3 from level 3. */
const onScreenAt = (level: number) => Math.min(level, MAX_ON_SCREEN)

type Noun = { card: GameWord; article: Article; rest: string }
/** x: 0..1 across (the word stays inside), p: 0..1 down to the ground. */
type Falling = Noun & { key: number; x: number; p: number }
type Engine = {
  falling: Falling[] // oldest first: all fall at one speed, so the oldest is the lowest — the target
  bag: Noun[] // what comes next; refilled (reshuffled) when it runs out
  nextKey: number
  points: number
  lives: number
  right: number
  played: number
  mistakes: GameWord[]
  miss: { key: number; tapped: Article | null } | null // tapped null: it fell
  pop: { article: Article; key: number } | null
  floats: (Falling & { gain: number })[]
  over: boolean
}

/** The next noun: from the bag, never one that is on screen already (while the bag has others). */
function draw(e: Engine, nouns: Noun[]): Noun {
  const busy = new Set(e.falling.map((f) => f.card.id))
  let i = e.bag.findIndex((n) => !busy.has(n.card.id))
  if (i < 0) {
    e.bag = shuffle(nouns)
    i = Math.max(0, e.bag.findIndex((n) => !busy.has(n.card.id)))
  }
  return e.bag.splice(i, 1)[0]
}

function spawn(e: Engine, nouns: Noun[]) {
  e.falling.push({ ...draw(e, nouns), key: e.nextKey++, x: Math.random(), p: 0 })
}

/** Room for one more word: fewer than the level allows, and the newest has fallen its share of the way. */
function spawnDue(e: Engine): boolean {
  const want = onScreenAt(levelOf(e.right))
  const newest = e.falling[e.falling.length - 1]
  return e.falling.length < want && (!newest || newest.p >= 1 / want)
}

const laneTransform = (p: number) => `translate3d(0, ${(p * 100).toFixed(3)}%, 0)`
const across = (x: number) => ({ left: `${x * 100}%`, transform: `translateX(-${x * 100}%)` })
const wordSize = (rest: string) => (rest.length > 18 ? 'text-[20px]' : rest.length > 14 ? 'text-[24px]' : 'text-[30px]')

// Each basket in its article's colour; pop = a right answer, lit = the right one after a miss.
const TONE: Record<Article, { base: string; pop: string; lit: string }> = {
  der: { base: 'border-der/45 bg-der/10 text-der', pop: 'border-der/45 bg-der/28 text-der motion-safe:-translate-y-1', lit: 'border-der bg-der/28 text-der ring-[3px] ring-der/25' },
  die: { base: 'border-die/45 bg-die/10 text-die', pop: 'border-die/45 bg-die/28 text-die motion-safe:-translate-y-1', lit: 'border-die bg-die/28 text-die ring-[3px] ring-die/25' },
  das: { base: 'border-das/45 bg-das/10 text-das', pop: 'border-das/45 bg-das/28 text-das motion-safe:-translate-y-1', lit: 'border-das bg-das/28 text-das ring-[3px] ring-das/25' },
}

/**
 * der · die · das (German only) as falling words: a noun without its article falls; the lowest one
 * on screen is the target, and a tap on a basket (or 1 / 2 / 3) answers for it. Right: +10 × level,
 * read aloud. Wrong basket or the ground: the noun shows its article, −1 life, it goes with the
 * mistakes. A level every 8 right answers: faster, and more words at once. Three lives; the score is
 * the points.
 *
 * The game state lives in a ref, moved by a requestAnimationFrame loop that writes each word's
 * transform straight to the DOM (no React render per frame); a render happens only when something
 * changes (a word comes, an answer, a miss).
 */
export function ArticlesGame({ words, lang, title, onFinish, onClose }: GameProps) {
  const { t } = useTranslation()
  const canSpeak = useCanSpeak(lang)
  const nouns = useMemo(() => words.flatMap((card): Noun[] => {
    const { article, rest } = splitArticle(card.word, card.article)
    return article ? [{ card, article, rest }] : []
  }), [words])
  const engine = useRef<Engine | null>(null)
  if (!engine.current) {
    const e: Engine = {
      falling: [], bag: shuffle(nouns), nextKey: 0, points: 0, lives: LIVES, right: 0, played: 0, mistakes: [],
      miss: null, pop: null, floats: [], over: false,
    }
    if (nouns.length > 0) spawn(e, nouns)
    engine.current = e
  }
  const [, rerender] = useReducer((n: number) => n + 1, 0)
  const lanes = useRef(new Map<number, HTMLDivElement>())

  const timers = useRef(new Set<ReturnType<typeof setTimeout>>())
  const later = useCallback((fn: () => void, ms: number) => {
    const id = setTimeout(() => { timers.current.delete(id); fn() }, ms)
    timers.current.add(id)
  }, [])
  useEffect(() => () => { timers.current.forEach(clearTimeout) }, [])

  // The latest handlers, for the frame loop and the keys (they read this render's props).
  const say = (n: Noun) => { if (canSpeak) speak(`${n.article} ${n.rest}`, n.card.language) }
  function miss(f: Falling, tapped: Article | null) {
    const e = engine.current!
    e.miss = { key: f.key, tapped }
    e.lives -= 1
    e.played += 1
    if (!e.mistakes.some((m) => m.id === f.card.id)) e.mistakes.push(f.card)
    say(f)
    rerender()
    later(() => {
      e.falling = e.falling.filter((w) => w.key !== f.key)
      e.miss = null
      if (e.lives <= 0 && !e.over) {
        e.over = true
        onFinish({ score: e.points, of: null, words: e.played, mistakes: [...e.mistakes], level: levelOf(e.right) })
      }
      rerender()
    }, FEEDBACK_MS)
  }
  function answer(tapped: Article) {
    const e = engine.current!
    const f = e.falling[0]
    if (!f || e.miss || e.over) return
    if (tapped !== f.article) return miss(f, tapped)
    const gain = POINTS * levelOf(e.right)
    e.falling.shift()
    e.points += gain
    e.right += 1
    e.played += 1
    e.pop = { article: tapped, key: f.key }
    e.floats.push({ ...f, gain })
    say(f)
    rerender()
    later(() => { if (e.pop?.key === f.key) e.pop = null; rerender() }, POP_MS)
    later(() => { e.floats = e.floats.filter((w) => w.key !== f.key); rerender() }, FLOAT_MS)
  }
  const handlers = useRef({ miss, answer })
  handlers.current = { miss, answer }

  // The frame loop: everything falls by the time passed, the lowest word may touch the ground, a
  // new word may come. Paused during a miss and while the tab is hidden.
  useEffect(() => {
    let raf = 0
    let last: number | null = null
    const frame = (now: number) => {
      raf = requestAnimationFrame(frame)
      const e = engine.current!
      const dt = last === null ? 0 : Math.min(Math.max(now - last, 0), MAX_FRAME_MS)
      last = now
      if (e.over || e.miss || document.hidden || nouns.length === 0) return
      const step = dt / fallMs(levelOf(e.right))
      for (const f of e.falling) {
        f.p = Math.min(1, f.p + step)
        const lane = lanes.current.get(f.key)
        if (lane) lane.style.transform = laneTransform(f.p)
      }
      const lowest = e.falling[0]
      if (lowest && lowest.p >= 1) return handlers.current.miss(lowest, null)
      if (spawnDue(e)) {
        spawn(e, nouns)
        rerender()
      }
    }
    raf = requestAnimationFrame(frame)
    const onVisibility = () => { last = null } // back from a hidden tab: go on from where it was
    document.addEventListener('visibilitychange', onVisibility)
    return () => {
      cancelAnimationFrame(raf)
      document.removeEventListener('visibilitychange', onVisibility)
    }
  }, [nouns])

  // 1 / 2 / 3 = der / die / das.
  useEffect(() => {
    function onKey(ev: KeyboardEvent) {
      if (ev.metaKey || ev.ctrlKey || ev.altKey) return
      const n = ['1', '2', '3'].indexOf(ev.key)
      if (n === -1) return
      ev.preventDefault()
      handlers.current.answer(ARTICLES[n])
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])

  const e = engine.current
  const level = levelOf(e.right)
  const missed = e.miss ? e.falling.find((f) => f.key === e.miss!.key) : undefined

  function basketClass(a: Article) {
    const base = 'h-[84px] rounded-[20px_20px_28px_28px] border-2 font-serif text-[28px] font-semibold motion-safe:transition motion-safe:duration-150'
    if (e.miss && e.miss.tapped === a) return `${base} game-shake border-danger bg-danger/10 text-danger`
    if (missed?.article === a) return `${base} ${TONE[a].lit}`
    if (e.pop?.article === a) return `${base} ${TONE[a].pop}`
    return `${base} ${TONE[a].base}`
  }

  return (
    <>
      <GameHeader title={title} onClose={onClose} sub={t('games.level', { n: level })} pill={{ icon: Zap, text: String(e.points) }} />
      <div className="mt-3.5 flex shrink-0 justify-center gap-1.5" role="img" aria-label={`${e.lives}/${LIVES}`}>
        {Array.from({ length: LIVES }, (_, i) => (
          <span key={i} data-testid="articles-life" data-alive={i < e.lives || undefined}
            className={`h-1.5 w-[26px] rounded-full ${i < e.lives ? 'bg-danger' : 'bg-dot-off'}`} />
        ))}
      </div>

      <div data-testid="articles-area" className="relative mb-2 mt-3 min-h-0 flex-1 overflow-hidden">
        {e.miss && (
          <p role="status" data-testid="articles-miss" className="absolute inset-x-0 top-1 z-10 text-center text-sm font-bold text-danger">
            {t(e.miss.tapped ? 'games.lifeWrong' : 'games.lifeFell')}
          </p>
        )}
        {/* The track is the area minus a word's height, so p = 1 puts a word's bottom on the ground. */}
        <div className="absolute inset-x-0 top-0" style={{ height: `calc(100% - ${WORD_H}px)` }}>
          {e.falling.map((f, i) => {
            const isMissed = e.miss?.key === f.key
            const target = i === 0 && !e.miss
            const look = isMissed ? 'border-danger bg-danger/10'
              : target ? 'border-accent bg-surface ring-[3px] ring-accent/15'
              : 'border-line bg-surface'
            return (
              <div key={f.key} data-testid="articles-lane" className="pointer-events-none absolute inset-0 will-change-transform"
                style={{ transform: laneTransform(f.p) }}
                ref={(el) => { if (el) lanes.current.set(f.key, el); else lanes.current.delete(f.key) }}>
                <div className="absolute top-0" style={across(f.x)}>
                  <span data-testid="articles-word" data-target={target || undefined} data-missed={isMissed || undefined} lang={f.card.language}
                    className={`block whitespace-nowrap rounded-[14px] border px-4 py-2 font-serif font-medium leading-[38px] text-fg ${wordSize(f.rest)} ${look}`}>
                    {isMissed && <span className={ARTICLE_COLOR[f.article]}>{f.article} </span>}{f.rest}
                  </span>
                </div>
              </div>
            )
          })}
          {e.floats.map((f) => (
            <div key={`float-${f.key}`} className="pointer-events-none absolute inset-0" style={{ transform: laneTransform(f.p) }}>
              <div className="absolute top-0" style={across(f.x)}>
                <span data-testid="articles-float" lang={f.card.language}
                  className={`game-float flex items-center gap-1 whitespace-nowrap font-serif text-lg font-semibold ${ARTICLE_COLOR[f.article]}`}>
                  <Check size={16} strokeWidth={3} aria-hidden="true" />{f.article} {f.rest} +{f.gain}
                </span>
              </div>
            </div>
          ))}
        </div>
        {/* The ground. */}
        <div aria-hidden="true" className="pointer-events-none absolute inset-x-0 bottom-0 h-0.5 opacity-60"
          style={{ backgroundImage: 'repeating-linear-gradient(90deg, var(--danger) 0 10px, transparent 10px 18px)' }} />
      </div>

      <div className="mb-4 grid shrink-0 grid-cols-3 gap-2.5" role="group" aria-label={title}>
        {ARTICLES.map((a, i) => (
          <button key={a} type="button" onClick={() => answer(a)} aria-keyshortcuts={String(i + 1)}
            data-testid={`articles-${a}`} className={basketClass(a)}>
            {a}
          </button>
        ))}
      </div>
    </>
  )
}
