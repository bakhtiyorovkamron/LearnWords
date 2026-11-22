import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../i18n'
import { foldersApi, gamesApi, meApi, practiceApi, type Me } from '../api/endpoints'
import type { DueCard } from '../api/types'
import { isTrainingOpen } from '../lib/trainingState'
import { GamePage } from './GamePage'

vi.mock('../api/endpoints', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../api/endpoints')>()
  return {
    ...mod,
    meApi: { get: vi.fn() },
    practiceApi: { words: vi.fn(), answer: vi.fn() },
    gamesApi: { records: vi.fn(), result: vi.fn() },
    foldersApi: { list: vi.fn() },
  }
})

const me = (games: boolean): Me => ({
  id: 'u', email: 'a@b.co', role: 'user', learning_language: 'de',
  features: { folder_games: { enabled: games, daily_limit: null, remaining: null, credits: 0 } },
})
const WORDS = ['Apfel', 'Birne', 'Kirsche', 'Pflaume', 'Traube', 'Melone']
const card = (n: number, over: Partial<DueCard> = {}): DueCard => ({
  id: `c${n}`, context_id: 'x', word: WORDS[n - 1], translation: `слово${n}`, transcription: '', language: 'de', created_at: '',
  translation_language: 'ru', box_level: 1, has_example: false, ...over,
})

const Where = () => <div data-testid="where">{useLocation().pathname + useLocation().search}</div>
function open(path: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[path]}>
        <Where />
        <Routes>
          <Route path="/games/:game" element={<GamePage />} />
          <Route path="/words" element={<div>HUB</div>} />
          <Route path="/words/:folder" element={<div>FOLDER</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}
const where = () => screen.getByTestId('where').textContent

beforeEach(async () => {
  await i18n.changeLanguage('en')
  localStorage.clear()
  vi.mocked(meApi.get).mockResolvedValue(me(true))
  vi.mocked(practiceApi.words).mockResolvedValue([card(1), card(2), card(3), card(4)])
  vi.mocked(gamesApi.records).mockResolvedValue([])
  vi.mocked(gamesApi.result).mockResolvedValue({ record: { game: 'assemble', best: 4, best_of: 4, plays: 1 }, new_record: true, previous: null })
  vi.mocked(foldersApi.list).mockResolvedValue({ all: { total: 4, new_count: 0, learning_count: 0, learned_count: 0, due_today: 0 }, folders: [] } as never)
})
afterEach(() => { cleanup(); vi.clearAllMocks() })

/** Solves the word on screen with hints only, reads the revealed word and goes on. */
function solveByHints(): string {
  const hint = screen.getByRole('button', { name: 'Hint · −3' })
  while (!screen.queryByTestId('assemble-reveal')) fireEvent.click(hint)
  const word = screen.getByTestId('assemble-reveal').textContent ?? ''
  fireEvent.click(screen.getByRole('button', { name: 'Next' }))
  return word
}

