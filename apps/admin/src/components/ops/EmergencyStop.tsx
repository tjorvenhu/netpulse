'use client';

import { OctagonPause, OctagonX, Play } from 'lucide-react';
import { useState, type ReactNode } from 'react';

import { useApiClient } from '@netpulse/api-client/react';
import { Banner, Button, RouterLink } from '@netpulse/ui';

import { useCan } from '@/components/shell/session';
import { useT } from '@/i18n/client';

import { ActionDialog } from './ActionDialog';
import { useSchedulerStatus } from './planning/scheduler-status';
import styles from './EmergencyStop.module.css';

/** Bounds of the reason of POST /scheduler/emergency-stop. */
const REASON_MIN = 3;
const REASON_MAX = 200;

/**
 * The emergency stop: state, the two dialogs and who may do what. Stopping needs
 * scheduler.emergency_stop, lifting needs scheduler.emergency_reset (super administrators).
 */
export function useEmergencyStop() {
  const t = useT();
  const api = useApiClient();
  const status = useSchedulerStatus();
  const canRead = useCan('system.read');
  const canStop = useCan('scheduler.emergency_stop');
  const canReset = useCan('scheduler.emergency_reset');
  const [dialog, setDialog] = useState<'stop' | 'resume' | null>(null);
  const active = status.data?.emergency_stop === true;

  const dialogs: ReactNode = (
    <>
      {canStop ? (
        <ActionDialog
          isOpen={dialog === 'stop'}
          onOpenChange={(open) => setDialog(open ? 'stop' : null)}
          title={t('opsPlanning.emergency.stopTitle')}
          description={t('opsPlanning.emergency.stopText')}
          confirmLabel={t('opsPlanning.emergency.stopConfirm')}
          tone="danger"
          reason={{
            label: t('opsPlanning.emergency.reasonLabel'),
            required: true,
            min: REASON_MIN,
            max: REASON_MAX,
            placeholder: t('opsPlanning.emergency.reasonPlaceholder'),
          }}
          successMessage={t('opsPlanning.emergency.stopped')}
          onConfirm={async (reason) =>
            status.write(await api.admin.scheduler.emergencyStop({ reason }))
          }
        />
      ) : null}
      {canReset ? (
        <ActionDialog
          isOpen={dialog === 'resume'}
          onOpenChange={(open) => setDialog(open ? 'resume' : null)}
          title={t('opsPlanning.emergency.resumeTitle')}
          description={t('opsPlanning.emergency.resumeText')}
          confirmLabel={t('opsPlanning.emergency.resumeConfirm')}
          reason={{ label: t('ops.kit.reasonOptional'), required: false, max: REASON_MAX }}
          successMessage={t('opsPlanning.emergency.resumed')}
          onConfirm={async (reason) =>
            status.write(await api.admin.scheduler.resume(reason === '' ? {} : { reason }))
          }
        />
      ) : null}
    </>
  );

  return {
    status,
    canRead,
    active,
    canStop,
    canReset,
    openStop: () => setDialog('stop'),
    openResume: () => setDialog('resume'),
    dialogs,
  };
}

/** Top bar: the state of the emergency stop and the switch, for the roles that hold it. */
export function EmergencyStopControl() {
  const t = useT();
  const stop = useEmergencyStop();
  if (!stop.canRead || stop.status.data === undefined) return null;

  if (stop.active) {
    const content = (
      <>
        <OctagonX aria-hidden="true" className={styles.icon} />
        <span className={styles.long}>{t('opsPlanning.emergency.active')}</span>
        <span className={styles.short}>{t('opsPlanning.emergency.activeShort')}</span>
      </>
    );
    return (
      <>
        {stop.canReset ? (
          <button
            type="button"
            className={styles.active}
            onClick={stop.openResume}
            aria-label={`${t('opsPlanning.emergency.active')}. ${t('opsPlanning.emergency.resumeConfirm')}`}
          >
            {content}
          </button>
        ) : (
          <RouterLink
            href="/scheduler"
            className={styles.active}
            aria-label={t('opsPlanning.emergency.active')}
          >
            {content}
          </RouterLink>
        )}
        {stop.dialogs}
      </>
    );
  }

  if (!stop.canStop) return null;
  return (
    <>
      <button
        type="button"
        className={styles.trigger}
        onClick={stop.openStop}
        aria-label={t('opsPlanning.emergency.button')}
        title={t('opsPlanning.emergency.button')}
      >
        <OctagonPause aria-hidden="true" className={styles.icon} />
        <span className={styles.long}>{t('opsPlanning.emergency.button')}</span>
      </button>
      {stop.dialogs}
    </>
  );
}

/** A banner for pages that depend on the scheduler, shown only while the stop is active. */
export function EmergencyStopBanner({ withLink = false }: { withLink?: boolean }) {
  const t = useT();
  const stop = useEmergencyStop();
  if (!stop.active) return null;
  return (
    <>
      <Banner
        tone="crit"
        title={t('opsPlanning.emergency.bannerTitle')}
        actions={
          <>
            {withLink ? (
              <Button size="sm" variant="ghost" href="/scheduler">
                {t('opsPlanning.emergency.open')}
              </Button>
            ) : null}
            {stop.canReset ? (
              <Button size="sm" variant="secondary" iconStart={<Play />} onPress={stop.openResume}>
                {t('opsPlanning.emergency.resumeConfirm')}
              </Button>
            ) : null}
          </>
        }
      >
        {t('opsPlanning.emergency.bannerText')}
        {stop.canReset ? null : ` ${t('opsPlanning.emergency.bannerNoReset')}`}
      </Banner>
      {stop.dialogs}
    </>
  );
}
