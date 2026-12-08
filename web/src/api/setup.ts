// Whether the hub has an admin password yet, asked before anyone is signed in (GET /api/v1/setup).

import { useQuery } from '@tanstack/react-query';
import { request } from './client.ts';

export interface Setup {
  password_set: boolean;
  /** The hub's data dir, only while no password is set: for the first-run command. */
  data_dir?: string;
}

/** Unauthenticated: the sign-in page asks it before the first attempt. A failure is no answer, not "unset". */
export function useSetup() {
  return useQuery({
    queryKey: ['setup'] as const,
    queryFn: () => request<Setup>('GET', '/setup'),
    retry: false,
  });
}
