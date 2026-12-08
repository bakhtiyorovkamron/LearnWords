import { useEffect, useRef, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Camera, Check, CircleAlert, Clock, Folder as FolderIcon, Loader2, ShoppingBag } from 'lucide-react'
import { Trans, useTranslation } from 'react-i18next'
import { useNavigate } from 'react-router-dom'
import { foldersApi, photoApi, searchApi, type Me, type Pack, type PhotoImportResult, type PhotoWord, type PurchaseOverview, type PurchaseRequest } from '../api/endpoints'
import { apiErrorInfo, errorMessage, isAIUnavailable, isFeatureError, isTelegramRequired } from '../api/client'
import { ARTICLE_COLOR, splitArticle } from '../lib/article'
import { useLearningLang } from '../lib/learningLang'
import { useFeatures } from '../lib/features'
import { PhotoQualityError, isPhotoType, isReadInTiles, preparePhoto } from '../lib/photo'
import { takeHandedOffPhoto } from '../lib/photoHandoff'
import { formatUZS } from '../lib/money'
import { pendingRequest, purchaseErrorText, useCreatePurchase, usePurchaseOverview } from '../lib/purchases'
import { BuySheet, bestPack, type BuyMode } from './BuySheet'
import { FOLDER_COLORS, FolderSelect, useFolders } from './Folders'
import { toast } from './Toaster'
import { TelegramRequiredPrompt } from './WordLimitNotice'

/**
 * "Add from a photo": take or choose a picture of a textbook page, review the words found, add the
 * chosen ones. One photo costs one unit of the daily quota (shown), or a bought photo once those are
 * used up; the words are saved only when the user confirms, through the same call as the search page.
 */
// Which message a rejected photo gets: by the on-device verdict, or by the server's code (422, or
// 502 photo_too_slow for a page too dense to read in time). All of them were not charged.
// photo_needs_ai: only the AI's vision can read it, and today's free photos of that kind are used up.
const REJECTIONS = { too_small: 'photo.errTooSmall', too_dark: 'photo.errTooDark', blurry: 'photo.errBlurry' } as const
const REJECTION_CODES: Record<string, string> = {
  photo_not_document: 'photo.errNotDocument',
  photo_unreadable: 'photo.errUnreadable',
  photo_too_slow: 'photo.errTooSlow',
  photo_needs_ai: 'photo.errNeedsAI',
}

const BIG_DOTS_UP_TO = 5 // quota dots: larger up to this limit, smaller above it
const MAX_DOTS = 12 // above this the pill shows the text only

/** Puts what an import (or a 429) said about the quota into the /me cache, until /me is re-read. */
function patchPhotoQuota(m: Me | undefined, q: { remaining?: number | null; credits?: number }): Me | undefined {
  const f = m?.features?.photo_import
  if (!m?.features || !f) return m
  return { ...m, features: { ...m.features, photo_import: {
    ...f,
    ...(q.remaining !== undefined && { remaining: q.remaining }),
    ...(typeof q.credits === 'number' && { credits: q.credits }),
  } } }
}

/** Tells the user once when a request they saw waiting is paid, and re-reads /me (the new photos). */
function usePaidToast(overview: PurchaseOverview | undefined) {
  const { t } = useTranslation()
  const qc = useQueryClient()
  const waiting = useRef(new Set<string>())
  useEffect(() => {
    for (const r of overview?.requests ?? []) {
      if (r.status === 'pending') waiting.current.add(r.id)
      else if (waiting.current.delete(r.id) && r.status === 'paid') {
        toast(t('buy.paidToast', { n: r.amount }), { icon: ShoppingBag, ms: 6000 })
        void qc.invalidateQueries({ queryKey: ['me'] })
      }
    }
  }, [overview, qc, t])
}

/** One dot per free photo of the day, the ones left in accent. Nothing above MAX_DOTS. */
function QuotaDots({ limit, left }: { limit: number; left: number }) {
  if (limit > MAX_DOTS) return null
  // Up to 5 photos: roomy dots; up to 12: small ones (10 fit a 360 px screen); more: text only.
  const small = limit > BIG_DOTS_UP_TO
  return (
    <span className={`flex shrink-0 ${small ? 'gap-1' : 'gap-1.5'}`} aria-hidden="true">
      {Array.from({ length: limit }, (_, i) => (
        <span key={i} data-testid="photo-dot" data-filled={i < left}
          className={`${small ? 'h-1.5 w-1.5' : 'h-2 w-2'} rounded-full ${i < left ? 'bg-accent' : 'bg-dot-off'}`} />
      ))}
    </span>
  )
}

