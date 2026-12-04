'use client';

import { ChevronLeft, ChevronRight, Pause, Play } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';

import type { IncidentDetail } from '@netpulse/api-client';
import { useQuery } from '@netpulse/api-client/react';
import type { EntityRef, GlobeHandle } from '@netpulse/globe';
import { localizeTitles } from '@netpulse/i18n';
import { useFormatters } from '@netpulse/i18n/react';
import { DemoTag, ErrorState, IconButton, Section, Skeleton, Stat } from '@netpulse/ui';

import { SiteGlobe } from '@/components/globe/SiteGlobe';
import { useT } from '@/i18n/client';
import { replayFrames, replayPhase } from '@/lib/replay';

import styles from './incident.module.css';

const FRAME_MS = 2_000;

/**
 * Replay of an incident on the globe: the stored fleet snapshots from shortly before the start
 * to the end, with the timeline entries up to the shown moment. Without a snapshot for a
 * moment the counts stay empty: no snapshot means not known, not zero.
 */
export function IncidentReplay({ incident, demo }: { incident: IncidentDetail; demo: boolean }) {
  const t = useT();
  const fmt = useFormatters();
  const globe = useRef<GlobeHandle>(null);

  // Frames depend on "now" for open incidents. They are built after mount so that server and
  // client render the same markup.
  const [now, setNow] = useState<number | null>(null);
  useEffect(() => {
    const timer = setTimeout(() => setNow(Date.now()), 0);
    return () => clearTimeout(timer);
  }, []);
  const frames = useMemo(
    () => (now === null ? [] : replayFrames(incident.started_at, incident.resolved_at, now)),
    [incident.started_at, incident.resolved_at, now],
  );

  const [index, setIndex] = useState(0);
  const [playing, setPlaying] = useState(false);
  const at = frames[Math.min(index, frames.length - 1)] ?? null;
  const last = frames.length - 1;

  useEffect(() => {
    if (!playing) return;
    const timer = setInterval(() => {
      setIndex((current) => {
        if (current >= last) {
          setPlaying(false);
          return current;
        }
        return current + 1;
      });
    }, FRAME_MS);
    return () => clearInterval(timer);
  }, [playing, last]);

  const replay = useQuery(at ? `public/replay?at=${at}` : null, (api, signal) => api.public.replay(at ?? '', { signal }));
  const snapshot = replay.data;
  const known = snapshot?.snapshot_at != null;
  const globeData = useMemo(
    () => (snapshot ? { ...snapshot.globe, incidents: localizeTitles(t, snapshot.globe.incidents) } : undefined),
    [snapshot, t],
  );

  const selected = useMemo<EntityRef>(() => ({ type: 'incident', id: incident.id }), [incident.id]);
  const flown = useRef(false);
  useEffect(() => {
    if (flown.current || !snapshot) return;
    const marker = snapshot.globe.incidents.find((entry) => entry.id === incident.id);
    if (!marker || marker.lat === null || marker.lon === null) return;
    flown.current = true;
    globe.current?.flyTo({ lat: marker.lat, lon: marker.lon, altitude: 1.8 }, { duration: 1200 });
  }, [snapshot, incident.id]);

  const events = useMemo(
    () => (at ? incident.timeline.filter((event) => Date.parse(event.at) <= Date.parse(at)) : []),
    [incident.timeline, at],
  );

  const stepTo = (next: number) => {
    setPlaying(false);
    setIndex(Math.max(0, Math.min(last, next)));
  };

  const togglePlay = () => {
    if (playing) {
      setPlaying(false);
      return;
    }
    if (index >= last) setIndex(0);
    setPlaying(true);
  };

  return (
    <Section
      title={t('incidents.replay.title')}
      description={t('incidents.replay.note')}
      aside={demo ? <DemoTag /> : undefined}
    >
      <div className={styles.replay}>
        <div className={styles.replayGlobe}>
          {at ? (
            <SiteGlobe
              ref={globe}
              data={globeData}
              time={at}
              dataTime={snapshot?.snapshot_at ?? null}
              selected={selected}
              autoRotate={false}
              demo={demo}
              className={styles.replayCanvas}
            />
          ) : (
            <Skeleton variant="block" width="100%" height="100%" />
          )}
          {replay.error ? (
            <div className={styles.replayError}>
              <ErrorState problem={replay.error.problem} onRetry={() => void replay.reload()} compact />
            </div>
          ) : null}
        </div>

        <div className={styles.replaySide}>
          <div className={styles.replayControls}>
            <IconButton label={t('incidents.replay.previous')} size="sm" variant="secondary" isDisabled={index <= 0} onPress={() => stepTo(index - 1)}>
              <ChevronLeft aria-hidden="true" />
            </IconButton>
            <IconButton
              label={playing ? t('incidents.replay.pause') : t('incidents.replay.play')}
              size="sm"
              variant="secondary"
              active={playing}
              isDisabled={frames.length < 2}
              onPress={togglePlay}
            >
              {playing ? <Pause aria-hidden="true" /> : <Play aria-hidden="true" />}
            </IconButton>
            <IconButton label={t('incidents.replay.next')} size="sm" variant="secondary" isDisabled={index >= last} onPress={() => stepTo(index + 1)}>
              <ChevronRight aria-hidden="true" />
            </IconButton>
            <span className={styles.replayTime} aria-live="polite">
              {at ? fmt.stamp(at) : null}
            </span>
          </div>

          {frames.length > 0 && at ? (
            // One range control over the strip: a single tab stop, arrow keys step, and a hit
            // area of full width. Buttons per moment were a few pixels wide each.
            <div className={styles.scrub}>
              <ol className={styles.frames} aria-hidden="true">
                {frames.map((frame, i) => (
                  <li
                    key={frame}
                    className={styles.frame}
                    data-phase={phaseOf(frame, incident)}
                    data-current={i === index || undefined}
                  />
                ))}
              </ol>
              <input
                type="range"
                className={styles.scrubInput}
                min={0}
                max={Math.max(last, 0)}
                step={1}
                value={Math.min(index, last)}
                aria-label={t('incidents.replay.frames')}
                aria-valuetext={`${fmt.stamp(at)}, ${t(`incidents.replay.phase.${phaseOf(at, incident)}`)}`}
                title={fmt.stamp(at)}
                onChange={(event) => stepTo(Number(event.currentTarget.value))}
              />
            </div>
          ) : null}
          <p className={styles.quiet}>{at ? t(`incidents.replay.phase.${phaseOf(at, incident)}`) : null}</p>

          <div className={styles.replayStats}>
            <Stat
              size="sm"
              label={t('overview.figures.nodesOnline')}
              value={known ? snapshot.stats.nodes_online : null}
            />
            <Stat
              size="sm"
              label={t('overview.figures.countries')}
              value={known ? snapshot.stats.countries_covered : null}
            />
            <Stat
              size="sm"
              label={t('overview.figures.availability')}
              value={snapshot?.stats.observed_availability ?? null}
              unit="ratio"
            />
          </div>
          {snapshot && !known ? <p className={styles.quiet}>{t('incidents.replay.noSnapshot')}</p> : null}
          {known ? (
            <p className={styles.quiet}>{t('incidents.replay.snapshotAt', { time: fmt.stamp(snapshot.snapshot_at ?? at ?? '') })}</p>
          ) : null}

          <div>
            <h3 className={styles.replayHeading}>{t('incidents.replay.events')}</h3>
            {events.length > 0 ? (
              <ol className={styles.timeline}>
                {events.map((event) => (
                  <li key={event.id}>
                    <time dateTime={event.at} className="np-mono">
                      {fmt.stamp(event.at)}
                    </time>
                    <span>{event.message}</span>
                  </li>
                ))}
              </ol>
            ) : (
              <p className={styles.quiet}>{t('incidents.replay.noEvents')}</p>
            )}
          </div>
        </div>
      </div>
    </Section>
  );
}

function phaseOf(at: string, incident: IncidentDetail): 'before' | 'during' | 'after' {
  return replayPhase(at, incident.started_at, incident.resolved_at);
}
