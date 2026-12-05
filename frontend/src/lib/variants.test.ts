import { describe, expect, it } from 'vitest'
import { articleChain, firstVariant, spokenForm, variants } from './variants'

describe('variants', () => {
  it.each([
    ['der Samstag / der Sonnabend', ['der Samstag', 'der Sonnabend']],
    ['Samstag/Sonnabend', ['Samstag', 'Sonnabend']],
    ['Hund', ['Hund']],
    ['Samstag /', ['Samstag']],
    // a "/" between articles: one noun of two genders, not two spellings
    ['der/die Bekannte', ['der/die Bekannte']],
    ['der / die Bekannte', ['der/die Bekannte']], // as cards were stored before the fix
    ['der/das Joghurt', ['der/das Joghurt']],
    ['der/die Bekannte / der/die Verwandte', ['der/die Bekannte', 'der/die Verwandte']],
    ['der/die/das', ['der/die/das']],
  ])('%s → %j', (word, want) => {
    expect(variants(word)).toEqual(want)
  })

  it('firstVariant keeps a noun of two genders whole', () => {
    expect(firstVariant('der/die Bekannte')).toBe('der/die Bekannte')
    expect(firstVariant('der Samstag / der Sonnabend')).toBe('der Samstag')
    expect(firstVariant('')).toBe('')
  })
})

describe('articleChain', () => {
  it('splits the articles of a noun of two genders off', () => {
    expect(articleChain('der/die Bekannte')).toEqual({ articles: ['der', 'die'], rest: 'Bekannte' })
    expect(articleChain('Der/Die Bekannte')).toEqual({ articles: ['der', 'die'], rest: 'Bekannte' })
    expect(articleChain('der Bekannte')).toBeNull()
    expect(articleChain('und/oder')).toBeNull()
    expect(articleChain('der/die/das')).toBeNull() // no noun after them
  })
})

describe('spokenForm', () => {
  it.each([
    ['der/die Bekannte', 'der Bekannte'],
    ['der / die Bekannte', 'der Bekannte'],
    ['der Samstag / der Sonnabend', 'der Samstag'],
    ['das Haus', 'das Haus'],
    ['/', ''],
    ['  ', ''],
  ])('%s is read as %j', (word, want) => {
    expect(spokenForm(word)).toBe(want)
  })
})