describe('GamePage', () => {
  it('full screen like a training, the deck page height; a random set of 50 words of the folder', async () => {
    open('/games/assemble?folder=f1')
    expect(await screen.findByTestId('assemble-translation')).toBeTruthy()
    expect(isTrainingOpen()).toBe(true)
    const page = screen.getByTestId('game-page').className.split(/\s+/)
    expect(page).toEqual(expect.arrayContaining([
      'max-w-xl', 'h-[calc(100dvh-env(safe-area-inset-top)-env(safe-area-inset-bottom)-2rem)]', 'md:h-[calc(100dvh-5rem)]',
    ]))
    expect(practiceApi.words).toHaveBeenCalledWith('random', 'f1', '50')
    cleanup()
    expect(isTrainingOpen()).toBe(false)
  })

  it('"all" asks for every word; Build the word plays words with a translation, by their first variant, letters only', async () => {
    vi.mocked(practiceApi.words).mockResolvedValue([
      card(1, { word: 'Samstag / Sonnabend' }), card(2), card(3), card(4), card(5, { translation: '  ' }), card(6, { word: 'zu Hause' }),
    ])
    open('/games/assemble?folder=all')
    await screen.findByTestId('assemble-translation')
    expect(practiceApi.words).toHaveBeenCalledWith('random', '', '50')
    expect(screen.getByTestId('game-sub').textContent).toBe('1 of 4')
    const played = [solveByHints(), solveByHints(), solveByHints(), solveByHints()]
    expect(played.sort()).toEqual(['Birne', 'Kirsche', 'Pflaume', 'Samstag'])
  })

  it('too few words with a translation: the empty state and a way back to the folder', async () => {
    vi.mocked(practiceApi.words).mockResolvedValue([card(1), card(2), card(3), card(4, { translation: '' })])
    open('/games/assemble?folder=f1')
    expect((await screen.findByTestId('game-empty')).textContent).toContain('This game needs at least 4 words with a translation')
    fireEvent.click(screen.getByRole('button', { name: 'Back to the folder' }))
    expect(where()).toBe('/words/f1')
  })

  it('der · die · das with too few nouns: its own empty state', async () => {
    vi.mocked(practiceApi.words).mockResolvedValue([card(1, { word: 'der Hund' }), card(2, { word: 'Katze', article: 'die' }), card(3), card(4), card(5)])
    open('/games/articles?folder=none')
    expect((await screen.findByTestId('game-empty')).textContent).toContain('You need at least 4 nouns with an article')
    expect(practiceApi.words).toHaveBeenCalledWith('random', 'none', '50')
  })

  it('der · die · das with enough nouns: one of them falls, level 1', async () => {
    vi.mocked(practiceApi.words).mockResolvedValue([
      card(1, { word: 'der Hund' }), card(2, { word: 'Katze', article: 'die' }), card(3, { word: 'das Haus' }), card(4, { word: 'der Tisch' }), card(5),
    ])
    open('/games/articles?folder=f1')
    const word = await screen.findByTestId('articles-word')
    expect(['Hund', 'Katze', 'Haus', 'Tisch']).toContain(word.textContent)
    expect(screen.getByTestId('game-sub').textContent).toBe('level 1')
  })

  it('the flag off → back to the folder page; an unknown game (pairs is gone) → the folders', async () => {
    vi.mocked(meApi.get).mockResolvedValue(me(false))
    open('/games/assemble?folder=f1')
    await waitFor(() => expect(where()).toBe('/words/f1'))
    expect(practiceApi.words).not.toHaveBeenCalled()
    cleanup()
    vi.mocked(meApi.get).mockResolvedValue(me(true))
    open('/games/pairs?folder=f1')
    await waitFor(() => expect(where()).toBe('/words'))
  })

  it('while /me loads nothing of the game shows and no words are asked for', async () => {
    vi.mocked(meApi.get).mockReturnValue(new Promise(() => {}))
    open('/games/assemble?folder=f1')
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByTestId('assemble-translation')).toBeNull()
    expect(practiceApi.words).not.toHaveBeenCalled()
    expect(where()).toBe('/games/assemble?folder=f1')
  })

  it('the X leaves for the folder page; nothing is saved', async () => {
    open('/games/assemble?folder=f1')
    await screen.findByTestId('assemble-translation')
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(where()).toBe('/words/f1')
    expect(gamesApi.result).not.toHaveBeenCalled()
  })

  it('a finished game: the result at once, the POST, the records refreshed; Play again deals a new set', async () => {
    open('/games/assemble?folder=f1')
    await screen.findByTestId('assemble-translation')
    for (let i = 0; i < 4; i++) solveByHints()
    expect((await screen.findByTestId('game-score')).textContent).toBe('4/4')
    expect(gamesApi.result).toHaveBeenCalledWith({ game: 'assemble', folder_id: 'f1', score: 4, of: 4 })
    expect((await screen.findByTestId('game-record')).textContent).toBe('Your first best')
    await waitFor(() => expect(gamesApi.records).toHaveBeenCalledTimes(2)) // invalidated after the save

    fireEvent.click(screen.getByRole('button', { name: 'Play again' }))
    expect(await screen.findByTestId('assemble-translation')).toBeTruthy()
    expect(practiceApi.words).toHaveBeenCalledTimes(2)
  })
})
