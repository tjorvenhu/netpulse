import { ArrowLeft } from 'lucide-react';

import { Link, PageHeader } from '@netpulse/ui';

import { ReportForm } from '@/components/about/ReportForm';
import { reportKind } from '@/components/about/reportKinds';
import { getI18n } from '@/i18n/server';
import { titled } from '@/lib/metadata';

import styles from '@/components/about/report.module.css';

export const generateMetadata = titled('report.title');

/** Opt-out, abuse and data removal reports (POST /api/v1/reports). No account needed. */
export default async function ReportPage({
  searchParams,
}: {
  searchParams: Promise<Record<string, string | string[] | undefined>>;
}) {
  const { t } = await getI18n();
  const { kind } = await searchParams;
  const initial = reportKind(kind);
  return (
    <div className="np-page np-stack">
      <Link href="/about/measurements" variant="quiet" className={styles.back}>
        <ArrowLeft aria-hidden="true" size={14} />
        <span>{t('report.back')}</span>
      </Link>
      <PageHeader title={t('report.title')} description={t('report.description')} />
      <ReportForm initialKind={initial} />
    </div>
  );
}
