// src/hooks/useEtag.ts — ETag store accessor + conflict dialog state (plan §6 line 94)
import { useState } from 'react';
import { getEtag } from '../api/client';

export function useEtag(resourceUrl: string | null) {
  const [conflict, setConflict] = useState(false);
  const etag = resourceUrl ? getEtag(resourceUrl) : undefined;
  return { etag, conflict, setConflict };
}
