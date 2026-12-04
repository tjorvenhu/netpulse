'use client';

import { useState } from 'react';

import { Banner, CodeBlock, Input, RadioGroup, SegmentedControl, Switch } from '@netpulse/ui';

import { useT } from '@/i18n/client';

import {
  CHANNELS,
  DEFAULT_OPTIONS,
  dryRunCommand,
  isValidToken,
  oneLineCommand,
  PROFILES,
  readFirstCommand,
  type InstallChannel,
  type InstallOptions,
  type InstallProfile,
  windowsCommand,
} from './installCommand';
import styles from './join.module.css';

export interface InstallGeneratorProps {
  scriptUrl: string;
  /** install.ps1. Without it the Windows command is not shown. */
  powershellUrl?: string;
  /** Channels the installation publishes. Unknown names are left out. */
  channels: string[];
}

/** Builds the install command from the options of install.sh. Nothing is sent anywhere. */
export function InstallGenerator({ scriptUrl, powershellUrl, channels }: InstallGeneratorProps) {
  const t = useT();
  const [options, setOptions] = useState<InstallOptions>(DEFAULT_OPTIONS);
  const set = <K extends keyof InstallOptions>(key: K, value: InstallOptions[K]) =>
    setOptions((current) => ({ ...current, [key]: value }));

  const offered = CHANNELS.filter((channel) => channels.length === 0 || channels.includes(channel));
  const tokenValid = isValidToken(options.token.trim());
  const hasToken = options.token.trim() !== '' && tokenValid;

  return (
    <div className={styles.generator}>
      <div className={styles.options}>
        <RadioGroup<InstallProfile>
          label={t('join.generator.profile')}
          value={options.profile}
          onChange={(value) => set('profile', value)}
          options={PROFILES.map((profile) => ({
            id: profile,
            label: t(`join.generator.profiles.${profile}`),
            description: t(`join.generator.profiles.${profile}Hint`),
          }))}
        />
        <div className={styles.field}>
          <span className="np-label" aria-hidden="true">
            {t('join.generator.channel')}
          </span>
          <SegmentedControl<InstallChannel>
            aria-label={t('join.generator.channel')}
            value={options.channel}
            onChange={(value) => set('channel', value)}
            options={offered.map((channel) => ({
              id: channel,
              label: t(`join.generator.channels.${channel}`),
            }))}
          />
          <span className={styles.hint}>{t('join.generator.channelHint')}</span>
        </div>
        <Input
          label={t('join.generator.token')}
          description={t('join.generator.tokenHint')}
          value={options.token}
          onChange={(value) => set('token', value)}
          mono
          autoComplete="off"
          maxLength={512}
          isInvalid={!tokenValid}
          errorMessage={tokenValid ? undefined : t('join.generator.tokenInvalid')}
        />
        <Switch
          isSelected={options.paused}
          onChange={(value) => set('paused', value)}
          description={t('join.generator.pausedHint')}
        >
          {t('join.generator.paused')}
        </Switch>
      </div>

      <div className={styles.commands} aria-live="polite">
        <div className={styles.field}>
          <h3 className={styles.subhead}>{t('join.generator.readFirst')}</h3>
          <p className={styles.hint}>{t('join.generator.readFirstHint')}</p>
          <CodeBlock code={readFirstCommand(scriptUrl, options)} language="sh" />
        </div>
        <div className={styles.field}>
          <h3 className={styles.subhead}>{t('join.generator.oneLine')}</h3>
          <CodeBlock code={oneLineCommand(scriptUrl, options)} language="sh" wrap />
        </div>
        <div className={styles.field}>
          <h3 className={styles.subhead}>{t('join.generator.dryRun')}</h3>
          <CodeBlock code={dryRunCommand(options)} language="sh" wrap />
        </div>
        {powershellUrl ? (
          <div className={styles.field}>
            <h3 className={styles.subhead}>{t('join.generator.windows')}</h3>
            <p className={styles.hint}>{t('join.generator.windowsHint')}</p>
            <CodeBlock code={windowsCommand(powershellUrl, options)} language="powershell" />
          </div>
        ) : null}
        {hasToken ? <Banner tone="warn">{t('join.generator.tokenInCommand')}</Banner> : null}
      </div>
    </div>
  );
}
