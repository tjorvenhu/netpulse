import { Button, CodeBlock, PageHeader, Section } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getSiteMeta } from '@/lib/api';
import { titled } from '@/lib/metadata';

import styles from './about.module.css';

export const generateMetadata = titled('about.title');

/** protocol.MeasurementType without throughput, which has its own sentence. */
const TYPES = ['ping', 'dns', 'http', 'tcp', 'tls', 'ntp', 'quic', 'traceroute'] as const;
const TYPE_NAMES: Record<(typeof TYPES)[number], string> = {
  ping: 'Ping',
  dns: 'DNS',
  http: 'HTTP',
  tcp: 'TCP',
  tls: 'TLS',
  ntp: 'NTP',
  quic: 'QUIC',
  traceroute: 'Traceroute',
};
const THROUGHPUT_RULES = ['targets', 'consent', 'mobile', 'size', 'published'] as const;
const LIMITS = ['approved', 'noScan', 'private', 'rate', 'target', 'jitter'] as const;
const SCOPES = ['prefix', 'host', 'domain', 'asn'] as const;

/**
 * The page the User-Agent of every HTTP measurement links to: what the agent sends, within
 * which limits, and how an operator stops it. Facts from docs/security/abuse-and-opt-out.md.
 */
export default async function AboutMeasurementsPage() {
  const { t } = await getI18n();
  const meta = await getSiteMeta();
  const brand = meta?.brand.name ?? 'NetPulse';
  // The agent builds the link from the address of its controller (agent/internal/config).
  const controller = meta?.urls.agent?.replace(/\/+$/, '') ?? 'https://<site>';
  const userAgent = `NetPulse-Agent/<version> (+${controller}/about/measurements)`;

  return (
    <div className="np-page np-stack">
      <PageHeader title={t('about.title')} description={t('about.description', { brand })} />
      <div className="site-columns">
        <div className="np-stack">
          <Section title={t('about.whatTitle')}>
            <div className="site-prose">
              <p>{t('about.what1')}</p>
              <p>{t('about.what2')}</p>
              <p>{t('about.what3')}</p>
            </div>
          </Section>
          <Section title={t('about.limitsTitle')}>
            <div className="site-prose">
              <ul>
                {LIMITS.map((key) => (
                  <li key={key}>{t(`about.limits.${key}`)}</li>
                ))}
              </ul>
            </div>
          </Section>
          <Section title={t('about.recognizeTitle')}>
            <div className="np-stack">
              <p className="site-prose">{t('about.recognize1')}</p>
              <CodeBlock code={userAgent} />
              <div className="site-prose">
                <p>{t('about.recognize2')}</p>
                <p>{t('about.recognize3')}</p>
              </div>
            </div>
          </Section>
        </div>
        <div className="np-stack">
          <Section title={t('about.typesTitle')} description={t('about.typesText')}>
            <div className="site-table-scroll">
              <table className="site-table">
                <thead>
                  <tr>
                    <th scope="col">{t('about.typeColumn')}</th>
                    <th scope="col">{t('about.sentColumn')}</th>
                  </tr>
                </thead>
                <tbody>
                  {TYPES.map((type) => (
                    <tr key={type}>
                      <th scope="row" className={styles.type}>
                        {TYPE_NAMES[type]}
                      </th>
                      <td>{t(`about.types.${type}`)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <div className="site-prose">
              <p>{t('about.throughput')}</p>
              <ul>
                {THROUGHPUT_RULES.map((key) => (
                  <li key={key}>{t(`about.throughputRules.${key}`)}</li>
                ))}
              </ul>
            </div>
          </Section>
          <Section title={t('about.optOutTitle')} id="opt-out">
            <div className="np-stack">
              <div className="site-prose">
                <p>{t('about.optOut1')}</p>
                <ul>
                  {SCOPES.map((key) => (
                    <li key={key}>{t(`about.optOutScope.${key}`)}</li>
                  ))}
                </ul>
                <p>{t('about.optOut2')}</p>
                <p>{t('about.optOut3')}</p>
                <p>{t('about.optOut4')}</p>
                <p>{t('about.abuseText')}</p>
              </div>
              <div className="site-actions">
                <Button href="/about/measurements/report?kind=opt_out" variant="primary">
                  {t('about.optOutAction')}
                </Button>
                <Button href="/about/measurements/report?kind=abuse" variant="secondary">
                  {t('about.abuseAction')}
                </Button>
              </div>
            </div>
          </Section>
        </div>
      </div>
    </div>
  );
}
