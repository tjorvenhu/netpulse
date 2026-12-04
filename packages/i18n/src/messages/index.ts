import type { Locale } from '../locale';
import type { Shape } from '../translator';
import { charts as deCharts } from './de/charts';
import { common as deCommon } from './de/common';
import { contrib as deContrib } from './de/contrib';
import { controls as deControls } from './de/controls';
import { globe as deGlobe } from './de/globe';
import { state as deState } from './de/state';
import { table as deTable } from './de/table';
import { texts as deTexts } from './de/texts';
import { ui as deUi } from './de/ui';
import { charts as enCharts } from './en/charts';
import { common as enCommon } from './en/common';
import { contrib as enContrib } from './en/contrib';
import { controls as enControls } from './en/controls';
import { globe as enGlobe } from './en/globe';
import { state as enState } from './en/state';
import { table as enTable } from './en/table';
import { texts as enTexts } from './en/texts';
import { ui as enUi } from './en/ui';

/**
 * Shared namespaces. Both apps spread these into their own dictionaries, and the components of
 * @netpulse/ui read them directly.
 */
const en = {
  common: enCommon,
  state: enState,
  ui: enUi,
  controls: enControls,
  table: enTable,
  charts: enCharts,
  contrib: enContrib,
  globe: enGlobe,
  texts: enTexts,
};

export type SharedMessages = Shape<typeof en>;

const de: SharedMessages = {
  common: deCommon,
  state: deState,
  ui: deUi,
  controls: deControls,
  table: deTable,
  charts: deCharts,
  contrib: deContrib,
  globe: deGlobe,
  texts: deTexts,
};

export const sharedMessages: Record<Locale, SharedMessages> = { en, de };
