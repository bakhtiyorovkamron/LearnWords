import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../../i18n'
import { speak } from '../../lib/speech'
import { AssembleGame, assembleParts, scramble, WRONG_MS } from './AssembleGame'
import type { FinishedGame, GameWord } from './types'

vi.mock('../../lib/speech', () => ({ speak: vi.fn(), useCanSpeak: () => true }))

const word = (id: string, text: string, translation: string, over: Partial<GameWord> = {}): GameWord => ({
  id, context_id: 'x', word: text, translation, transcription: '', language: 'de', created_at: '', translation_language: 'ru',
  box_level: 1, has_example: false, ...over,
})
// In this order (GamePage shuffles them before).
const words = () => [
  word('k', 'die Kerze', 'свеча', { example_sentence: 'Die ___ brennt hell.', example_gap_answer: 'Kerze', example_translation: 'Свеча ярко горит.' }),
  word('s', 'schnell', 'быстро'),
  word('g', 'gehen', 'идти'),
  word('h', 'Haus', 'дом', { article: 'das' }), // the article from the word check
]

function play(list = words()) {
  const onFinish = vi.fn<(r: FinishedGame) => void>()
  render(<AssembleGame words={list} lang="de" title="Build the word" onFinish={onFinish} onClose={() => {}} />)
  return onFinish
}
const wait = (ms: number) => act(() => { vi.advanceTimersByTime(ms) })
const tiles = () => screen.queryAllByTestId('assemble-tile') as HTMLButtonElement[]
const slots = () => screen.getAllByTestId('assemble-slot').map((s) => s.textContent)
const tapLetter = (ch: string) => {
  const tile = tiles().find((b) => b.textContent === ch && !b.disabled)
  if (!tile) throw new Error(`no free tile ${ch}`)
  fireEvent.click(tile)
}
const type = (text: string) => Array.from(text).forEach(tapLetter)
const article = (a: 'der' | 'die' | 'das') => fireEvent.click(screen.getByTestId(`assemble-article-${a}`))
const pill = () => screen.getByTestId('game-pill').textContent
const verdict = () => screen.queryByTestId('assemble-verdict')?.textContent ?? null
const next = () => fireEvent.click(screen.getByRole('button', { name: 'Next' }))

