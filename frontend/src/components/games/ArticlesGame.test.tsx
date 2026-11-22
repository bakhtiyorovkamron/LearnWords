import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../../i18n'
import { speak } from '../../lib/speech'
import { ArticlesGame, fallMs, FEEDBACK_MS, levelOf } from './ArticlesGame'
import type { FinishedGame, GameWord } from './types'

vi.mock('../../lib/speech', () => ({ speak: vi.fn(), useCanSpeak: () => true }))

type Art = 'der' | 'die' | 'das'
const noun = (id: string, word: string, translation: string, article: string | null = null): GameWord => ({
  id, context_id: 'x', word, translation, transcription: '', language: 'de', created_at: '', translation_language: 'ru',
  box_level: 1, has_example: false, article,
})
const nouns = () => [
  noun('h', 'der Hund', 'собака'),
  noun('k', 'Katze', 'кошка', 'die'), // the article from the word check, not in the word
  noun('a', 'das Haus', 'дом'),
  noun('t', 'der Tisch', 'стол'),
  noun('b', 'das Bett', 'кровать'),
  noun('l', 'die Lampe', 'лампа'),
]
// The order they fall in is random: the tests look at which noun is the target.
const ARTICLE: Record<string, Art> = { Hund: 'der', Katze: 'die', Haus: 'das', Tisch: 'der', Bett: 'das', Lampe: 'die' }

const FRAME = 16
let hidden = false

beforeEach(async () => {
  await i18n.changeLanguage('en')
  vi.useFakeTimers()
  // A frame every 16 ms of the fake clock, with the clock's time.
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => setTimeout(() => cb(Date.now()), FRAME) as unknown as number)
  vi.stubGlobal('cancelAnimationFrame', (id: number) => clearTimeout(id))
  hidden = false
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden })
  vi.mocked(speak).mockClear()
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function play(list = nouns()) {
  const onFinish = vi.fn<(r: FinishedGame) => void>()
  render(<ArticlesGame words={list} lang="de" title="der · die · das" onFinish={onFinish} onClose={() => {}} />)
  return onFinish
}
const wait = (ms: number) => act(() => { vi.advanceTimersByTime(ms) })
const fallen = () => screen.queryAllByTestId('articles-word')
const target = () => fallen().find((w) => w.dataset.target !== undefined)!
const rightOf = (el: HTMLElement): Art => ARTICLE[el.textContent!]
const wrongOf = (el: HTMLElement): Art => (['der', 'die', 'das'] as const).find((a) => a !== rightOf(el))!
const tap = (a: Art) => fireEvent.click(screen.getByTestId(`articles-${a}`))
const pill = () => screen.getByTestId('game-pill').textContent
const sub = () => screen.getByTestId('game-sub').textContent
const lives = () => screen.getAllByTestId('articles-life').filter((l) => l.dataset.alive !== undefined).length
const laneOf = (el: HTMLElement) => el.closest<HTMLElement>('[data-testid="articles-lane"]')!
/** The target answered right, then a few frames for the next word to come. */
function answerRight() {
  tap(rightOf(target()))
  wait(FRAME * 3)
}
/** The target answered wrong, and its feedback waited out. */
function answerWrong() {
  tap(wrongOf(target()))
  wait(FEEDBACK_MS + FRAME * 3)
}

