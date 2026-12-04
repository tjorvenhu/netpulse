'use client';

import type { AchievementAward, AchievementDefinition } from '@netpulse/api-client';
import { useSharedT } from '@netpulse/i18n/react';
import { useCallback } from 'react';

import { DistinctionList, type DistinctionListItem, type DistinctionSize } from './Distinction';

/**
 * Name of a distinction in the active language. Falls back to the English name the API sends,
 * then to the key.
 */
export function useAchievementName(): (key: string, fallback?: string) => string {
  const t = useSharedT();
  return useCallback(
    (key: string, fallback?: string) => t.dynamic(`contrib.achievement.${key}.name`, undefined, fallback ?? key),
    [t],
  );
}

export interface AwardListProps {
  /** Awards of a contributor, as the API returns them. */
  awards: AchievementAward[];
  /**
   * The catalog (GET /api/v1/community/achievements). Gives each award its category, its
   * criteria and whether it is limited. Without it awards show with the neutral milestone mark.
   */
  definitions?: AchievementDefinition[] | undefined;
  size?: DistinctionSize;
  emptyLabel?: string;
  /** See DistinctionList. */
  max?: number;
  'aria-label'?: string;
  className?: string;
}

/** The awards of a contributor as a DistinctionList, with translated names. */
export function AwardList({ awards, definitions, size = 'md', ...rest }: AwardListProps) {
  const t = useSharedT();
  const items: DistinctionListItem[] = awards.map((award) => {
    const definition = definitions?.find((entry) => entry.key === award.key);
    return {
      id: `${award.key}-${award.grade}`,
      name: t.dynamic(`contrib.achievement.${award.key}.name`, undefined, definition?.name ?? award.key),
      category: definition?.category ?? 'milestone',
      grade: award.grade,
      limited: definition?.limited ?? false,
      awardedAt: award.awarded_at,
      description: definition?.criteria,
    };
  });
  return <DistinctionList items={items} size={size} {...rest} />;
}