/** A price that may break before the currency (only there): three cards leave little width on a phone. */
const wrappable = (price: string) => price.replace(/\s(?=\S+$)/, ' ')

/** Step A of buying, right in the card: the packs side by side (the best one selected) and "Buy". */
function InlinePacks({ packs, onCreated }: { packs: Pack[]; onCreated: (r: PurchaseRequest) => void }) {
  const { t, i18n } = useTranslation()
  const create = useCreatePurchase()
  const [chosen, setChosen] = useState<string | null>(null)
  const best = bestPack(packs)
  const selected = packs.find((p) => p.id === chosen) ?? best ?? packs[0]
  return (
    <div className="space-y-3">
      <div className="grid grid-cols-3 gap-2 pt-1">
        {packs.map((p) => (
          <button key={p.id} type="button" data-testid={`card-pack-${p.id}`} aria-pressed={p.id === selected.id}
            disabled={create.isPending} onClick={() => { create.reset(); setChosen(p.id) }}
            className={`relative min-w-0 rounded-[14px] border px-1.5 pb-2.5 pt-3.5 text-center transition ${
              p.id === best?.id ? 'border-accent bg-accent/8' : 'border-line bg-surface-2'} ${
              p.id === selected.id ? 'ring-2 ring-accent' : ''}`}>
            {p.id === best?.id && (
              <span data-testid="card-best" className="absolute left-1/2 top-0 -translate-x-1/2 -translate-y-1/2 whitespace-nowrap rounded-full bg-accent px-2 text-[10.5px] font-extrabold text-on-accent">
                {t('buy.best')}
              </span>
            )}
            <span className="block text-[26px] font-extrabold leading-none text-fg">{p.amount}</span>
            <span className="block text-xs text-muted">{t('buy.unit', { count: p.amount })}</span>
            <span className="mt-1.5 block text-[14.5px] font-bold tabular-nums text-fg">{wrappable(formatUZS(p.price_uzs, i18n.language))}</span>
            <span className="block text-[11px] text-faint">
              {t('buy.perPhoto', { price: formatUZS(Math.round(p.price_uzs / p.amount), i18n.language) })}
            </span>
          </button>
        ))}
      </div>
      <button type="button" className="btn-primary h-[52px] w-full" aria-busy={create.isPending} disabled={create.isPending}
        onClick={() => create.mutate(selected.id, { onSuccess: onCreated })}>
        {create.isPending
          ? <Loader2 size={18} aria-hidden="true" className="animate-spin" />
          : <ShoppingBag size={18} aria-hidden="true" />}
        {t('buy.cta')}
      </button>
      {create.error && <p role="alert" className="text-sm text-danger">{purchaseErrorText(create.error)}</p>}
    </div>
  )
}

