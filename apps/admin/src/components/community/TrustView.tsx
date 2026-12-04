'use client';

import { useMemo } from 'react';

import type { Concentration, PrefixCluster, Trust } from '@netpulse/api-client';
import { useFormatters, useSharedT } from '@netpulse/i18n/react';
import { AsnLabel, DataTable, EmptyState, Panel, Section, TimeAgo, Value, type DataTableColumn } from '@netpulse/ui';
import { BarList, Histogram } from '@netpulse/ui/charts';

import { useT } from '@/i18n/client';

import styles from './community.module.css';
import { SybilGroups } from './SybilGroups';

export interface TrustViewProps {
  trust: Trust;
  demo?: boolean | undefined;
}

/** Trust levels, the score distribution, the Sybil groups and indicators of GET /trust. Nothing else. */
export function TrustView({ trust, demo }: TrustViewProps) {
  const t = useT();
  const shared = useSharedT();
  const fmt = useFormatters();
  const { thresholds } = trust;
  const minShare = fmt.percent(thresholds.concentration_min_share, 0);
  const shareText = [minShare.value, minShare.unit].join(' ');

  const levels = useMemo(
    () =>
      trust.levels.map((entry) => ({
        id: entry.level,
        label: shared.dynamic(`state.trust.${entry.level}`, undefined, entry.level),
        value: entry.nodes,
      })),
    [trust.levels, shared],
  );
  const bins = useMemo(
    () => trust.score_histogram.map((bucket) => ({ from: bucket.from, to: bucket.to, count: bucket.nodes })),
    [trust.score_histogram],
  );

  const prefixColumns = useMemo<DataTableColumn<PrefixCluster>[]>(
    () => [
      { id: 'prefix', header: t('community.trust.prefix'), accessor: (row) => row.prefix, mono: true, width: 170 },
      { id: 'nodes', header: t('community.trust.nodes'), accessor: (row) => row.nodes, align: 'end', width: 90 },
      { id: 'owners', header: t('community.trust.owners'), accessor: (row) => row.owners, align: 'end', width: 90 },
      { id: 'names', header: t('community.trust.names'), accessor: (row) => row.names.join(', '), mono: true, width: 360 },
    ],
    [t],
  );
  const asnColumns = useMemo<DataTableColumn<Concentration>[]>(
    () => [
      {
        id: 'network',
        header: t('community.trust.network'),
        cell: (row) => <AsnLabel asn={Number(row.key)} name={row.label || null} />,
        width: 260,
      },
      { id: 'nodes', header: t('community.trust.nodes'), accessor: (row) => row.nodes, align: 'end', width: 90 },
      { id: 'share', header: t('community.trust.share'), cell: (row) => <Value value={row.share} unit="ratio" />, align: 'end', width: 100 },
    ],
    [t],
  );
  const ownerColumns = useMemo<DataTableColumn<Concentration>[]>(
    () => [
      { id: 'owner', header: t('community.trust.owner'), accessor: (row) => row.label || row.key, width: 280 },
      { id: 'nodes', header: t('community.trust.nodes'), accessor: (row) => row.nodes, align: 'end', width: 90 },
      { id: 'share', header: t('community.trust.share'), cell: (row) => <Value value={row.share} unit="ratio" />, align: 'end', width: 100 },
    ],
    [t],
  );

  return (
    <div className="np-stack">
      <div className={styles.grid}>
        <Panel title={t('community.trust.levels')} level={2} demo={demo}>
          <p className={styles.note}>{t('community.trust.levelsDescription')}</p>
          <BarList items={levels} unit="count" aria-label={t('community.trust.levelsLabel')} />
        </Panel>
        <Panel
          title={t('community.trust.histogram')}
          demo={demo}
          footer={
            <span className={styles.note}>
              {t('community.trust.newestScore')}:{' '}
              {trust.newest_score_at ? <TimeAgo at={trust.newest_score_at} /> : t('community.trust.noScore')}
            </span>
          }
        >
          <p className={styles.note}>{t('community.trust.histogramDescription')}</p>
          <Histogram bins={bins} unit="count" aria-label={t('community.trust.histogramLabel')} />
        </Panel>
      </div>

      <Section title={t('community.trust.signals')} description={t('community.trust.signalsDescription')}>
        <div className="np-stack">
          <SybilGroups groups={trust.sybil_groups} demo={demo} />
          <Section
            level={3}
            title={t('community.trust.sharedPrefixes')}
            count={trust.shared_prefixes.length}
            description={t('community.trust.sharedPrefixesDescription', { min: thresholds.shared_prefix_min_nodes })}
          >
            {trust.shared_prefixes.length > 0 ? (
              <DataTable
                columns={prefixColumns}
                rows={trust.shared_prefixes}
                getRowId={(row) => row.prefix}
                aria-label={t('community.trust.sharedPrefixesLabel')}
                hideToolbar
                demo={demo}
              />
            ) : (
              <EmptyState compact title={t('community.trust.noSharedPrefixes', { min: thresholds.shared_prefix_min_nodes })} />
            )}
          </Section>
          <div className={styles.grid}>
            <Section
              level={3}
              title={t('community.trust.asnConcentration')}
              count={trust.asn_concentration.length}
              description={t('community.trust.concentrationDescription', {
                nodes: thresholds.concentration_min_nodes,
                share: shareText,
              })}
            >
              {trust.asn_concentration.length > 0 ? (
                <DataTable
                  columns={asnColumns}
                  rows={trust.asn_concentration}
                  getRowId={(row) => row.key}
                  aria-label={t('community.trust.asnLabel')}
                  hideToolbar
                  demo={demo}
                />
              ) : (
                <EmptyState compact title={t('community.trust.noAsnConcentration')} />
              )}
            </Section>
            <Section
              level={3}
              title={t('community.trust.ownerConcentration')}
              count={trust.owner_concentration.length}
              description={t('community.trust.concentrationDescription', {
                nodes: thresholds.concentration_min_nodes,
                share: shareText,
              })}
            >
              {trust.owner_concentration.length > 0 ? (
                <DataTable
                  columns={ownerColumns}
                  rows={trust.owner_concentration}
                  getRowId={(row) => row.key}
                  aria-label={t('community.trust.ownerLabel')}
                  hideToolbar
                  demo={demo}
                />
              ) : (
                <EmptyState compact title={t('community.trust.noOwnerConcentration')} />
              )}
            </Section>
          </div>
        </div>
      </Section>
    </div>
  );
}
