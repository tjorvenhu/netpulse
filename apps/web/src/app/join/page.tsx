import { settle } from '@netpulse/api-client';
import { Banner, Button, CodeBlock, DefinitionList, ErrorState, PageHeader, Section } from '@netpulse/ui';

import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('join.title');

/** How to run a node. Everything installation-specific comes from SiteMeta. */
export default async function JoinPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.meta());
  const meta = result.envelope?.data;

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('join.title')}
        description={t('join.description')}
        demo={result.envelope?.meta.demo}
        actions={
          <Button href="/coverage" variant="secondary">
            {t('join.toCoverage')}
          </Button>
        }
      />

      <div className="site-columns">
        <Section title={t('join.whatTitle')}>
          <div className="site-prose">
            <ul>
              <li>{t('join.what1')}</li>
              <li>{t('join.what2')}</li>
              <li>{t('join.what3')}</li>
            </ul>
          </div>
        </Section>

        <Section title={t('join.installTitle')}>
          {!meta ? (
            <ErrorState
              problem={result.problem}
              description={result.problem?.detail ?? t('join.metaMissing')}
              compact
            />
          ) : (
            <div className="np-stack">
              {!meta.features.accounts ? (
                <Banner tone="info">{t('join.accountsOff')}</Banner>
              ) : !meta.features.public_registration ? (
                <Banner tone="info">{t('join.registrationClosed')}</Banner>
              ) : null}
              <CodeBlock
                title={t('join.installScript')}
                language="sh"
                code={`curl -fsSL ${meta.agent.install_script_url} | sh`}
              />
              <div className="site-prose">
                <CodeBlock
                  title={t('join.installDocker')}
                  language="sh"
                  code={`docker pull ${meta.agent.image}:${meta.agent.latest_version ?? 'latest'}`}
                />
                <p>{t('join.dockerHint')}</p>
              </div>
              <DefinitionList
                variant="rows"
                items={[
                  {
                    term: t('join.version'),
                    value: <span className="np-mono">{meta.agent.latest_version ?? t('ui.noData')}</span>,
                  },
                  {
                    term: t('join.channels'),
                    value: <span className="np-mono">{meta.agent.channels.join(', ') || t('ui.noData')}</span>,
                  },
                ]}
              />
              <p className="site-prose">{t('join.installHint')}</p>
              <div className="site-actions">
                {meta.features.accounts ? (
                  <Button href="/account" variant="primary">
                    {t('join.toAccount')}
                  </Button>
                ) : null}
                {meta.urls.docs ? (
                  <Button href={meta.urls.docs} variant="secondary">
                    {t('join.toDocs')}
                  </Button>
                ) : null}
              </div>
            </div>
          )}
        </Section>
      </div>
    </div>
  );
}
