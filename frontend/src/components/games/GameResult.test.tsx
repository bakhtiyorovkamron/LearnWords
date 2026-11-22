import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../../i18n'
import { foldersApi, wordsApi, type GameResultResponse } from '../../api/endpoints'
import { GameResult } from './GameResult'
import { gameById } from './registry'
import type { FinishedGame, GameWord } from './types'

vi.mock('../../api/endpoints', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../../api/endpoints')>()
  return { ...mod, foldersApi: { list: vi.fn() }, wordsApi: { ...mod.wordsApi, setRepeat: vi.fn() } }
})
vi.mock('../Toaster', () => ({ toast: vi.fn() }))

const word = (n: number, over: Partial<GameWord> = {}): GameWord => ({
  id: `c${n}`, context_id: 'x', word: `Wort${n}`, translation: `слово${n}`, transcription: '', language: 'de', created_at: '',
  translation_language: 'ru', box_level: 1, has_example: false, ...over,
})
const assemble = gameById('assemble')!
const articles = gameById('articles')!
const assembleResult = (mistakes: GameWord[] = []): FinishedGame => ({ score: 8 - mistakes.length, of: 8, words: 8, mistakes, hints: 1 })
type Save = { pending: boolean; error: boolean; data?: GameResultResponse }
const saved = (data: GameResultResponse): Save => ({ pending: false, error: false, data })

function show(props: Partial<React.ComponentProps<typeof GameResult>> = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const invalidate = vi.spyOn(qc, 'invalidateQueries')
  const onAgain = vi.fn()
  const onBack = vi.fn()
  render(
    <QueryClientProvider client={qc}>
      <GameResult game={assemble} folder="f1" result={assembleResult()} save={{ pending: true, error: false }}
        onAgain={onAgain} onBack={onBack} {...props} />
    </QueryClientProvider>,
  )
  return { invalidate, onAgain, onBack }
}
const pill = () => screen.getByTestId('game-record').textContent

beforeEach(async () => {
  await i18n.changeLanguage('en')
  vi.mocked(foldersApi.list).mockResolvedValue({
    all: { total: 30, new_count: 0, learning_count: 0, learned_count: 0, due_today: 0 },
    folders: [{ id: 'f1', name: 'Tiere', color: 'sky', created_at: '', total: 8, new_count: 0, learning_count: 0, learned_count: 0, due_today: 0 }],
  } as never)
  vi.mocked(wordsApi.setRepeat).mockResolvedValue({ marked: true })
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

describe('GameResult', () => {
  const cell = (label: string) => screen.getByText(label).previousElementSibling?.textContent

  it('Build the word: the kicker (game · folder), right / of, a placeholder while saving; words · mistakes · hints', async () => {
    show({ result: assembleResult([word(1), word(2)]) })
    expect(await screen.findByText('Build the word · Tiere')).toBeTruthy()
    expect(screen.getByTestId('game-score').textContent).toBe('6/8')
    expect(screen.getByTestId('game-record-pending')).toBeTruthy()
    expect(cell('words')).toBe('8')
    expect(cell('mistakes')).toBe('2')
    expect(cell('hint')).toBe('1')
  })

  it('a new record: "New best · was …" in the accent, with the old best’s "out of"; the first one: "Your first best"', () => {
    show({
      before: { game: 'assemble', best: 6, best_of: 10, plays: 3 },
      save: saved({ record: { game: 'assemble', best: 7, best_of: 8, plays: 4 }, new_record: true, previous: 6 }),
    })
    expect(pill()).toBe('New best · was 6/10')
    expect(screen.getByTestId('game-record').className).toContain('bg-accent/15')
    cleanup()
    show({ save: saved({ record: { game: 'assemble', best: 7, best_of: 8, plays: 1 }, new_record: true, previous: null }) })
    expect(pill()).toBe('Your first best')
  })

  it('no record: the best to beat, plain', () => {
    show({ save: saved({ record: { game: 'assemble', best: 7, best_of: 8, plays: 5 }, new_record: false, previous: null }) })
    expect(pill()).toBe('Best: 7/8')
    expect(screen.getByTestId('game-record').className).not.toContain('bg-accent/15')
  })

  it('der · die · das: the points, the old best in points; points · level · mistakes; "all words" as the folder', async () => {
    show({
      game: articles, folder: 'all',
      result: { score: 340, of: null, words: 31, mistakes: [word(1), word(2), word(3)], level: 4 },
      before: { game: 'articles', best: 280, best_of: null, plays: 2 },
      save: saved({ record: { game: 'articles', best: 340, best_of: null, plays: 3 }, new_record: true, previous: 280 }),
    })
    expect(screen.getByText('der · die · das · All words')).toBeTruthy()
    expect(screen.getByTestId('game-score').textContent).toBe('340')
    expect(pill()).toBe('New best · was 280')
    expect(cell('points')).toBe('340')
    expect(cell('level')).toBe('4')
    expect(cell('mistakes')).toBe('3')
  })

  it('the save failed: a small error line', () => {
    show({ save: { pending: false, error: true } })
    expect(screen.getByText('The result was not saved').className).toContain('text-danger')
  })

  it('no mistakes: no list and no "Review later"', () => {
    show()
    expect(screen.queryByText('Mistakes')).toBeNull()
    expect(screen.queryByRole('button', { name: /Review later/ })).toBeNull()
  })

  it('"Review later" marks every mistake, then shows the done state and refreshes the lists', async () => {
    const { invalidate } = show({ result: assembleResult([word(1, { word: 'der Hund', article: 'der' }), word(2)]) })
    expect(screen.getAllByTestId('game-mistake').map((r) => r.textContent)).toEqual(['der Hundслово1', 'Wort2слово2'])
    expect(screen.getByText('These words will come first in the cards and in training.')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Review later · 2' }))
    const done = await screen.findByRole('button', { name: "We'll review them first · 2" })
    expect((done as HTMLButtonElement).disabled).toBe(true)
    expect(wordsApi.setRepeat).toHaveBeenCalledTimes(2)
    expect(wordsApi.setRepeat).toHaveBeenCalledWith('c1', true)
    expect(wordsApi.setRepeat).toHaveBeenCalledWith('c2', true)
    await waitFor(() => {
      for (const key of ['collection', 'folders', 'review-due', 'cards']) expect(invalidate).toHaveBeenCalledWith({ queryKey: [key] })
    })
  })

  it('"Review later" fails: a toast, and the button can be pressed again', async () => {
    const { toast } = await import('../Toaster')
    vi.mocked(wordsApi.setRepeat).mockRejectedValue(new Error('down'))
    show({ result: assembleResult([word(1)]) })
    const button = screen.getByRole('button', { name: 'Review later · 1' })
    fireEvent.click(button)
    await waitFor(() => expect(toast).toHaveBeenCalledWith("Couldn't save the mark"))
    expect((button as HTMLButtonElement).disabled).toBe(false)
  })

  it('Play again and Back to the folder; the X goes back too', () => {
    const { onAgain, onBack } = show()
    fireEvent.click(screen.getByRole('button', { name: 'Play again' }))
    fireEvent.click(screen.getByRole('button', { name: 'Back to the folder' }))
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(onAgain).toHaveBeenCalledTimes(1)
    expect(onBack).toHaveBeenCalledTimes(2)
  })
})