/** Today as dd.MM — the default folder is named after the lesson day. */
function todayLabel(d = new Date()): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getDate())}.${p(d.getMonth() + 1)}`
}

/**
 * disabled: the user is at the word limit without Telegram (the page says so above): no photo is read
 * — it would use up a photo for words that cannot be added — and nothing is added.
 */
export function PhotoImport({ disabled = false }: { disabled?: boolean } = {}) {
  const { t, i18n } = useTranslation()
  const learning = useLearningLang()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const { isOn, remaining, dailyLimit, credits } = useFeatures()
  const limit = dailyLimit('photo_import')
  // Buying only makes sense with a daily limit; a 503 (no card on the server) hides it.
  const purchases = usePurchaseOverview(isOn('photo_import') && limit !== null)
  const canBuy = (purchases.data?.packs.length ?? 0) > 0
  const pending = pendingRequest(purchases.data)
  const [buying, setBuying] = useState<{ mode: BuyMode; request?: PurchaseRequest } | null>(null)
  usePaidToast(purchases.data)
  const folders = useFolders()
  const input = useRef<HTMLInputElement>(null)
  const [result, setResult] = useState<PhotoImportResult | null>(null)
  const [picked, setPicked] = useState<Set<string>>(new Set())
  const [saved, setSaved] = useState<Set<string>>(new Set()) // full_word values already added here
  const [folderMode, setFolderMode] = useState<'new' | 'existing'>('new')
  const defaultName = t('photo.folderDefault', { date: todayLabel() })
  const [newName, setNewName] = useState(defaultName)
  const [existingId, setExistingId] = useState('')
  const [localError, setLocalError] = useState<string | null>(null)

  const [inTiles, setInTiles] = useState(false) // the photo being read is a big one
  const read = useMutation({
    mutationFn: async (file: File) => photoApi.import(await preparePhoto(file, (size) => setInTiles(isReadInTiles(size)))),
    onSuccess: (r) => {
      setResult(r)
      setSaved(new Set())
      setPicked(new Set(r.words.filter((w) => !w.already_added).map((w) => w.full_word)))
      qc.setQueryData<Me>(['me'], (m) => patchPhotoQuota(m, r))
      void qc.invalidateQueries({ queryKey: ['me'] }) // the quota left
    },
    // A photo rejected on this device never reached the server — nothing to refresh. A server-side
    // rejection (422) was refunded: the refresh keeps the shown quota correct. A used-up limit (free
    // and bought photos both) opens the purchase sheet instead of an error, when buying is on.
    onError: (e) => {
      if (e instanceof PhotoQualityError) return
      const info = apiErrorInfo(e)
      if (info.code === 'daily_limit') {
        qc.setQueryData<Me>(['me'], (m) => patchPhotoQuota(m, { remaining: 0, credits: info.credits }))
        if (canBuy) setBuying({ mode: 'limit' })
      }
      void qc.invalidateQueries({ queryKey: ['me'] })
    },
  })

  const add = useMutation({
    mutationFn: async (words: PhotoWord[]) => {
      const target = await resolveFolder()
      let added = 0, skipped = 0
      for (const w of words) {
        try {
          await searchApi.add({
            word: w.full_word, translation: w.translation, pronunciation: '',
            example_sentence: '', example_translation: '',
            translation_language: i18n.language, folder_id: target.id,
            ...(learning.code === 'de' && w.word_type !== 'phrase' && w.word_type !== 'other' && {
              lemma: w.word, article: w.word_type === 'noun' ? w.article : null, plural: null, part_of_speech: w.word_type,
            }),
          })
          added++
        } catch (e) {
          if (apiErrorInfo(e).status !== 409) throw Object.assign(e as object, { added, skipped }) // 409: already there
          skipped++
        }
        setSaved((s) => new Set(s).add(w.full_word))
      }
      return { added, skipped, folder: target }
    },
    onSuccess: ({ added, skipped, folder }) => {
      toast(t('photo.addedTo', { folder: folder.name, added, skipped }), {
        action: { label: t('photo.openFolder'), onClick: () => navigate(`/words/${encodeURIComponent(folder.id)}`) },
        ms: 7000,
      })
      setResult(null)
    },
    onSettled: () => {
      // 'profile': the word count (and the limit without Telegram, also after a telegram_required).
      for (const k of ['contexts', 'cards', 'collection', 'review-due', 'folders', 'stories', 'stats', 'profile']) {
        void qc.invalidateQueries({ queryKey: [k] })
      }
    },
  })

  /** The folder the words go to — created (once, before the first word) when it is new. */
  async function resolveFolder(): Promise<{ id: string; name: string }> {
    const existing = folders.data ?? []
    if (folderMode === 'existing' && existing.length) {
      const f = existing.find((x) => x.id === (existingId || existing[0].id)) ?? existing[0]
      return { id: f.id, name: f.name }
    }
    const name = newName.trim() || defaultName
    // Re-read the list: the cached one may miss a folder made in another tab.
    const fresh = (await foldersApi.list()).folders
    const same = fresh.find((f) => f.name.trim().toLowerCase() === name.toLowerCase())
    const folder = same ?? await foldersApi.create(name, FOLDER_COLORS[0])
    void qc.invalidateQueries({ queryKey: ['folders'] })
    return { id: folder.id, name: folder.name }
  }

  // A photo chosen on the Home page: read it right away, once.
  useEffect(() => {
    const file = takeHandedOffPhoto()
    if (file && isOn('photo_import') && !disabled) choose(file)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  if (!isOn('photo_import')) return null
  const left = result ? result.remaining : remaining('photo_import')
  const bought = credits('photo_import')
  const exhausted = left === 0 && bought === 0 // with bought photos left the upload stays on
  const offerPacks = exhausted && canBuy && limit !== null // the packs take the upload button's place
  const hasFolders = (folders.data?.length ?? 0) > 0
  const mode = hasFolders ? folderMode : 'new'
  const seg = (on: boolean) =>
    `flex items-center gap-1.5 rounded-xl border px-3 py-1.5 text-sm font-semibold transition ${
      on ? 'border-accent bg-accent text-on-accent' : 'border-line bg-surface-2 text-muted hover:text-fg'
    }`

  function choose(file: File | undefined) {
    if (input.current) input.current.value = '' // the same file can be chosen again
    if (!file) return
    setLocalError(null)
    if (!isPhotoType(file.type)) return setLocalError(t('photo.notImage'))
    read.reset()
    add.reset()
    setInTiles(false)
    read.mutate(file)
  }

  function toggle(w: PhotoWord) {
    setPicked((s) => {
      const n = new Set(s)
      if (!n.delete(w.full_word)) n.add(w.full_word)
      return n
    })
  }

  const chosen = (result?.words ?? []).filter((w) => picked.has(w.full_word) && !saved.has(w.full_word))
  const err = read.error ?? add.error
  let shown: string | null = localError
  // Photos rejected before or after the AI look: the daily limit was not used.
  const rejection = err instanceof PhotoQualityError ? REJECTIONS[err.reason] : REJECTION_CODES[apiErrorInfo(err).code ?? '']
  const limitInSheet = canBuy && apiErrorInfo(err).code === 'daily_limit' // the sheet says it instead
  // A complex photo past today's free ones of its kind: a bought photo would read it.
  const offerBuy = canBuy && !pending && apiErrorInfo(err).code === 'photo_needs_ai'
  // The word limit without Telegram: the connect card instead of an error (the words before it are added).
  const wordLimitHit = isTelegramRequired(add.error)
  if (err && !localError && !limitInSheet && !wordLimitHit) {
    const status = apiErrorInfo(err).status
    shown = rejection ? t(rejection)
      : isFeatureError(err) ? errorMessage(err)
      : isAIUnavailable(err) ? t('errors.aiUnavailable') // it says itself that nothing was charged
      : status === 503 ? t('photo.notConfigured')
      : status === 413 ? t('photo.tooLarge')
      : t('photo.failed', { error: errorMessage(err) })
  }

  return (
    <section className="glass space-y-4 p-5">
      <div>
        <h2 className="flex items-center gap-2 text-lg font-bold text-fg"><Camera size={20} aria-hidden="true" className="text-accent-text" />{t('photo.title')}</h2>
        <p className="mt-1 text-sm text-muted">{t('photo.hint')}</p>
      </div>
      <input ref={input} type="file" accept="image/*" className="hidden" data-testid="photo-input"
        onChange={(e) => choose(e.target.files?.[0])} />
      {offerPacks ? (
        <div className="rounded-[14px] border border-streak/35 bg-streak/10 px-3.5 py-3">
          <p className="text-[15px] font-bold text-streak">{t('buy.title')}</p>
          <p className="text-[13.5px] text-muted">{t('photo.exhaustedHint', { limit })}</p>
        </div>
      ) : (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" className="btn-primary" disabled={read.isPending || add.isPending || exhausted || disabled}
              onClick={() => input.current?.click()}>
              {read.isPending ? t(inTiles ? 'photo.readingTiles' : 'photo.reading') : (
                <><Camera size={18} aria-hidden="true" />{result ? t('photo.another') : t('photo.choose')}</>
              )}
            </button>
            {/* Used up and nothing to sell (payments off). */}
            {limit !== null && exhausted && <span className="text-sm text-faint">{t('photo.noneLeft', { limit })}</span>}
          </div>
          {limit !== null && left !== null && !exhausted && (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted">
              <span data-testid="photo-quota" className="inline-flex items-center gap-2">
                <QuotaDots limit={limit} left={left} />
                <span>
                  {left === 0 ? (
                    <Trans i18nKey="photo.creditsOnly" values={{ n: bought }}
                      components={{ b: <b className="font-bold text-accent-text" /> }} />
                  ) : (
                    <Trans i18nKey={bought > 0 ? 'photo.leftWithCredits' : 'photo.left'} values={{ n: left, limit, credits: bought }}
                      components={{ b: <b className="font-bold text-fg" /> }} />
                  )}
                </span>
              </span>
              {canBuy && !pending && (
                <button type="button" onClick={() => setBuying({ mode: 'voluntary' })}
                  className="ml-auto font-bold text-accent-text hover:underline">
                  {t('photo.buyMore')}
                </button>
              )}
            </div>
          )}
          {left === 0 && bought > 0 && <p className="text-[13px] text-faint">{t('photo.fromCredits')}</p>}
        </div>
      )}
      {/* An unpaid request opens its payment steps; without one, the used-up card sells the packs. */}
      {limit !== null && canBuy && (pending ? (
        <button type="button" onClick={() => setBuying({ mode: 'voluntary' })}
          className="inline-flex items-center gap-1.5 text-sm font-semibold text-accent-text hover:underline">
          <Clock size={14} aria-hidden="true" />{t('buy.pending', { code: pending.code })}
        </button>
      ) : offerPacks && (
        <InlinePacks packs={purchases.data!.packs} onCreated={(request) => setBuying({ mode: 'limit', request })} />
      ))}
      {buying && <BuySheet mode={buying.mode} startRequest={buying.request} limit={limit} onClose={() => setBuying(null)} />}

      {read.isPending && <div className="h-24 animate-pulse rounded-2xl bg-surface-2" />}

      {result?.partial && (
        <p role="status" className="flex items-start gap-2 rounded-[14px] border border-streak/35 bg-streak/10 px-3.5 py-3 text-sm text-fg">
          <CircleAlert size={16} aria-hidden="true" className="mt-0.5 shrink-0 text-streak" />{t('photo.partial')}
        </p>
      )}

      {result && (result.words.length === 0 ? (
        <p className="text-muted">{t('photo.noWords')}</p>
      ) : (
        <div className="space-y-3">
          <p className="text-sm text-muted">{t('photo.found', { n: result.words.length })}</p>
          <ul className="max-h-96 divide-y divide-divider overflow-y-auto rounded-xl border border-line">
            {result.words.map((w) => {
              const done = saved.has(w.full_word)
              const disabled = w.already_added || done || add.isPending
              const { article, rest } = splitArticle(w.full_word, w.article)
              return (
                <li key={w.full_word}>
                  <label className={`flex min-h-12 items-center gap-3 px-3 py-2 ${w.already_added || done ? 'text-faint' : disabled ? 'opacity-60' : 'cursor-pointer hover:bg-surface-2'}`}>
                    <input type="checkbox" disabled={disabled} checked={!w.already_added && !done && picked.has(w.full_word)}
                      onChange={() => toggle(w)} className="h-5 w-5 shrink-0 accent-[var(--accent)]" />
                    <span className={`font-serif text-[17px] font-medium ${w.already_added || done ? '' : 'text-fg'}`} lang={learning.code}>
                      {article && <span className={w.already_added || done ? '' : ARTICLE_COLOR[article]}>{article} </span>}{rest}
                    </span>
                    <span className={`min-w-0 flex-1 truncate ${w.already_added || done ? '' : 'text-muted'}`}>{w.translation}</span>
                    {(w.already_added || done) && <span className="flex shrink-0 items-center gap-1 text-xs text-accent-text"><Check size={14} aria-hidden="true" />{t('photo.have')}</span>}
                  </label>
                </li>
              )
            })}
          </ul>
          <div className="space-y-2">
            {hasFolders && (
              <div role="radiogroup" aria-label={t('folders.label')} className="flex flex-wrap gap-2">
                <button type="button" role="radio" aria-checked={mode === 'new'} className={seg(mode === 'new')}
                  onClick={() => setFolderMode('new')}><FolderIcon size={16} aria-hidden="true" />{t('photo.folderNew')}</button>
                <button type="button" role="radio" aria-checked={mode === 'existing'} className={seg(mode === 'existing')}
                  onClick={() => setFolderMode('existing')}>{t('photo.folderExisting')}</button>
              </div>
            )}
            {mode === 'new' ? (
              <input className="field max-w-sm" maxLength={50} value={newName} aria-label={t('photo.folderName')}
                placeholder={defaultName} onChange={(e) => setNewName(e.target.value)} />
            ) : (
              <FolderSelect withoutNone value={existingId || folders.data?.[0]?.id || ''} onChange={setExistingId} />
            )}
          </div>
          <div className="flex flex-wrap items-center gap-3">
            <button type="button" className="btn-primary" disabled={!chosen.length || add.isPending || disabled}
              onClick={() => add.mutate(chosen)}>
              {add.isPending ? t('photo.adding') : t('photo.add', { count: chosen.length })}
            </button>
          </div>
        </div>
      ))}

      {/* disabled: the page's card above says it already. */}
      {wordLimitHit && !disabled && (
        <TelegramRequiredPrompt announce text={t('words.limitReached', { limit: apiErrorInfo(add.error).limit ?? '' })} />
      )}

      {shown && (
        <div role="alert" className="flex items-start gap-2 rounded-xl border border-danger bg-surface-2 px-4 py-2 text-sm text-danger">
          <CircleAlert size={16} aria-hidden="true" className="mt-0.5 shrink-0" />
          <div>
            <p>{shown}</p>
            {rejection && !localError && <p className="mt-1 text-muted">{t('photo.notCharged')}</p>}
            {offerBuy && !localError && (
              <button type="button" onClick={() => setBuying({ mode: 'voluntary' })}
                className="mt-1 font-bold text-accent-text hover:underline">
                {t('buy.cta')}
              </button>
            )}
          </div>
        </div>
      )}
    </section>
  )
}
