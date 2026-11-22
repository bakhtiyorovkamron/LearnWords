import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import i18n from '../i18n'
import { collectionApi, foldersApi, gamesApi, meApi, wordsApi, type Me } from '../api/endpoints'
import { commitPendingDeletes, resetDeleteWords } from '../lib/deleteWords'
import { FolderPage } from './FolderPage'

vi.mock('../api/endpoints', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../api/endpoints')>()
  return {
    ...mod,
    collectionApi: { list: vi.fn(), ids: vi.fn() },
    foldersApi: { list: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn(), share: vi.fn() },
    wordsApi: { ...mod.wordsApi, move: vi.fn(), remove: vi.fn() },
    meApi: { get: vi.fn() },
    gamesApi: { records: vi.fn(), result: vi.fn() },
  }
})

const folder = (id: string, name: string, over: object = {}) => ({
  id, name, color: 'sky', created_at: '', total: 8, new_count: 0, learning_count: 0, learned_count: 2, due_today: 5, ...over,
})
const folderList = (over: object = {}) => ({
  all: { total: 30, new_count: 0, learning_count: 0, learned_count: 9, due_today: 12 },
  folders: [folder('f1', 'Tiere', over), folder('f2', 'Essen', { total: 4, learned_count: 4, due_today: 0 })],
})
const row = (n: number) => ({
  id: `c${n}`, context_id: 'x', word: `Wort${n}`, translation: `слово${n}`, transcription: '', language: 'de', created_at: '',
  box_level: 1, is_learned: false, next_review_at: new Date().toISOString(), reviewed_today: false,
})

/** /me with folder_games on or off (and a learning language). */
const me = (games: boolean, lang: 'de' | 'en' = 'de'): Me => ({
  id: 'u', email: 'a@b.co', role: 'user', learning_language: lang,
  features: { folder_games: { enabled: games, daily_limit: null, remaining: null, credits: 0 } },
})

const Where = () => <div data-testid="where">{useLocation().pathname + useLocation().search}</div>
function renderFolder(path: string) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[path]}>
        <Where />
        <Routes>
          <Route path="/words/:folder" element={<FolderPage />} />
          <Route path="/words" element={<div>HUB</div>} />
          <Route path="/games/:game" element={<div>GAME</div>} />
          <Route path="*" element={<div>elsewhere</div>} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}
const where = () => screen.getByTestId('where').textContent
const openMenu = () => fireEvent.click(screen.getByRole('button', { name: 'Actions' }))
const buttonName = (b: HTMLElement) => b.textContent || b.getAttribute('aria-label')

beforeEach(async () => {
  await i18n.changeLanguage('en')
  localStorage.clear()
  vi.mocked(foldersApi.list).mockResolvedValue(folderList() as never)
  vi.mocked(collectionApi.list).mockResolvedValue({ items: [row(1), row(2)], total: 8 } as never)
  vi.mocked(collectionApi.ids).mockResolvedValue({ ids: ['c1', 'c2'], total: 2 } as never)
  vi.mocked(wordsApi.move).mockResolvedValue({ moved: 2, previous: [] } as never)
  vi.mocked(meApi.get).mockResolvedValue(me(false))
  vi.mocked(gamesApi.records).mockResolvedValue([])
})
afterEach(() => { cleanup(); resetDeleteWords(); vi.clearAllMocks() })

