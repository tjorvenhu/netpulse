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
  summary:
    '{series, plural, one {# Reihe} other {# Reihen}}, {points, plural, one {# Punkt} other {# Punkte}}, von {from} bis {to}',
  lastValue: '{series}: letzter Wert {value}',
  seriesNoData: '{series}: keine Daten',
  keyboardHint: 'Die Pfeiltasten links und rechts lesen die Werte ab.',
  unitLimit: 'Nicht gezeichnet. Ein Diagramm zeigt höchstens zwei Einheiten.',
  median: 'Median',
  band: 'p5 bis p95',
  p5: 'p5',
  p95: 'p95',
  lastMedian: 'Letzter Median: {value}',
  count: 'Anzahl',
  value: 'Wert',
  range: '{from} bis {to}',
  binLabel: '{from} bis {to}: {count}',
  cellLabel: '{row}, {column}: {value}',
  more: '{count, plural, one {# weiterer} other {# weitere}}',
};
