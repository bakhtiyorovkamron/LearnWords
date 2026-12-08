import { AxiosError, type AxiosResponse } from 'axios'
import { beforeEach, describe, expect, it } from 'vitest'
import i18n from '../i18n'
import { errorMessage, isAIUnavailable, isRateLimited } from './client'

const fail = (status: number, data: unknown) =>
  new AxiosError('x', String(status), undefined, undefined, { status, data, headers: {}, statusText: '', config: {} as never } as AxiosResponse)

beforeEach(async () => { await i18n.changeLanguage('en') })

describe('feature errors', () => {
  it('a daily_limit 429 is not a rate limit and says how much you get tomorrow', () => {
    const err = fail(429, { error: 'daily limit reached', code: 'daily_limit', limit: 4 })
    expect(isRateLimited(err)).toBe(false)
    expect(errorMessage(err)).toBe("Today's limit is used up — tomorrow you get 4 again.")
    expect(errorMessage(err)).not.toMatch(/seconds|Too many/i)
  })

  it('a plain 429 is still a rate limit', () => {
    expect(isRateLimited(fail(429, { error: 'rate limited' }))).toBe(true)
  })

  it('feature_disabled gets its own text', () => {
    expect(errorMessage(fail(403, { error: 'x', code: 'feature_disabled' }))).toBe('This feature is turned off for your account.')
  })
})

describe('ai_unavailable (the AI out of credit or overloaded)', () => {
  const err = fail(503, { error: 'the AI service is temporarily unavailable', code: 'ai_unavailable' })

  it.each([
    ['ru', 'Сервис ИИ временно недоступен — попробуйте через несколько минут. Лимит не списан.'],
    ['en', 'The AI service is temporarily unavailable — try again in a few minutes. Nothing was charged.'],
    ['uz', 'Sun’iy intellekt xizmati vaqtincha ishlamayapti — bir necha daqiqadan keyin urinib ko‘ring. Limit yechilmadi.'],
  ])('%s: its own text, not the server text', async (lang, text) => {
    await i18n.changeLanguage(lang)
    expect(errorMessage(err)).toBe(text)
  })

  it('only that code: a plain 503 is "not configured", not the AI being down', () => {
    expect(isAIUnavailable(err)).toBe(true)
    expect(isAIUnavailable(fail(503, { error: 'example generation is not configured' }))).toBe(false)
  })
})
