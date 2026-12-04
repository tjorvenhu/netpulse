import { settle } from '@netpulse/api-client';
import type { MessageKey } from '@netpulse/i18n';
import {
  Banner,
  Button,
  CodeBlock,
  DefinitionList,
  ErrorState,
  Link,
  PageHeader,
  Section,
} from '@netpulse/ui';

import { InstallGenerator } from '@/components/join/InstallGenerator';
import { SCRIPT_FILE, shellQuote } from '@/components/join/installCommand';
import type { Messages } from '@/i18n/dictionaries';
import { getI18n } from '@/i18n/server';
import { getApi } from '@/lib/api';
import { titled } from '@/lib/metadata';

export const generateMetadata = titled('join.title');

const CLAIM_COMMANDS = [
  `journalctl -u netpulse-agent | grep '"msg":"enrolled"'`,
  `docker logs netpulse-agent 2>&1 | grep '"msg":"enrolled"'`,
].join('\n');

function dockerCommand(agentUrl: string, image: string, version: string | null): string {
  return [
    'docker run -d --name netpulse-agent \\',
    '  --restart unless-stopped \\',
    '  --read-only \\',
    '  --cap-drop ALL --cap-add NET_RAW \\',
    '  --security-opt no-new-privileges \\',
    '  --memory 256m --cpus 0.5 --pids-limit 256 \\',
    '  -v netpulse-agent:/var/lib/netpulse \\',
    `  -e NETPULSE_CONTROLLER=${shellQuote(agentUrl)} \\`,
    '  -e NETPULSE_PROFILE=balanced \\',
    `  ${image}:${version ?? 'latest'}`,
  ].join('\n');
}

/** How to run a node: what it does, the install command, claiming, removal. From SiteMeta. */
export default async function JoinPage() {
  const { t } = await getI18n();
  const api = await getApi();
  const result = await settle(api.public.meta());
  const meta = result.envelope?.data;

  const list = (keys: MessageKey<Messages>[]) => (
    <div className="site-prose">
      <ul>
        {keys.map((key) => (
          <li key={key}>{t(key)}</li>
        ))}
      </ul>
    </div>
  );

  return (
    <div className="np-page np-stack">
      <PageHeader
        title={t('join.title')}
        description={t('join.description')}
        demo={result.envelope?.meta.demo}
        actions={
          <>
            <Button href="/coverage" variant="secondary">
              {t('join.toCoverage')}
            </Button>
            {meta?.features.accounts ? (
              <Button href="/account" variant="secondary">
                {t('join.toAccount')}
              </Button>
            ) : null}
          </>
        }
      />

      {meta && !meta.features.accounts ? (
        <Banner tone="info">{t('join.accountsOff')}</Banner>
      ) : null}
      {meta && meta.features.accounts && !meta.features.public_registration ? (
        <Banner tone="info">{t('join.registrationClosed')}</Banner>
      ) : null}

      <div className="site-columns">
        <Section title={t('join.what.title')}>
          {list(['join.what.item1', 'join.what.item2', 'join.what.item3', 'join.what.item4'])}
        </Section>
        <Section title={t('join.privacy.title')}>
          <div className="np-stack">
            {list([
              'join.privacy.item1',
              'join.privacy.item2',
              'join.privacy.item3',
              'join.privacy.item4',
              'join.privacy.item5',
            ])}
            <Link href="/privacy">{t('join.privacy.more')}</Link>
          </div>
        </Section>
      </div>

      <Section title={t('join.generator.title')} description={t('join.generator.description')}>
        {meta ? (
          <InstallGenerator
            scriptUrl={meta.agent.install_script_url}
            powershellUrl={meta.agent.install_ps1_url || undefined}
            channels={meta.agent.channels}
          />
        ) : (
          <ErrorState
            problem={result.problem}
            description={result.problem?.detail ?? t('join.metaMissing')}
            compact
          />
        )}
      </Section>

      <div className="site-columns">
        <Section title={t('join.requirements.title')}>
          {list([
            'join.requirements.os',
            'join.requirements.arch',
            'join.requirements.tools',
            'join.requirements.root',
            'join.requirements.clock',
            'join.requirements.other',
          ])}
        </Section>
        <Section title={t('join.script.title')}>
          {list([
            'join.script.item1',
            'join.script.item2',
            'join.script.item3',
            'join.script.item4',
            'join.script.item5',
          ])}
        </Section>
      </div>

      <div className="site-columns">
        <Section title={t('join.claim.title')}>
          <div className="np-stack">
            <p className="site-prose">{t('join.claim.text')}</p>
            <CodeBlock title={t('join.claim.command')} code={CLAIM_COMMANDS} language="sh" wrap />
            {meta?.features.accounts ? (
              <div className="site-actions">
                <Button href="/claim" variant="secondary">
                  {t('join.claim.link')}
                </Button>
              </div>
            ) : null}
          </div>
        </Section>
        <Section title={t('join.uninstall.title')}>
          <div className="np-stack">
            <p className="site-prose">{t('join.uninstall.pause')}</p>
            <p className="site-prose">{t('join.uninstall.remove')}</p>
            <CodeBlock code={`sudo sh ${SCRIPT_FILE} --uninstall`} language="sh" />
            <p className="site-prose">{t('join.uninstall.purge')}</p>
            <CodeBlock code={`sudo sh ${SCRIPT_FILE} --uninstall --purge`} language="sh" />
            <p className="site-prose">{t('join.uninstall.retire')}</p>
          </div>
        </Section>
      </div>

      {meta ? (
        <div className="site-columns">
          <Section title={t('join.docker.title')}>
            <div className="np-stack">
              <p className="site-prose">{t('join.docker.text')}</p>
              <CodeBlock
                code={dockerCommand(meta.urls.agent, meta.agent.image, meta.agent.latest_version)}
                language="sh"
              />
              <p className="site-prose">{t('join.docker.noPrivileged')}</p>
            </div>
          </Section>
          <Section title={t('join.facts.title')}>
            <div className="np-stack">
              <DefinitionList
                variant="rows"
                items={[
                  {
                    term: t('join.facts.version'),
                    value: (
                      <span className="np-mono">
                        {meta.agent.latest_version ?? t('join.facts.noRelease')}
                      </span>
                    ),
                  },
                  {
                    term: t('join.facts.channels'),
                    value: (
                      <span className="np-mono">
                        {meta.agent.channels.join(', ') || t('ui.noData')}
                      </span>
                    ),
                  },
                ]}
              />
              {meta.urls.docs ? (
                <div className="site-actions">
                  <Button href={meta.urls.docs} variant="secondary">
                    {t('join.toDocs')}
                  </Button>
                </div>
              ) : null}
            </div>
          </Section>
        </div>
      ) : null}
    </div>
  );
}