describe('FolderPage: a folder', () => {
  it('the title, the word count, the ring with the percent, the learned/due line', async () => {
    renderFolder('/words/f1')
    expect(await screen.findByRole('heading', { level: 1, name: 'Tiere' })).toBeTruthy()
    expect(await screen.findByText('8 words')).toBeTruthy()
    const ring = screen.getByTestId('goal-ring')
    expect(ring.textContent).toBe('25%') // 2 of 8
    expect(screen.getByText('2 learned · 5 due today')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Back to folders' }).getAttribute('href')).toBe('/words')
  })

  it('Train → /train?folder=f1&size=5 (capped at 20)', async () => {
    renderFolder('/words/f1')
    fireEvent.click(await screen.findByRole('button', { name: 'Train' }))
    expect(where()).toBe('/train?folder=f1&size=5')
    cleanup()
    vi.mocked(foldersApi.list).mockResolvedValue(folderList({ due_today: 90 }) as never)
    renderFolder('/words/f1')
    fireEvent.click(await screen.findByRole('button', { name: 'Train' }))
    expect(where()).toBe('/train?folder=f1&size=20')
  })

  it('nothing due, 32 words → the primary "Train" opens free practice of this folder', async () => {
    vi.mocked(foldersApi.list).mockResolvedValue(folderList({ total: 32, due_today: 0 }) as never)
    renderFolder('/words/f1')
    const button = await screen.findByRole('button', { name: 'Train' }) as HTMLButtonElement
    expect(button.disabled).toBe(false)
    expect(button.className).toContain('btn-primary')
    fireEvent.click(button)
    expect(where()).toBe('/train?mode=practice&folder=f1')
  })

  it('nothing due in "All words" → free practice of the whole collection', async () => {
    vi.mocked(foldersApi.list).mockResolvedValue({ ...folderList(), all: { ...folderList().all, due_today: 0 } } as never)
    renderFolder('/words/all')
    fireEvent.click(await screen.findByRole('button', { name: 'Train' }))
    expect(where()).toBe('/train?mode=practice')
  })

  it('nothing due and only 3 words → a disabled ghost button: at least 4 words are needed', async () => {
    vi.mocked(foldersApi.list).mockResolvedValue(folderList({ total: 3, due_today: 0 }) as never)
    renderFolder('/words/f1')
    const button = await screen.findByRole('button', { name: 'Add at least 4 words' }) as HTMLButtonElement
    expect(button.disabled).toBe(true)
    expect(button.className).toContain('btn-ghost')
    expect(screen.queryByRole('button', { name: 'Train' })).toBeNull()
  })

  it('the Cards button opens the deck of this folder', async () => {
    renderFolder('/words/f1')
    const cards = await screen.findByRole('link', { name: 'Cards' })
    expect(cards.getAttribute('href')).toBe('/cards?folder=f1')
    expect(cards.className).toContain('h-12')
  })

  it('Share is there for a folder, disabled when it is empty', async () => {
    renderFolder('/words/f1')
    expect((await screen.findByRole('button', { name: 'Share' }) as HTMLButtonElement).disabled).toBe(false)
    cleanup()
    vi.mocked(foldersApi.list).mockResolvedValue(folderList({ total: 0, learned_count: 0, due_today: 0 }) as never)
    renderFolder('/words/f1')
    expect((await screen.findByRole('button', { name: 'Share' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('Share opens the share dialog of the folder', async () => {
    vi.mocked(foldersApi.share).mockResolvedValue({ url: 'https://yodla.fun/s/abc', token: 'abc' } as never)
    renderFolder('/words/f1')
    fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
    expect(await screen.findByRole('dialog', { name: /Tiere/ })).toBeTruthy()
    await waitFor(() => expect(foldersApi.share).toHaveBeenCalledWith('f1'))
  })

  it('the word list: rows with a box indicator; the query asks for this folder', async () => {
    renderFolder('/words/f1')
    expect(await screen.findAllByTestId('word-row')).toHaveLength(2)
    expect(collectionApi.list).toHaveBeenCalledWith({ status: 'all', period: 'all', sort: 'date', q: '', folder: 'f1', limit: 48, offset: 0 })
    expect(screen.getByRole('heading', { level: 2, name: 'Words' })).toBeTruthy()
    expect(screen.getAllByTestId('box-bars')).toHaveLength(2)
  })

  it('a word waiting to be deleted is not rendered; the last one gone → the empty state', async () => {
    renderFolder('/words/f1')
    fireEvent.click((await screen.findAllByTestId('word-row'))[0])
    fireEvent.click(screen.getByRole('button', { name: 'Delete word' }))
    expect(screen.getAllByTestId('word-row')).toHaveLength(1)
    expect(screen.queryByText('Wort1')).toBeNull()
    fireEvent.click(screen.getByTestId('word-row'))
    fireEvent.click(screen.getByRole('button', { name: 'Delete word' }))
    expect(screen.queryByTestId('word-row')).toBeNull()
    expect(screen.getByText('This folder has no words yet')).toBeTruthy()
    expect(wordsApi.remove).not.toHaveBeenCalled() // still within Undo time
  })

  it('an unknown folder id goes back to the hub once the folders have loaded', async () => {
    renderFolder('/words/nope')
    expect(await screen.findByText('HUB')).toBeTruthy()
    expect(where()).toBe('/words')
  })
})

describe('FolderPage: the More sheet', () => {
  it('rename opens the edit dialog of the folder', async () => {
    renderFolder('/words/f1')
    await screen.findByText('8 words')
    openMenu()
    const sheet = screen.getByRole('dialog', { name: 'Actions' })
    expect(within(sheet).getAllByRole('button').map(buttonName)).toEqual(['Edit folder', 'Select', 'Delete folder', 'Close'])
    fireEvent.click(within(sheet).getByRole('button', { name: 'Edit folder' }))
    const edit = await screen.findByRole('dialog')
    expect((within(edit).getByRole('textbox') as HTMLInputElement).value).toBe('Tiere')
  })

  it('delete asks to confirm, removes the folder and goes to the hub', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValueOnce(false).mockReturnValueOnce(true)
    vi.mocked(foldersApi.remove).mockResolvedValue(undefined as never)
    renderFolder('/words/f1')
    await screen.findByText('8 words')
    openMenu()
    fireEvent.click(screen.getByRole('button', { name: 'Delete folder' }))
    expect(foldersApi.remove).not.toHaveBeenCalled() // declined
    openMenu()
    const del = screen.getByRole('button', { name: 'Delete folder' })
    expect(del.className).toContain('text-danger')
    fireEvent.click(del)
    await waitFor(() => expect(foldersApi.remove).toHaveBeenCalledWith('f1'))
    await waitFor(() => expect(where()).toBe('/words'))
    expect(confirm).toHaveBeenCalledTimes(2)
  })

  it('"Select" turns on selection mode: checkboxes, select all, a bar to move', async () => {
    renderFolder('/words/f1')
    await screen.findAllByTestId('word-row')
    openMenu()
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getAllByRole('checkbox')).toHaveLength(2)
    fireEvent.click(screen.getByRole('button', { name: 'Select all' }))
    await waitFor(() => expect(screen.getByText('Selected: 2')).toBeTruthy())
    expect((screen.getAllByRole('checkbox') as HTMLInputElement[]).every((c) => c.checked)).toBe(true)
  })

  it('selection + move still work: pick a folder in the picker, the words are moved', async () => {
    renderFolder('/words/f1')
    fireEvent.click((await screen.findAllByTestId('word-row'))[0])
    expect(screen.queryByRole('dialog')).not.toBeNull() // outside selection mode a tap opens the word sheet
    fireEvent.keyDown(window, { key: 'Escape' })
    openMenu()
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    fireEvent.click(screen.getAllByTestId('word-row')[0])
    fireEvent.click(screen.getAllByTestId('word-row')[1])
    expect(screen.getByText('Selected: 2')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: 'Move (2)' }))
    const picker = await screen.findByRole('dialog', { name: 'Move (2)' })
    fireEvent.click(await within(picker).findByRole('button', { name: /Essen/ }))
    await waitFor(() => expect(wordsApi.move).toHaveBeenCalledWith(['c1', 'c2'], 'f2'))
    await waitFor(() => expect(screen.queryByRole('checkbox')).toBeNull()) // selection mode is over
  })

  async function selectTwo() {
    renderFolder('/words/f1')
    await screen.findAllByTestId('word-row')
    openMenu()
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    fireEvent.click(screen.getAllByTestId('word-row')[0])
    fireEvent.click(screen.getAllByTestId('word-row')[1])
  }

  it('Delete in the bar is disabled with nothing selected', async () => {
    renderFolder('/words/f1')
    await screen.findAllByTestId('word-row')
    openMenu()
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    const del = screen.getByRole('button', { name: 'Delete (0)' }) as HTMLButtonElement
    expect(del.disabled).toBe(true)
    expect(screen.getByRole('button', { name: 'Move (0)' })).toBeTruthy() // Move keeps its label
  })

  it('Delete with 2 selected opens the confirm sheet: the count and the word chips', async () => {
    await selectTwo()
    fireEvent.click(screen.getByRole('button', { name: 'Delete (2)' }))
    const sheet = screen.getByRole('dialog', { name: 'Delete 2 words?' })
    expect(within(sheet).getByRole('heading', { name: 'Delete 2 words?' })).toBeTruthy()
    expect(within(sheet).getAllByTestId('delete-chip').map((c) => c.textContent)).toEqual(['Wort1', 'Wort2'])
    expect(within(sheet).getByText(/learning progress will be lost/)).toBeTruthy()
  })

  it('the chips show up to 3 words and «+N» for the rest, also for words not loaded (Select all)', async () => {
    vi.mocked(collectionApi.list).mockResolvedValue({ items: [row(1), row(2), row(3), row(4)], total: 6 } as never)
    vi.mocked(collectionApi.ids).mockResolvedValue({ ids: ['c1', 'c2', 'c3', 'c4', 'c5', 'c6'], total: 6 } as never)
    renderFolder('/words/f1')
    await screen.findAllByTestId('word-row')
    openMenu()
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    fireEvent.click(screen.getByRole('button', { name: 'Select all' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Delete (6)' }))
    const sheet = screen.getByRole('dialog', { name: 'Delete 6 words?' })
    expect(within(sheet).getAllByTestId('delete-chip').map((c) => c.textContent)).toEqual(['Wort1', 'Wort2', 'Wort3', '+3'])
  })

  it('Cancel closes the sheet and nothing is deleted', async () => {
    await selectTwo()
    fireEvent.click(screen.getByRole('button', { name: 'Delete (2)' }))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getAllByTestId('word-row')).toHaveLength(2)
    expect(screen.getByText('Selected: 2')).toBeTruthy() // still selecting
  })

  it('Delete in the sheet deletes the 2 words, leaves select mode, and the rows disappear', async () => {
    await selectTwo()
    fireEvent.click(screen.getByRole('button', { name: 'Delete (2)' }))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Delete' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByRole('checkbox')).toBeNull()
    expect(screen.queryByTestId('word-row')).toBeNull()
    expect(wordsApi.remove).not.toHaveBeenCalled() // sent after the Undo time
    await act(() => commitPendingDeletes())
    expect(wordsApi.remove).toHaveBeenCalledWith(['c1', 'c2'])
  })

  it('cancel in the bar leaves selection mode', async () => {
    renderFolder('/words/f1')
    await screen.findAllByTestId('word-row')
    openMenu()
    fireEvent.click(screen.getByRole('button', { name: 'Select' }))
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.queryByRole('checkbox')).toBeNull()
  })
})

describe('FolderPage: all words and the words without a folder', () => {
  it('/words/all: the title, a train button without a folder, the Cards link without ?folder; no share, rename or delete', async () => {
    renderFolder('/words/all')
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toBe('All words')
    expect(await screen.findByText('30 words')).toBeTruthy()
    expect(screen.getByTestId('goal-ring').textContent).toBe('30%')
    fireEvent.click(screen.getByRole('button', { name: 'Train' }))
    expect(where()).toBe('/train?size=12')
    cleanup()
    renderFolder('/words/all')
    expect((await screen.findByRole('link', { name: 'Cards' })).getAttribute('href')).toBe('/cards')
    expect(screen.queryByRole('button', { name: 'Share' })).toBeNull()
    openMenu()
    expect(within(screen.getByRole('dialog', { name: 'Actions' })).getAllByRole('button').map(buttonName)).toEqual(['Select', 'Close'])
    expect(collectionApi.list).toHaveBeenCalledWith(expect.objectContaining({ folder: '' }))
  })

  it('/words/none: no ring, no stats line, Train always enabled → /train?folder=none&size=20', async () => {
    renderFolder('/words/none')
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toBe('No folder')
    expect(await screen.findByText('18 words')).toBeTruthy() // 30 − 8 − 4
    expect(screen.queryByTestId('goal-ring')).toBeNull()
    expect(screen.queryByText(/learned ·/)).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Train' }))
    expect(where()).toBe('/train?folder=none&size=20')
    cleanup()
    renderFolder('/words/none')
    expect((await screen.findByRole('link', { name: 'Cards' })).getAttribute('href')).toBe('/cards?folder=none')
    expect(collectionApi.list).toHaveBeenCalledWith(expect.objectContaining({ folder: 'none' }))
  })
})

describe('FolderPage: the folder sheet and the list controls', () => {
  it('the title opens the folder sheet; picking another folder navigates to it, "All words" to /words/all', async () => {
    renderFolder('/words/f1')
    fireEvent.click(await screen.findByRole('button', { name: /Tiere/ }))
    const dialog = screen.getByRole('dialog', { name: 'Choose a folder' })
    expect(within(dialog).getByRole('radio', { name: /Tiere/ }).getAttribute('aria-checked')).toBe('true')
    fireEvent.click(within(dialog).getByRole('radio', { name: /Essen/ }))
    expect(where()).toBe('/words/f2')
    await screen.findByText('4 words')
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toBe('Essen')
    fireEvent.click(screen.getByRole('button', { name: /Essen/ }))
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('radio', { name: /All words/ }))
    expect(where()).toBe('/words/all')
  })

  it('the filter chip shows the sort and the number of active filters; a change refetches', async () => {
    renderFolder('/words/f1')
    await screen.findAllByTestId('word-row')
    expect(screen.queryByTestId('filter-badge')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /Newest first/ }))
    const dialog = screen.getByRole('dialog', { name: 'Filter' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Learned' }))
    await waitFor(() => expect(collectionApi.list).toHaveBeenCalledWith(expect.objectContaining({ status: 'learned', folder: 'f1' })))
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Alphabetically' }))
    await waitFor(() => expect(screen.getByTestId('filter-badge').textContent).toBe('2'))
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.getByRole('button', { name: /A–Z/ })).toBeTruthy()
    expect(await screen.findByText('Found: 8')).toBeTruthy()
  })

  it('the search icon opens the field; typing filters (debounced), the X clears', async () => {
    renderFolder('/words/f1')
    await screen.findAllByTestId('word-row')
    expect(screen.queryByRole('textbox')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Search by word or translation…' }))
    fireEvent.change(screen.getByRole('textbox'), { target: { value: 'hund' } })
    await waitFor(() => expect(collectionApi.list).toHaveBeenCalledWith(expect.objectContaining({ q: 'hund', folder: 'f1' })))
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('')
  })

  it('empty states: an empty folder offers to add a word; filters that hide everything say "Nothing found"', async () => {
    vi.mocked(collectionApi.list).mockResolvedValue({ items: [], total: 0 })
    renderFolder('/words/f1')
    expect(await screen.findByText('This folder has no words yet')).toBeTruthy()
    const add = screen.getByRole('link', { name: 'Add a word' })
    expect(add.getAttribute('href')).toBe('/contexts/new')
    fireEvent.click(screen.getByRole('button', { name: /Newest first/ }))
    fireEvent.click(within(screen.getByRole('dialog', { name: 'Filter' })).getByRole('button', { name: 'Learned' }))
    expect(await screen.findByText('Nothing found')).toBeTruthy()
  })

  it('"Show more" loads the next page', async () => {
    const page1 = Array.from({ length: 48 }, (_, i) => row(i + 1))
    vi.mocked(collectionApi.list).mockImplementation(async (q) =>
      ({ items: (q as { offset: number }).offset === 0 ? page1 : [row(49)], total: 49 }) as never)
    renderFolder('/words/f1')
    fireEvent.click(await screen.findByRole('button', { name: /Show more/ }))
    await waitFor(() => expect(screen.getAllByTestId('word-row')).toHaveLength(49))
  })
})

describe('FolderPage: games (folder_games)', () => {
  const block = () => screen.queryByRole('heading', { level: 2, name: 'Games' })

  it('no games block while the flag is off', async () => {
    renderFolder('/words/f1')
    await screen.findByText('8 words')
    await waitFor(() => expect(meApi.get).toHaveBeenCalled())
    await act(async () => {}) // /me has answered
    expect(block()).toBeNull()
    expect(screen.queryByTestId('game-tile-assemble')).toBeNull()
    expect(gamesApi.records).not.toHaveBeenCalled()
  })

  it('no games block while /me has not loaded yet: a feature off by default never flashes', async () => {
    vi.mocked(meApi.get).mockReturnValue(new Promise(() => {}))
    renderFolder('/words/f1')
    await screen.findByText('8 words')
    expect(block()).toBeNull()
  })

  it('on: the block after the summary and before "Words"; der · die · das, then Build the word; no pairs; records in the corner', async () => {
    vi.mocked(meApi.get).mockResolvedValue(me(true))
    vi.mocked(gamesApi.records).mockResolvedValue([{ game: 'assemble', best: 7, best_of: 10, plays: 3 }])
    renderFolder('/words/f1')
    const title = await screen.findByRole('heading', { level: 2, name: 'Games' })
    const words = screen.getByRole('heading', { level: 2, name: 'Words' })
    expect(title.compareDocumentPosition(words) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getAllByTestId(/^game-tile-/).map((t) => t.dataset.testid)).toEqual(['game-tile-articles', 'game-tile-assemble'])
    expect(screen.queryByTestId('game-tile-pairs')).toBeNull()
    expect(screen.getByTestId('game-tile-articles').textContent).toContain('der · die · das')
    expect(screen.getByTestId('game-tile-assemble').textContent).toContain('Build the word')
    expect((await screen.findByTestId('game-record-assemble')).textContent).toBe('7/10')
    expect(screen.queryByTestId('game-record-articles')).toBeNull() // never played here
    expect(gamesApi.records).toHaveBeenCalledWith('f1')
  })

  it('another learning language: Build the word only (der · die · das is German only)', async () => {
    vi.mocked(meApi.get).mockResolvedValue(me(true, 'en'))
    renderFolder('/words/f1')
    expect(await screen.findByTestId('game-tile-assemble')).toBeTruthy()
    expect(screen.queryByTestId('game-tile-articles')).toBeNull()
    expect(screen.queryByTestId('game-tile-pairs')).toBeNull()
  })

  it('a tile opens its sheet: the rule, the words it is played with, the record; Play → /games/assemble?folder=f1', async () => {
    vi.mocked(meApi.get).mockResolvedValue(me(true))
    vi.mocked(gamesApi.records).mockResolvedValue([{ game: 'assemble', best: 6, best_of: 10, plays: 1 }])
    renderFolder('/words/f1')
    await screen.findByTestId('game-record-assemble')
    fireEvent.click(screen.getByTestId('game-tile-assemble'))
    const sheet = screen.getByRole('dialog', { name: 'Build the word' })
    expect(within(sheet).getByText('See the translation — build the word from its letters. A hint costs 3 points.')).toBeTruthy()
    expect(within(sheet).getByText('8 words from the folder')).toBeTruthy() // min(10, 8)
    expect(within(sheet).getByText('best 6/10')).toBeTruthy()
    fireEvent.click(within(sheet).getByRole('button', { name: 'Play' }))
    expect(where()).toBe('/games/assemble?folder=f1')
  })

  it('the der · die · das sheet: the falling rule, it plays the nouns, the record in points; "all words" opens it with folder=all', async () => {
    vi.mocked(meApi.get).mockResolvedValue(me(true))
    vi.mocked(gamesApi.records).mockResolvedValue([{ game: 'articles', best: 340, best_of: null, plays: 2 }])
    renderFolder('/words/all')
    expect((await screen.findByTestId('game-record-articles')).textContent).toBe('340')
    fireEvent.click(screen.getByTestId('game-tile-articles'))
    const sheet = screen.getByRole('dialog', { name: 'der · die · das' })
    expect(within(sheet).getByText('Words fall — tap the basket with the right article. Faster every level, three lives.')).toBeTruthy()
    expect(within(sheet).getByText('Nouns from the folder')).toBeTruthy()
    expect(within(sheet).getByText('best 340')).toBeTruthy()
    fireEvent.click(within(sheet).getByRole('button', { name: 'Play' }))
    expect(where()).toBe('/games/articles?folder=all')
  })

  it('fewer than 4 words in the folder: Play is disabled and says so', async () => {
    vi.mocked(meApi.get).mockResolvedValue(me(true))
    vi.mocked(foldersApi.list).mockResolvedValue(folderList({ total: 3 }) as never)
    renderFolder('/words/f1')
    fireEvent.click(await screen.findByTestId('game-tile-assemble'))
    const play = within(screen.getByRole('dialog', { name: 'Build the word' })).getByRole('button', { name: 'Add at least 4 words' })
    expect((play as HTMLButtonElement).disabled).toBe(true)
  })
})