beforeEach(async () => {
  await i18n.changeLanguage('en')
  vi.useFakeTimers()
  vi.mocked(speak).mockClear()
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('assembleParts', () => {
  it('2..14 letters only; a German noun loses its article; other languages keep the word as it is', () => {
    expect(assembleParts(word('a', 'die Kerze', ''))).toEqual({ article: 'die', letters: ['K', 'e', 'r', 'z', 'e'] })
    expect(assembleParts(word('a', 'Straße', '', { article: 'die' }))).toEqual({ article: 'die', letters: ['S', 't', 'r', 'a', 'ß', 'e'] })
    expect(assembleParts(word('a', 'schön', ''))?.letters).toHaveLength(5)
    expect(assembleParts(word('a', 'café', '', { language: 'fr' }))).toEqual({ article: null, letters: ['c', 'a', 'f', 'é'] })
    expect(assembleParts(word('a', 'die hard', '', { language: 'en' }))).toBeNull() // a space, and no German article in English
    for (const bad of ['a', 'zu Hause', 'E-Mail', 'Wort1', 'Geschwindigkeit!', 'Donaudampfschiff']) {
      expect(assembleParts(word('a', bad, ''))).toBeNull()
    }
  })

  it('the tiles are never in the word\'s order', () => {
    vi.spyOn(Math, 'random').mockReturnValue(0.99999) // a shuffle that leaves everything where it is
    expect(scramble(['K', 'e', 'r', 'z', 'e']).map((t) => t.ch).join('')).not.toBe('Kerze')
    expect(scramble(['a', 'a']).map((t) => t.ch).join('')).toBe('aa') // nothing else is possible
  })
})

describe('AssembleGame', () => {
  it('the translation, the prompt, the article chips for a noun, a slot per letter and its letters as tiles', () => {
    play()
    expect(screen.getByTestId('assemble-translation').textContent).toBe('свеча')
    expect(screen.getByText('Build the word in German')).toBeTruthy()
    expect(screen.getByTestId('game-sub').textContent).toBe('1 of 4')
    expect(pill()).toBe('0')
    expect(screen.getByTestId('game-progress').style.width).toBe('0%')
    expect(['der', 'die', 'das'].map((a) => screen.getByTestId(`assemble-article-${a}`).textContent)).toEqual(['der', 'die', 'das'])
    expect(slots()).toEqual(['', '', '', '', ''])
    expect(tiles().map((t) => t.textContent).sort()).toEqual(['K', 'e', 'e', 'r', 'z']) // capital only where the word has it
  })

  it('a tile goes into the next empty slot; a filled slot gives its letter back; Clear empties them all', () => {
    play()
    tapLetter('K')
    tapLetter('e')
    expect(slots()).toEqual(['K', 'e', '', '', ''])
    const k = tiles().find((t) => t.textContent === 'K')!
    expect(k.disabled).toBe(true)
    expect(k.className).toContain('opacity-20')
    fireEvent.click(screen.getAllByTestId('assemble-slot')[0])
    expect(slots()).toEqual(['', 'e', '', '', ''])
    expect(k.disabled).toBe(false)
    tapLetter('r') // into the first empty slot
    expect(slots()).toEqual(['r', 'e', '', '', ''])
    fireEvent.click(screen.getByRole('button', { name: 'Clear' }))
    expect(slots()).toEqual(['', '', '', '', ''])
    expect(tiles().every((t) => !t.disabled)).toBe(true)
  })

  it('the article must be chosen for a noun: the letters alone are not checked', () => {
    play()
    type('Kerze')
    expect(verdict()).toBeNull()
    expect(screen.getByTestId('assemble-article-der')).not.toHaveProperty('disabled', true)
    article('die')
    expect(verdict()).toBe('Correct!')
    expect(screen.getByTestId('assemble-article-die').className).toContain('text-die')
  })

  it('a right word: "Correct!", the slots in the accent, the word read aloud with its article, the example; 10 points; Next', () => {
    play()
    article('die')
    type('Kerze')
    expect(verdict()).toBe('Correct!')
    expect(screen.getAllByTestId('assemble-slot')[0].className).toContain('bg-accent/12')
    expect(speak).toHaveBeenCalledWith('die Kerze', 'de')
    const reveal = screen.getByTestId('assemble-reveal')
    expect(reveal.textContent).toContain('die Kerze')
    expect(reveal.querySelector('.text-die')?.textContent).toBe('die ')
    expect(screen.getByTestId('assemble-example').textContent).toBe('Die Kerze brennt hell.Свеча ярко горит.')
    expect(tiles()).toHaveLength(0)
    expect(pill()).toBe('10')
    expect(screen.getByTestId('game-progress').style.width).toBe('25%')
    next()
    expect(screen.getByTestId('assemble-translation').textContent).toBe('быстро')
    expect(screen.queryByTestId('assemble-article-der')).toBeNull() // not a noun
    expect(slots()).toHaveLength(7)
    expect(screen.getByTestId('game-sub').textContent).toBe('2 of 4')
  })

  it('the hint puts the right next letter in (a wrong one there goes back) and costs 3', () => {
    play([words()[1]]) // schnell
    tapLetter('h')
    fireEvent.click(screen.getByRole('button', { name: 'Hint · −3' }))
    expect(slots()).toEqual(['s', '', '', '', '', '', ''])
    expect(tiles().find((t) => t.textContent === 'h')!.disabled).toBe(false)
    type('chnell')
    expect(verdict()).toBe('Correct!')
    expect(pill()).toBe('7')
  })

  it('a hint takes the letter from a later slot where it is wrong; a word is worth at least 2', () => {
    play([words()[2]]) // gehen
    type('eg')
    fireEvent.click(screen.getByRole('button', { name: 'Hint · −3' }))
    expect(slots()).toEqual(['g', '', '', '', ''])
    for (let i = 0; i < 4; i++) fireEvent.click(screen.getByRole('button', { name: 'Hint · −3' }))
    expect(slots()).toEqual(['g', 'e', 'h', 'e', 'n'])
    expect(verdict()).toBe('Correct!')
    expect(pill()).toBe('2') // 10 − 5 × 3, at least 2
  })

  it('a wrong word: the slots shake in red for 600 ms, then the right answer; no points, it goes with the mistakes', () => {
    play([words()[1], words()[2], words()[3], words()[0]])
    type('schnlel')
    expect(screen.getByTestId('assemble-slots').className).toContain('game-shake')
    expect(screen.getAllByTestId('assemble-slot')[0].className).toContain('border-danger')
    expect(verdict()).toBeNull()
    wait(WRONG_MS)
    expect(verdict()).toBe('The right answer:')
    expect(screen.getByTestId('assemble-verdict').className).toContain('text-danger')
    expect(slots().join('')).toBe('schnell')
    expect(screen.getByTestId('assemble-reveal').textContent).toContain('schnell')
    expect(screen.queryByTestId('assemble-example')).toBeNull() // no example for this one
    expect(pill()).toBe('0')
    expect(speak).not.toHaveBeenCalled()
  })

  it('a wrong article is a wrong word too; the right one shows', () => {
    play([words()[3]]) // das Haus
    article('der')
    type('Haus')
    expect(screen.getByTestId('assemble-slots').className).toContain('game-shake')
    wait(WRONG_MS)
    expect(verdict()).toBe('The right answer:')
    expect(screen.getByTestId('assemble-article-das').getAttribute('aria-pressed')).toBe('true')
    expect(screen.getByTestId('assemble-reveal').querySelector('.text-das')?.textContent).toBe('das ')
  })

  it('onFinish after the last Next: the words right without a mistake out of all, the mistakes, the hints', () => {
    const onFinish = play()
    article('die'); fireEvent.click(screen.getByRole('button', { name: 'Hint · −3' })); type('erze'); next() // right, 1 hint
    type('schnlel'); wait(WRONG_MS); next() // wrong
    type('gehen'); next() // right
    expect(onFinish).not.toHaveBeenCalled()
    article('das'); type('Haus'); next() // right
    expect(onFinish).toHaveBeenCalledTimes(1)
    const r = onFinish.mock.calls[0][0]
    expect(r).toMatchObject({ score: 3, of: 4, words: 4, hints: 1 })
    expect(r.mistakes.map((w) => w.id)).toEqual(['s'])
  })
})
