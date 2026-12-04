import { sharedMessages, type Locale, type Shape } from '@netpulse/i18n';

import { de } from '../messages/de';
import { en } from '../messages/en';

/**
 * All messages of the operations center: the shared namespaces (common, state, ui, controls,
 * table, charts) plus the namespaces of this app. German has to match the shape of English,
 * otherwise this file does not compile.
 */
const english = { ...sharedMessages.en, ...en };

export type Messages = Shape<typeof english>;

const german: Messages = { ...sharedMessages.de, ...de };

export const dictionaries: Record<Locale, Messages> = { en: english, de: german };
