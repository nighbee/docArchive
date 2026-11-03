// src/hooks/useCursorList.ts — cursor pagination: items + next_cursor (plan §6 line 93)
import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { api, type CursorPage } from '../api/client';

export function useCursorList<T>(
  key: (string | Record<string, unknown>)[],
  path: string,
  baseQuery: Record<string, unknown> = {},
) {
  const [cursor, setCursor] = useState<string | undefined>(undefined);
  const [accum, setAccum] = useState<T[]>([]);
  const query = useQuery({
    queryKey: [...key, baseQuery, cursor ?? 'first'],
    queryFn: async () => {
      const page = await api.get<CursorPage<T> & Record<string, unknown>>(path, {
        params: { query: { ...baseQuery, cursor } },
      });
      return page;
    },
  });
  const items = [...accum, ...((query.data?.items as T[] | undefined) ?? [])];
  function loadMore() {
    if (query.data?.next_cursor) {
      setAccum(items);
      setCursor(query.data.next_cursor);
    }
  }
  function reset() {
    setAccum([]);
    setCursor(undefined);
  }
  return {
    items,
    nextCursor: query.data?.next_cursor ?? null,
    hasMore: !!query.data?.next_cursor,
    loadMore,
    reset,
    extra: query.data,
    ...query,
  };
}
