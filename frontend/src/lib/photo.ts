// Photos are checked in the browser before anything is sent: a photo that cannot work is
// rejected here, with no request — so it never costs the daily quota.

// Phone photos are often bigger than the server accepts (5 MB) and bigger than it uses: such a
// photo is shrunk first. The server reads a big photo (a spread) in tiles of at most 1568 px each,
// so up to 3200 px on the long side keeps small print legible; more only makes the upload slower.
export const MAX_PHOTO_BYTES = 5 * 1024 * 1024
const SHRINK_ABOVE = 4 * 1024 * 1024
export const MAX_SIDE = 3200
const JPEG_QUALITY = 0.85

// Quality thresholds — deliberately conservative: a slightly soft but readable page must pass.
// Size of the original image. A crop of one or two lines (780×150) is fine; a whole page photographed
// is big anyway, so only the long side and a bare minimum of the short one are checked.
export const MIN_LONG_SIDE_PX = 400     // longer side: below it, there is too little of anything
export const MIN_SHORT_SIDE_PX = 60     // shorter side: one line of text needs ~20 px of letter height, 60 leaves room
// Too dark = no bright detail at all AND no contrast. Not the mean, and not p95: in a dark-theme
// screenshot the light text is under 5% of the pixels, so the mean and even p95 stay dark
// (measured: p5 25, p95 37, p99 189 — perfectly readable). p99 still sees the text, while a dark
// photo of paper in a dark room stays dark up to p99. Both are 0-255, on the grayscale copy.
export const MIN_BRIGHT_P99 = 90        // 99th percentile: below it, nothing in the image is bright
export const MIN_CONTRAST = 25          // p99 - p5: below it, the image has no contrast
export const MIN_LAPLACIAN_VARIANCE = 15 // sharpness of the grayscale copy
export const ANALYSIS_WIDTH = 256       // preferred width of the grayscale copy
export const ANALYSIS_MIN_SHORT = 64    // the copy's shorter side is at least this (thin strips stay readable)
export const ANALYSIS_MAX_LONG = 1024   // ... but its longer side is never above this
export const BLUR_MIN_SHORT = 100       // a copy shorter than this is a text strip: the blur check is skipped

const TYPES = ['image/jpeg', 'image/png', 'image/webp', 'image/gif']
export const isPhotoType = (type: string) => TYPES.includes(type)

export type PhotoQuality = 'ok' | 'too_small' | 'too_dark' | 'blurry'

/** A photo rejected on this device. `reason` picks the message; nothing was sent. */
export class PhotoQualityError extends Error {
  constructor(public reason: Exclude<PhotoQuality, 'ok'>) {
    super(`photo rejected: ${reason}`)
  }
}

/** Whether an original of this size is too small to be useful. */
const isTooSmall = (width: number, height: number) =>
  Math.max(width, height) < MIN_LONG_SIDE_PX || Math.min(width, height) < MIN_SHORT_SIDE_PX

/**
 * Size of the grayscale copy: ANALYSIS_WIDTH wide, but with the shorter side at least
 * ANALYSIS_MIN_SHORT (a 780×150 strip would be mush at 256×49), the longer side at most
 * ANALYSIS_MAX_LONG, and never larger than the original.
 */
export function analysisSize(width: number, height: number): { w: number; h: number } {
  let scale = ANALYSIS_WIDTH / width
  if (Math.min(width, height) * scale < ANALYSIS_MIN_SHORT) scale = ANALYSIS_MIN_SHORT / Math.min(width, height)
  scale = Math.min(scale, ANALYSIS_MAX_LONG / Math.max(width, height), 1)
  return { w: Math.max(1, Math.round(width * scale)), h: Math.max(1, Math.round(height * scale)) }
}

/** Luminance (0-255) of each pixel of an RGBA buffer. */
function grayscale(rgba: ArrayLike<number>, count: number): Float32Array {
  const g = new Float32Array(count)
  for (let i = 0; i < count; i++) {
    g[i] = 0.299 * rgba[i * 4] + 0.587 * rgba[i * 4 + 1] + 0.114 * rgba[i * 4 + 2]
  }
  return g
}

/** The 1st, 5th, 95th and 99th percentiles (0-255) of a grayscale copy, from a 256-bin histogram. */
export function percentiles(gray: Float32Array): { p1: number; p5: number; p95: number; p99: number } {
  const bins = new Uint32Array(256)
  for (const v of gray) bins[Math.round(v)]++
  const at = (q: number) => {
    const target = q * gray.length
    let seen = 0
    for (let i = 0; i < 256; i++) {
      seen += bins[i]
      if (seen >= target) return i
    }
    return 255
  }
  return { p1: at(0.01), p5: at(0.05), p95: at(0.95), p99: at(0.99) }
}

