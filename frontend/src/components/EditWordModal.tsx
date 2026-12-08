import { useEffect, useState, type FormEvent } from 'react'
import { createPortal } from 'react-dom'
import { useMutation, useQueryClient, type InfiniteData } from '@tanstack/react-query'
import { Pencil } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { wordsApi, type WordUpdate } from '../api/endpoints'
import { isAIUnavailable, isRateLimited, rateLimitMessage } from '../api/client'
import type { CollectionCard, WordCard } from '../api/types'
import { toast } from './Toaster'
import { gapForm } from '../lib/gap'
import { useLearningLang } from '../lib/learningLang'
import { FolderSelect } from './Folders'

type CollectionPage = { items: CollectionCard[]; total: number }

const isInfinite = (d: unknown): d is InfiniteData<CollectionPage> =>
  !!d && typeof d === 'object' && Array.isArray((d as { pages?: unknown }).pages)

/** Does a Collection query (key ['collection', { folder, … }]) show cards of this folder? */
function viewShows(key: readonly unknown[], folderId: string | null): boolean {
  const f = (key[1] as { folder?: string } | undefined)?.folder ?? ''
  return f === '' || (f === 'none' ? !folderId : f === folderId)
}

/**
 * Puts the edited card into every cached list. Cached data is checked before it is touched: not
 * every query under these keys is a list (['collection', 'grand-total'] holds a number), and an
 * unexpected shape must never break a save that already succeeded on the server.
 */
function patchCaches(qc: ReturnType<typeof useQueryClient>, updated: CollectionCard, oldFolder: string | null) {
  const merge = <T extends WordCard>(c: T): T => (c.id === updated.id ? { ...c, ...updated } : c)
  const mergeList = (old: unknown) => (Array.isArray(old) ? old.map(merge) : old)
  qc.setQueriesData<unknown>({ queryKey: ['cards'] }, mergeList)

  const folderChanged = (updated.folder_id ?? null) !== oldFolder
  qc.setQueriesData<unknown>({ queryKey: ['collection'] }, (old: unknown) => {
    if (!isInfinite(old)) return old
    return {
      ...old,
      pages: old.pages.map((p) => ({ ...p, items: (p.items ?? []).map(merge) })),
    }
  })
  if (folderChanged) {
    // The card leaves the folder views it no longer belongs to right away…
    for (const q of qc.getQueryCache().findAll({ queryKey: ['collection'] })) {
      const data = q.state.data
      if (!isInfinite(data) || viewShows(q.queryKey, updated.folder_id ?? null)) continue
      qc.setQueryData<InfiniteData<CollectionPage>>(q.queryKey, {
        ...data,
        pages: data.pages.map((p) => {
          const items = (p.items ?? []).filter((c) => c.id !== updated.id)
          return { ...p, items, total: Math.max(p.total - (p.items.length - items.length), 0) }
        }),
      })
    }
  }
}

/** After any successful save: lists that may now be stale are re-read (and the new folder's view gets the card). */
function refreshLists(qc: ReturnType<typeof useQueryClient>, folderChanged: boolean) {
  qc.invalidateQueries({ queryKey: ['review-due'] }) // training queue is re-read next time it starts
  if (folderChanged) {
    qc.invalidateQueries({ queryKey: ['collection'] }) // the card appears in its new folder's view
    qc.invalidateQueries({ queryKey: ['folders'] }) // folder counters
  }
}

