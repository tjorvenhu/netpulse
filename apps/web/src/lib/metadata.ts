import type { Metadata } from 'next';

import type { MessageKey } from '@netpulse/i18n';

import type { Messages } from '@/i18n/dictionaries';
import { getI18n } from '@/i18n/server';

/**
 * Page title from a message key:
 *
 *   export const generateMetadata = titled('networks.title');
 */
export function titled(key: MessageKey<Messages>) {
  return async function generateMetadata(): Promise<Metadata> {
    const { t } = await getI18n();
    return { title: t(key) };
  };
}
