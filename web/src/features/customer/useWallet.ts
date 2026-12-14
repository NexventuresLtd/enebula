import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { api } from '../../lib/api'
import type { LedgerEntryDto, WalletDto } from './chargingTypes'

export const walletKey = ['wallet'] as const
export const ledgerKey = ['wallet', 'ledger'] as const

export const LEDGER_PAGE = 20

/** GET /wallet: balance (total, held, available), whether a PIN is set and whether it is locked. */
export function useWallet(enabled = true) {
  return useQuery({
    queryKey: walletKey,
    enabled,
    queryFn: ({ signal }) => api.get<WalletDto>('/wallet', { signal }),
  })
}

/** GET /wallet/ledger, newest first, with "load more" (limit/offset; `total` from meta). */
export function useLedger() {
  const query = useInfiniteQuery({
    queryKey: ledgerKey,
    initialPageParam: 0,
    queryFn: async ({ pageParam, signal }) => {
      const page = await api.getPage<LedgerEntryDto[]>(`/wallet/ledger?limit=${LEDGER_PAGE}&offset=${pageParam}`, { signal })
      const items = Array.isArray(page.data) ? page.data : []
      return { items, total: typeof page.meta?.total === 'number' ? page.meta.total : items.length }
    },
    getNextPageParam: (last, all) => {
      const loaded = all.reduce((n, p) => n + p.items.length, 0)
      return last.items.length > 0 && loaded < last.total ? loaded : undefined
    },
  })
  const pages = query.data?.pages ?? []
  const entries = pages.flatMap((p) => p.items)
  return {
    entries,
    total: pages.length > 0 ? pages[pages.length - 1]!.total : 0,
    isPending: query.isPending,
    isError: query.isError,
    error: query.error,
    hasNextPage: query.hasNextPage,
    isFetchingNextPage: query.isFetchingNextPage,
    fetchNextPage: () => void query.fetchNextPage(),
    refetch: () => void query.refetch(),
  }
}
