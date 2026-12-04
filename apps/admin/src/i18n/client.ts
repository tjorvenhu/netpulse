'use client';

import { createUseT } from '@netpulse/i18n/react';

import { dictionaries } from './dictionaries';

/** Typed translator for client components: `const t = useT(); t('overview.state.title')`. */
export const useT = createUseT(dictionaries);
