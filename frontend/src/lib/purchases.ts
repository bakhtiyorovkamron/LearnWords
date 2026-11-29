import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { purchasesApi, type PurchaseOverview, type PurchaseRequest } from '../api/endpoints'
import { apiErrorInfo, errorMessage } from '../api/client'
import i18n from '../i18n'

export const PURCHASES_KEY = ['purchases'] as const

/** How often an unpaid request is re-checked, so the photos show up once the admin approves it. */
export const PENDING_POLL_MS = 30_000

/**
 * The "buy photos" data: packs, where to pay, the user's requests. While a request waits for payment
 * it is re-read every 30 s, only while the tab is visible. A 503 means buying is off on this server:
 * it is not retried, and callers hide the buy links.
 */
export function usePurchaseOverview(enabled = true) {
  return useQuery({
    queryKey: PURCHASES_KEY,
    queryFn: purchasesApi.overview,
    enabled,
    staleTime: 60_000,
    retry: (failures, err) => apiErrorInfo(err).status !== 503 && failures < 2,
    refetchInterval: (q) => (pendingRequest(q.state.data) ? PENDING_POLL_MS : false),
    refetchIntervalInBackground: false,
  })
}

/** Creates a request for a pack and puts it first in the cached overview. */
export function useCreatePurchase() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (packId: string) => purchasesApi.create(packId),
    onSuccess: (r) => {
      qc.setQueryData<PurchaseOverview>(PURCHASES_KEY, (o) =>
        (o ? { ...o, requests: [r, ...o.requests.filter((x) => x.id !== r.id)] } : o))
    },
    // 3 unpaid requests already (maybe made on another device): re-read them.
    onError: (e) => { if (apiErrorInfo(e).code === 'too_many_pending') void qc.invalidateQueries({ queryKey: PURCHASES_KEY }) },
  })
}

/** What to tell the user when a purchase call failed. */
export function purchaseErrorText(err: unknown): string {
  if (isPaymentsUnavailable(err)) return i18n.t('buy.unavailable')
  if (apiErrorInfo(err).code === 'too_many_pending') return i18n.t('buy.tooMany')
  return errorMessage(err)
}

/** The request that waits for payment (the newest, if there are several). */
export function pendingRequest(o: PurchaseOverview | undefined): PurchaseRequest | null {
  return o?.requests.find((r) => r.status === 'pending') ?? null
}

/** Buying is switched off on the server (no card configured). */
export function isPaymentsUnavailable(err: unknown): boolean {
  const { status, code } = apiErrorInfo(err)
  return code === 'payments_unavailable' || status === 503
}
