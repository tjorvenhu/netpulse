import type { Shape } from '../../translator';
import type { charts as en } from '../en/charts';

export const charts: Shape<typeof en> = {
  noData: 'keine Daten',
  noDataRange: 'Keine Daten in diesem Zeitraum',
  legend: 'Legende',
  toggleSeries: '{series} ein- oder ausblenden',
  timeZone: 'Zeitzone',
  utc: 'UTC',
  local: 'Ortszeit',
  incident: 'Störung',
  ongoing: 'andauernd',
  resetZoom: 'Zoom zurücksetzen',
  zoomHint: 'Ziehen, um in einen Zeitraum zu zoomen',
  summary: '{series} Reihen, {points} Punkte, von {from} bis {to}',
  median: 'Median',
  band: 'p5 bis p95',
  count: 'Anzahl',
  value: 'Wert',
};
