'use client';

import { createContext, useContext, type ReactNode } from 'react';

import type { SessionInfo } from '@netpulse/api-client';

const SessionContext = createContext<SessionInfo | null>(null);

/** Set by the console layout. Every page inside the console has a verified session. */
export function SessionProvider({ session, children }: { session: SessionInfo; children: ReactNode }) {
  return <SessionContext.Provider value={session}>{children}</SessionContext.Provider>;
}

/** The session of the signed-in operator. Only inside the console. */
export function useSession(): SessionInfo {
  const session = useContext(SessionContext);
  if (!session) throw new Error('useSession() is used outside the console layout');
  return session;
}

/** True when the role of the operator holds the permission, e.g. "nodes.write". */
export function useCan(permission: string): boolean {
  return useSession().permissions.includes(permission);
}
