import type { Locale } from '../locale';
import type { Shape } from '../translator';
import { charts as deCharts } from './de/charts';
import { common as deCommon } from './de/common';
import { controls as deControls } from './de/controls';
import { state as deState } from './de/state';
import { table as deTable } from './de/table';
import { ui as deUi } from './de/ui';
import { charts as enCharts } from './en/charts';
import { common as enCommon } from './en/common';
import { controls as enControls } from './en/controls';
import { state as enState } from './en/state';
import { table as enTable } from './en/table';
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
};

export type SharedMessages = Shape<typeof en>;

const de: SharedMessages = {
  common: deCommon,
  state: deState,
  ui: deUi,
  controls: deControls,
  table: deTable,
  charts: deCharts,
};

export const sharedMessages: Record<Locale, SharedMessages> = { en, de };