export function EditWordModal({ card, onClose }: { card: WordCard; onClose: () => void }) {
  const { t } = useTranslation()
  const learning = useLearningLang()
  const qc = useQueryClient()
  const [form, setForm] = useState({
    word: card.word,
    translation: card.translation,
    transcription: card.transcription ?? '',
    example_sentence: card.example_sentence ?? '',
    example_translation: card.example_translation ?? '',
    // What ___ stands for; offered with the word in it until a form is known.
    gap_answer: gapForm(card),
  })
  const [folderId, setFolderId] = useState(card.folder_id ?? '') // '' = no folder
  const [localError, setLocalError] = useState<string | null>(null)

  // Same endpoint/flow as on the "Add" page, but uses the CURRENT values of the form fields.
  const generate = useMutation({
    mutationFn: () => wordsApi.generateExample(form.word.trim(), form.translation.trim()),
    onSuccess: (r) => setForm((f) => ({
      ...f,
      example_sentence: r.example_sentence,
      example_translation: r.example_translation,
      gap_answer: r.example_gap_answer?.trim() || f.word.trim(),
    })),
  })
  const canGenerate = !!form.word.trim() && !!form.translation.trim()

  const save = useMutation({
    mutationFn: (u: WordUpdate) => wordsApi.update(card.id, u),
    onSuccess: (updated, sent) => {
      const oldFolder = card.folder_id ?? null
      const folderChanged = sent.folder_id !== undefined && (sent.folder_id || null) !== oldFolder
      try {
        if (updated?.id) patchCaches(qc, updated, oldFolder)
        else { // no card in the response: re-read the lists instead of guessing
          for (const key of ['cards', 'collection']) qc.invalidateQueries({ queryKey: [key] })
        }
        refreshLists(qc, folderChanged)
      } catch (e) {
        // The server already saved the card; a cache hiccup must not turn that into an error.
        console.error('edit word: updating caches failed', e)
        qc.invalidateQueries()
      }
      toast(t('cards.saved'))
      onClose()
    },
    onError: (e) => console.error('edit word: save failed', e),
  })

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  function submit(e: FormEvent) {
    e.preventDefault()
    setLocalError(null)
    if (!form.word.trim()) return setLocalError(t('editWord.errWord', learning.vars))
    if (!form.translation.trim()) return setLocalError(t('editWord.errTranslation'))
    // Send only changed fields.
    const original: Record<keyof typeof form, string> = {
      word: card.word, translation: card.translation, transcription: card.transcription ?? '',
      example_sentence: card.example_sentence ?? '', example_translation: card.example_translation ?? '',
      gap_answer: gapForm(card),
    }
    const changes: WordUpdate = {}
    for (const k of Object.keys(form) as (keyof typeof form)[]) {
      if (k === 'gap_answer') continue
      if (form[k].trim() !== original[k].trim()) changes[k] = form[k].trim()
    }
    // The form belongs to the sentence: it is sent whenever either changed (the server forgets the
    // old form for a new sentence). The word itself is stored as "unknown" — it is the default.
    if (changes.example_sentence !== undefined || form.gap_answer.trim() !== original.gap_answer.trim()) {
      const g = form.gap_answer.trim()
      changes.example_gap_answer = g && g.toLowerCase() !== form.word.trim().toLowerCase() ? g : ''
    }
    if (folderId !== (card.folder_id ?? '')) changes.folder_id = folderId
    if (!Object.keys(changes).length) return onClose()
    save.mutate(changes)
  }

  const set = (k: keyof typeof form) => (e: { target: { value: string } }) =>
    setForm((f) => ({ ...f, [k]: e.target.value }))
  const label = 'mb-1 block text-xs font-semibold uppercase tracking-wide text-muted'

  // Portal: the modal must not live inside the flip card (3D transform / click-to-flip).
  return createPortal(
    <div className="fixed inset-0 z-40 flex items-center justify-center bg-black/50 p-4"
      onMouseDown={(e) => { if (e.target === e.currentTarget) onClose() }}>
      <form onSubmit={submit} role="dialog" aria-modal="true" aria-labelledby="edit-word-title"
        className="glass max-h-[90vh] w-full max-w-lg space-y-4 overflow-y-auto p-6 text-left">
        <h2 id="edit-word-title" className="flex items-center gap-2 text-2xl font-bold text-fg"><Pencil size={22} aria-hidden="true" />{t('editWord.title')}</h2>

        <div>
          <label className={label} htmlFor="ew-word">{t('editWord.word', learning.vars)} *</label>
          <input id="ew-word" autoFocus className="field" value={form.word} onChange={set('word')} maxLength={100} />
        </div>
        <div>
          <label className={label} htmlFor="ew-tr">{t('editWord.translation')} *</label>
          <input id="ew-tr" className="field" value={form.translation} onChange={set('translation')} maxLength={500} />
        </div>
        <div>
          <label className={label} htmlFor="ew-pr">{t('editWord.pronunciation')}</label>
          <input id="ew-pr" className="field font-mono" value={form.transcription} onChange={set('transcription')} maxLength={200} />
        </div>
        <div>
          <div className="mb-1 flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
            <label className={`${label} mb-0`} htmlFor="ew-ex">{t('editWord.example')}</label>
            <button type="button" onClick={() => generate.mutate()}
              disabled={generate.isPending || !canGenerate}
              title={canGenerate ? undefined : t('newContext.hintNeedTranslation')}
              className="btn-ghost w-full justify-center text-center sm:w-auto sm:shrink-0 !px-3 !py-1 text-xs disabled:opacity-50">
              {generate.isPending ? (
                <>
                  <span className="mr-1.5 inline-block h-3.5 w-3.5 animate-spin rounded-full border-2 border-accent border-t-transparent" />
                  {t('newContext.generating')}
                </>
              ) : (
                t('newContext.generate')
              )}
            </button>
          </div>
          <textarea id="ew-ex" rows={2} className="field" value={form.example_sentence} onChange={set('example_sentence')}
            placeholder={learning.gapPlaceholder} maxLength={500} />
          {form.example_sentence.includes('___') && (
            <div className="mt-2">
              <label className={label} htmlFor="ew-gap">{t('editWord.gapAnswer')}</label>
              <input id="ew-gap" className="field font-serif" value={form.gap_answer} onChange={set('gap_answer')}
                maxLength={200} lang={learning.code} autoComplete="off" autoCapitalize="off" spellCheck={false} />
            </div>
          )}
          {generate.error && (
            <p className="mt-1 text-xs text-danger">
              {isRateLimited(generate.error)
                ? rateLimitMessage(generate.error)
                : isAIUnavailable(generate.error)
                ? t('errors.aiUnavailable')
                : (generate.error as { response?: { status?: number } }).response?.status === 503
                  ? t('newContext.generateNotConfigured')
                  : t('newContext.generateFailed')}
            </p>
          )}
        </div>
        <div>
          <label className={label} htmlFor="ew-ext">{t('editWord.exampleTranslation')}</label>
          <textarea id="ew-ext" rows={2} className="field" value={form.example_translation} onChange={set('example_translation')} maxLength={500} />
        </div>

        <div>
          <label className={label} htmlFor="ew-folder">{t('folders.fieldLabel')}</label>
          <FolderSelect value={folderId} onChange={setFolderId} className="w-full" />
        </div>

        <p className="text-xs text-faint">{t('editWord.progressKept')}</p>
        {(localError || save.error) && (
          <p className="rounded-xl border border-danger bg-surface-2 px-4 py-2 text-sm text-danger">
            {localError ?? t('errors.saveFailed')}
          </p>
        )}
        <div className="flex justify-end gap-2">
          <button type="button" onClick={onClose} className="btn-ghost">{t('editWord.cancel')}</button>
          <button type="submit" disabled={save.isPending || generate.isPending} className="btn-primary">
            {save.isPending ? t('editWord.saving') : t('editWord.save')}
          </button>
        </div>
      </form>
    </div>,
    document.body,
  )
}
