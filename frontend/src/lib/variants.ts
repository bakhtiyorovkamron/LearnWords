// A card's word may list several spellings ("der Samstag / der Sonnabend"); a noun of two genders
// keeps its articles together ("der/die Bekannte").

const LONE_ARTICLE = /^(der|die|das)$/i
/** German articles joined by "/" at the start of a word, and the space after them. */
const ARTICLE_CHAIN = /^((?:der|die|das)(?:\/(?:der|die|das))+)\s+/i

/**
 * The spellings a card's word lists: "der Samstag / der Sonnabend" → ["der Samstag", "der Sonnabend"].
 * A "/" between articles is no split: "der/die Bekannte" (also written "der / die Bekannte") is one
 * noun that takes either article.
 */
export function variants(word: string): string[] {
  const out: string[] = []
  let articles = '' // lone articles so far, waiting for their noun
  for (const raw of word.split('/')) {
    const part = raw.trim()
    if (!part) continue
    if (LONE_ARTICLE.test(part)) {
      articles = articles ? `${articles}/${part}` : part
      continue
    }
    out.push(articles ? `${articles}/${part}` : part)
    articles = ''
  }
  if (articles) out.push(articles) // "der/die/das": articles with no noun after them
  return out
}

export function firstVariant(word: string): string {
  return variants(word)[0] ?? word
}

/** The articles a noun of two genders starts with and the rest: "der/die Bekannte" → [der, die] and "Bekannte"; null for any other word. */
export function articleChain(word: string): { articles: string[]; rest: string } | null {
  const text = word.trim()
  const m = ARTICLE_CHAIN.exec(text)
  if (!m) return null
  return { articles: m[1].toLowerCase().split('/'), rest: text.slice(m[0].length) }
}

/** What is read aloud of a word: its first spelling; a noun of two genders with its first article ("der/die Bekannte" → "der Bekannte"). */
export function spokenForm(word: string): string {
  const first = (variants(word)[0] ?? '').trim()
  const chain = articleChain(first)
  return chain ? `${chain.articles[0]} ${chain.rest}` : first
}
