import { useRef, useState, type FormEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Plus, WandSparkles } from 'lucide-react'
import { useTranslation } from 'react-i18next'
import { contextsApi, wordsApi, type WordCheck, type WordGrammar } from '../api/endpoints'
import { apiErrorInfo, errorMessage, isAIUnavailable, isRateLimited, isTelegramRequired, rateLimitMessage } from '../api/client'
import { FolderSelect } from '../components/Folders'
import { WordCheckHint } from '../components/WordCheckHint'
import { collapseSpaces, grammarOf, suggestionOf, useWordCheck } from '../lib/wordCheck'
import { useLearningLang } from '../lib/learningLang'
import { PhotoImport } from '../components/PhotoImport'
import { toast } from '../components/Toaster'
import { TelegramRequiredPrompt, WordLimitNotice, useWordLimit } from '../components/WordLimitNotice'

const MAX_LEN = 100 // a word or a short phrase; longer text goes through the photo import

export function NewContextPage() {
  const { t } = useTranslation()
  const learning = useLearningLang()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const [text, setText] = useState('')
  const [meaning, setMeaning] = useState('')
  const [pronunciation, setPronunciation] = useState('')
  const [exampleSentence, setExampleSentence] = useState('')
  const [exampleGapAnswer, setExampleGapAnswer] = useState('') // what ___ stands for in a generated sentence
  const [exampleTranslation, setExampleTranslation] = useState('')
  const [localError, setLocalError] = useState<string | null>(null)
  const textRef = useRef<HTMLTextAreaElement>(null)
  const [folderId, setFolderId] = useState('') // optional; '' = no folder
  // Word check (German only): texts the user chose to keep despite a suggestion.
  const check = useWordCheck(text, learning.code === 'de')
  const [kept, setKept] = useState<Set<string>>(() => new Set())
  const [needDecision, setNeedDecision] = useState(false)
  const [checkingOnSave, setCheckingOnSave] = useState(false)
  const isKept = kept.has(collapseSpaces(text))
  // Without Telegram at the word limit: the form and the photo import are off until it is linked
  // (the profile then answers without a limit and they work again, no reload).
  const words = useWordLimit()
  const locked = words.reached

  // AI example generation works for any word or short phrase ("der Tisch", "sich freuen"): it needs
  // the text and its translation.
  const canGenerate = text.trim() !== '' && meaning.trim() !== ''
  const generate = useMutation({
    mutationFn: () => wordsApi.generateExample(text.trim(), meaning.trim()),
    onSuccess: (r) => {
      // Fill the fields; the user can still edit them before saving.
      setExampleSentence(r.example_sentence)
      setExampleGapAnswer(r.example_gap_answer ?? '')
      setExampleTranslation(r.example_translation)
    },
  })

  const mutation = useMutation({
    mutationFn: (grammar: WordGrammar | null) =>
      contextsApi.create({
        text: text.trim(), meaning: meaning.trim(), pronunciation: pronunciation.trim(), language: learning.code,
        exampleSentence: exampleSentence.trim(), exampleTranslation: exampleTranslation.trim(), exampleGapAnswer,
        folderId: folderId || undefined, grammar,
      }),
    onSuccess: (res) => {
      qc.invalidateQueries({ queryKey: ['contexts'] })
      qc.invalidateQueries({ queryKey: ['cards'] })
      qc.invalidateQueries({ queryKey: ['stories'] })
      qc.invalidateQueries({ queryKey: ['folders'] })
      qc.invalidateQueries({ queryKey: ['collection'] })
      qc.invalidateQueries({ queryKey: ['profile'] }) // the word count (and the limit notice)
      // Stay on the page for the next word: clear everything but the chosen folder.
      const added = folderId
      setText(''); setMeaning(''); setPronunciation(''); setExampleSentence(''); setExampleGapAnswer(''); setExampleTranslation('')
      setNeedDecision(false)
      textRef.current?.focus()
      toast(t('newContext.added', { word: res.cards[0]?.word ?? res.context.source_text }), {
        action: { label: t('newContext.open'), onClick: () => navigate('/cards?tab=all' + (added ? '&folder=' + added : '')) },
        ms: 6000,
      })
    },
    // The server knows better than the cached count (another tab, another device): re-read it.
    onError: (e) => { if (isTelegramRequired(e)) void qc.invalidateQueries({ queryKey: ['profile'] }) },
  })

  // "Use this": the user explicitly takes the suggestion (article + base form). The new text is
  // marked as checked, so it isn't sent to the check again.
  function useSuggestion(r: WordCheck) {
    const word = suggestionOf(r)
    check.seed(word, { ...r, status: 'ok', input: word, reason: '' })
    setText(word)
    if (!meaning.trim() && r.translation) setMeaning(r.translation)
    setNeedDecision(false)
  }

  function keepAsIs() {
    setKept((k) => new Set(k).add(collapseSpaces(text)))
    setNeedDecision(false)
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (locked) return
    setLocalError(null)
    if (!text.trim()) return setLocalError(t('newContext.errTextRequired', learning.vars))
    if (!meaning.trim()) return setLocalError(t('newContext.errTranslationRequired'))
    // Pronunciation is optional.
    // Word check: an open correction must be decided first ("Use this" / "Keep as is");
    // "unknown" is only a warning; a failed check never blocks saving.
    setCheckingOnSave(true)
    const r = await check.ensure().finally(() => setCheckingOnSave(false))
    if (r?.status === 'corrected' && !isKept) return setNeedDecision(true)
    mutation.mutate(r?.status === 'ok' ? grammarOf(r) : null)
  }

  const limitHit = isTelegramRequired(mutation.error)
  const error = localError ?? (mutation.error && !limitHit ? errorMessage(mutation.error) : null)
  const labelCls = 'mb-2 block text-xs font-semibold uppercase tracking-wider text-faint'

  return (
    <div className="mx-auto max-w-xl space-y-6">
      <div>
        <h1 className="text-[26px] font-bold tracking-[-0.02em] text-fg">{t('newContext.title')}</h1>
        <p className="mt-1 text-[15px] text-muted">{t('newContext.subtitle')}</p>
      </div>

      <WordLimitNotice />

      <PhotoImport disabled={locked} />

      <form onSubmit={submit} className="glass space-y-5 p-5 md:p-6">
        <fieldset disabled={locked} data-testid="new-word-fields" className="min-w-0 space-y-5 disabled:opacity-60">
          <div className="relative">
            <textarea
              value={text}
              onChange={(e) => {
                setText(e.target.value.slice(0, MAX_LEN))
                setNeedDecision(false)
              }}
              ref={textRef}
              rows={3}
              autoFocus
              placeholder={learning.phrasePlaceholder}
              lang={learning.code}
              autoCapitalize="off"
              autoCorrect="off"
              spellCheck={false}
              className="field resize-none font-serif text-[19px] leading-relaxed"
            />
            <span className="absolute bottom-3 right-4 text-xs text-faint">
              {text.length}/{MAX_LEN}
            </span>
          </div>
          {text.length >= MAX_LEN && <p className="text-sm text-streak">{t('newContext.tooLong', { max: MAX_LEN })}</p>}
          {check.active && (
            <WordCheckHint state={check.state} kept={isKept} highlight={needDecision}
              onUse={useSuggestion} onKeep={keepAsIs} />
          )}

          <div>
            <label className={labelCls}>{t('newContext.translation')}</label>
            <input
              value={meaning}
              required
              onChange={(e) => setMeaning(e.target.value.slice(0, 500))}
              placeholder={t('newContext.translationPlaceholder')}
              className="field"
            />
          </div>

          <div>
            <label className={labelCls}>{t('newContext.pronunciation')}</label>
            <input
              value={pronunciation}
              onChange={(e) => setPronunciation(e.target.value.slice(0, 200))}
              placeholder={learning.pronunciationPlaceholder}
              className="field"
            />
          </div>

          <div>
            <label className={labelCls}>{t('folders.fieldLabel')}</label>
            <FolderSelect value={folderId} onChange={setFolderId} className="w-full" />
          </div>

          <div className="space-y-3">
            {/* Phones: label above, button full width (a long translation of the label must not push it out). */}
            <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between sm:gap-3">
              <label className="text-xs font-semibold uppercase tracking-wider text-faint">{t('newContext.example')}</label>
              <button type="button" onClick={() => generate.mutate()}
                disabled={generate.isPending || !canGenerate}
                className="btn-ghost w-full justify-center text-center sm:w-auto sm:shrink-0 disabled:opacity-50">
                {generate.isPending ? (
                  <>
                    <span className="mr-2 inline-block h-4 w-4 animate-spin rounded-full border-2 border-accent border-t-transparent" />
                    {t('newContext.generating')}
                  </>
                ) : (
                  <><WandSparkles size={16} aria-hidden="true" />{t('newContext.generate')}</>
                )}
              </button>
            </div>
            {/* Visible, not a tooltip: phones have no hover. */}
            {!canGenerate && <p className="text-xs text-muted">{t('newContext.hintNeedTranslation')}</p>}
            <input
              value={exampleSentence}
              onChange={(e) => { setExampleSentence(e.target.value.slice(0, 500)); setExampleGapAnswer('') }}
              placeholder={learning.gapPlaceholder}
              className="field"
            />
            <input
              value={exampleTranslation}
              onChange={(e) => setExampleTranslation(e.target.value.slice(0, 500))}
              placeholder={t('newContext.exampleTranslationPlaceholder')}
              className="field"
            />
            {generate.error && (
              <p className="text-sm text-danger">
                {isRateLimited(generate.error)
                  ? rateLimitMessage(generate.error)
                  : isAIUnavailable(generate.error)
                  ? t('errors.aiUnavailable')
                  : (generate.error as { response?: { status?: number } }).response?.status === 503
                    ? t('newContext.generateNotConfigured')
                    : t('newContext.generateFailed')}
              </p>
            )}
            {!exampleSentence && (
              <p className="text-xs text-faint">{t('newContext.autoExampleHint')}</p>
            )}
          </div>

          {error && (
            <p className="rounded-xl border border-danger bg-surface-2 px-4 py-2 text-sm text-danger">{error}</p>
          )}

          <button type="submit" disabled={mutation.isPending || checkingOnSave} className="btn-primary h-12 w-full text-base">
            {mutation.isPending || checkingOnSave ? (
              <>
                <span className="h-5 w-5 animate-spin rounded-full border-2 border-on-accent border-t-transparent" />
                {checkingOnSave ? t('check.checking') : t('newContext.analyzing')}
              </>
            ) : (
              <><Plus size={20} aria-hidden="true" />{t('newContext.submit')}</>
            )}
          </button>
        </fieldset>
        {/* Refused for the limit while the cached profile did not know yet; once it does, the card above says it. */}
        {limitHit && !locked && (
          <TelegramRequiredPrompt announce text={t('words.limitReached', { limit: apiErrorInfo(mutation.error).limit ?? words.limit ?? '' })} />
        )}
      </form>
    </div>
  )
}