/** Variance of the Laplacian (4-neighbour kernel) over the interior: low = blurry/flat. */
function laplacianVariance(gray: Float32Array, w: number, h: number): number {
  if (w < 3 || h < 3) return 0
  let sum = 0, sumSq = 0, n = 0
  for (let y = 1; y < h - 1; y++) {
    for (let x = 1; x < w - 1; x++) {
      const i = y * w + x
      const v = gray[i - 1] + gray[i + 1] + gray[i - w] + gray[i + w] - 4 * gray[i]
      sum += v
      sumSq += v * v
      n++
    }
  }
  const mean = sum / n
  return sumSq / n - mean * mean
}

/**
 * The verdict for a photo: `width`×`height` is the ORIGINAL image, `rgba` a downscaled copy
 * (`thumbW`×`thumbH`, RGBA bytes) of it. Pure — the canvas work is in checkPhotoQuality.
 */
export function assessPixels(width: number, height: number, rgba: ArrayLike<number>, thumbW: number, thumbH: number): PhotoQuality {
  if (isTooSmall(width, height)) return 'too_small'
  const gray = grayscale(rgba, thumbW * thumbH)
  const { p5, p99 } = percentiles(gray)
  if (p99 < MIN_BRIGHT_P99 && p99 - p5 < MIN_CONTRAST) return 'too_dark' // light text on dark has a bright p99: ok
  if (Math.min(thumbW, thumbH) < BLUR_MIN_SHORT) return 'ok' // a text strip: sharp by nature, the server/AI judges the rest
  if (laplacianVariance(gray, thumbW, thumbH) < MIN_LAPLACIAN_VARIANCE) return 'blurry'
  return 'ok'
}

/** Draws a downscaled copy (see analysisSize) of the decoded image and judges it. 'ok' when the canvas is unavailable. */
export function checkPhotoQuality(bitmap: { width: number; height: number } & CanvasImageSource): PhotoQuality {
  const { w, h } = analysisSize(bitmap.width, bitmap.height)
  const canvas = document.createElement('canvas')
  canvas.width = w
  canvas.height = h
  const ctx = canvas.getContext('2d', { willReadFrequently: true })
  if (!ctx) return isTooSmall(bitmap.width, bitmap.height) ? 'too_small' : 'ok'
  ctx.drawImage(bitmap, 0, 0, w, h)
  return assessPixels(bitmap.width, bitmap.height, ctx.getImageData(0, 0, w, h).data, w, h)
}

export interface PhotoSize { width: number; height: number }

/** Whether the server will likely read the photo in parts: a spread, a landscape or a large page. */
export const isReadInTiles = ({ width, height }: PhotoSize) => width / height >= 1.25 || Math.max(width, height) > 2000

/**
 * The file ready to upload: checked (throws PhotoQualityError for a photo that cannot work) and,
 * when too big (over SHRINK_ABOVE bytes, or over MAX_SIDE on the long side), a JPEG scaled down to
 * MAX_SIDE. If the browser cannot decode the file the checks are skipped and the file goes as it
 * is — the server and the AI still judge it. onSize is told the size of what goes out (when known).
 */
export async function preparePhoto(file: Blob, onSize?: (size: PhotoSize) => void): Promise<Blob> {
  let bitmap: ImageBitmap
  try {
    bitmap = await createImageBitmap(file)
  } catch {
    return file
  }
  try {
    const quality = checkPhotoQuality(bitmap)
    if (quality !== 'ok') throw new PhotoQualityError(quality)
    const longSide = Math.max(bitmap.width, bitmap.height)
    const scale = Math.min(1, MAX_SIDE / longSide)
    onSize?.({ width: Math.round(bitmap.width * scale), height: Math.round(bitmap.height * scale) })
    if (file.size <= SHRINK_ABOVE && longSide <= MAX_SIDE) return file
    const canvas = document.createElement('canvas')
    canvas.width = Math.round(bitmap.width * scale)
    canvas.height = Math.round(bitmap.height * scale)
    const ctx = canvas.getContext('2d')
    if (!ctx) return file
    ctx.drawImage(bitmap, 0, 0, canvas.width, canvas.height)
    const blob = await new Promise<Blob | null>((ok) => canvas.toBlob(ok, 'image/jpeg', JPEG_QUALITY))
    return blob && blob.size < file.size ? blob : file
  } finally {
    bitmap.close?.()
  }
}
