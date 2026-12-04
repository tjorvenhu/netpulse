import { notFound } from 'next/navigation';

import { getConfig } from '@/lib/api';
import { titled } from '@/lib/metadata';

import { Reference } from './Reference';

export const generateMetadata = titled('routes.devUi.title');

// The gate below is read when a request arrives, not when the app is built.
export const dynamic = 'force-dynamic';

/**
 * The living reference of the design system: every component of @netpulse/ui in its states,
 * rendered from the code the pages use. Written reference: docs/design/components.md.
 *
 * Exists in development, and in a production build only where NETPULSE_DEV_UI=1 is set.
 */
export default function DevUiPage() {
  const enabled = process.env.NODE_ENV !== 'production' || process.env.NETPULSE_DEV_UI === '1';
  if (!enabled) notFound();

  return <Reference brandName={getConfig().brandName} />;
}