describe('ArticlesGame: falling words', () => {
  it('starts with one noun falling without its article, the target; level 1, 0 points, three lives, three baskets', () => {
    play()
    expect(fallen()).toHaveLength(1)
    const word = target()
    expect(Object.keys(ARTICLE)).toContain(word.textContent)
    expect(word.className).toContain('border-accent')
    expect(sub()).toBe('level 1')
    expect(pill()).toBe('0')
    expect(lives()).toBe(3)
    expect(screen.queryByTestId('game-progress')).toBeNull()
    expect(['der', 'die', 'das'].map((a) => screen.getByTestId(`articles-${a}`).textContent)).toEqual(['der', 'die', 'das'])
    expect(screen.getByTestId('articles-das').className).toContain('text-das')
  })

  it('falls by transform: halfway after half the fall time, and the frames pause while the tab is hidden', () => {
    play()
    const lane = laneOf(target())
    expect(lane.style.transform).toBe('translate3d(0, 0.000%, 0)')
    wait(fallMs(1) / 2)
    const halfway = parseFloat(lane.style.transform.split(',')[1])
    expect(halfway).toBeGreaterThan(48)
    expect(halfway).toBeLessThan(52)
    hidden = true
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    wait(10_000)
    expect(parseFloat(lane.style.transform.split(',')[1])).toBeCloseTo(halfway, 0)
    expect(lives()).toBe(3)
  })

  it('the right basket: +10 × level, the noun is read with its article, a "✓ der Hund +10" floats up, the next noun comes', () => {
    play()
    const word = target()
    const rest = word.textContent!
    tap(rightOf(word))
    expect(pill()).toBe('10')
    expect(speak).toHaveBeenCalledWith(`${ARTICLE[rest]} ${rest}`, 'de')
    expect(screen.getByTestId('articles-float').textContent).toBe(`${ARTICLE[rest]} ${rest} +10`)
    expect(screen.getByTestId(`articles-${ARTICLE[rest]}`).className).toContain('motion-safe:-translate-y-1')
    wait(FRAME * 3)
    expect(fallen()).toHaveLength(1)
    expect(target().textContent).not.toBe(rest) // never the same noun twice in a row while there are others
    wait(800)
    expect(screen.queryByTestId('articles-float')).toBeNull()
    expect(lives()).toBe(3)
  })

  it('a wrong basket: −1 life, the noun shows its article, the right basket lights up, the wrong one flashes; the falling waits', () => {
    const onFinish = play()
    const word = target()
    const rest = word.textContent!
    const wrong = wrongOf(word) // before the tap: then the word shows its article too
    const lane = laneOf(word)
    wait(1000)
    const at = lane.style.transform
    tap(wrong)
    expect(lives()).toBe(2)
    expect(screen.getByTestId('articles-miss').textContent).toBe('wrong basket · −1 life')
    const missed = fallen().find((w) => w.dataset.missed !== undefined)!
    expect(missed.textContent).toBe(`${ARTICLE[rest]} ${rest}`)
    expect(missed.className).toContain('border-danger')
    expect(missed.querySelector(`.text-${ARTICLE[rest]}`)?.textContent).toBe(`${ARTICLE[rest]} `)
    expect(screen.getByTestId(`articles-${ARTICLE[rest]}`).className).toContain('ring-[3px]')
    expect(screen.getByTestId(`articles-${wrong}`).className).toContain('border-danger')
    expect(speak).toHaveBeenCalledWith(`${ARTICLE[rest]} ${rest}`, 'de')
    tap(ARTICLE[rest]) // a tap during the feedback counts for nothing
    expect(pill()).toBe('0')
    wait(FEEDBACK_MS - 100)
    expect(lane.style.transform).toBe(at)
    expect(screen.getByTestId('articles-miss')).toBeTruthy()
    wait(100 + FRAME * 3)
    expect(screen.queryByTestId('articles-miss')).toBeNull()
    expect(fallen().map((w) => w.textContent)).not.toContain(`${ARTICLE[rest]} ${rest}`)
    expect(fallen()).toHaveLength(1)
    expect(onFinish).not.toHaveBeenCalled()
  })

  it('a noun that reaches the ground: −1 life, "it fell", and it goes with the mistakes', () => {
    play()
    const rest = target().textContent!
    wait(fallMs(1) - 200)
    expect(lives()).toBe(3)
    wait(300)
    expect(lives()).toBe(2)
    expect(screen.getByTestId('articles-miss').textContent).toBe('it fell · −1 life')
    expect(fallen().find((w) => w.dataset.missed !== undefined)?.textContent).toBe(`${ARTICLE[rest]} ${rest}`)
    expect(speak).toHaveBeenCalledWith(`${ARTICLE[rest]} ${rest}`, 'de')
  })

  it('no lives left: onFinish once with the points, no "of", the level and the mistakes', () => {
    const onFinish = play()
    answerRight()
    answerRight()
    const missed: string[] = []
    for (let i = 0; i < 3; i++) {
      missed.push(target().textContent!)
      answerWrong()
    }
    expect(onFinish).toHaveBeenCalledTimes(1)
    const r = onFinish.mock.calls[0][0]
    expect(r.score).toBe(20)
    expect(r.of).toBeNull()
    expect(r.level).toBe(1)
    expect(r.words).toBe(5)
    const byId = new Map(nouns().map((n) => [n.word.replace(/^(der|die|das) /, ''), n.id]))
    expect(r.mistakes.map((w) => w.id)).toEqual([...new Set(missed)].map((m) => byId.get(m)))
    wait(10_000) // nothing falls any more
    expect(onFinish).toHaveBeenCalledTimes(1)
  })

  it('a level every 8 right answers: +10 × level, faster, and a second word at once', () => {
    play()
    for (let i = 0; i < 7; i++) answerRight()
    expect(sub()).toBe('level 1')
    expect(pill()).toBe('70')
    answerRight()
    expect(sub()).toBe('level 2')
    expect(pill()).toBe('80')
    answerRight()
    expect(pill()).toBe('100') // +20 at level 2
    expect(levelOf(8)).toBe(2)
    expect(fallMs(2)).toBeCloseTo(7000 * 0.85)
    expect(fallMs(30)).toBe(2200)

    // Level 2: a second noun once the first is halfway down; the lower one is the target.
    expect(fallen()).toHaveLength(1)
    const first = target()
    wait(fallMs(2) / 2 + FRAME * 2)
    expect(fallen()).toHaveLength(2)
    expect(target()).toBe(first)
    expect(fallen()[1].dataset.target).toBeUndefined()
  })

  it('keys 1 / 2 / 3 answer der / die / das', () => {
    play()
    const key = { der: '1', die: '2', das: '3' } as const
    fireEvent.keyDown(window, { key: key[rightOf(target())] })
    expect(pill()).toBe('10')
    wait(FRAME * 3)
    fireEvent.keyDown(window, { key: key[wrongOf(target())] })
    expect(lives()).toBe(2)
  })
})
