'use client';

import {
  AwardList,
  cx,
  Distinction,
  DistinctionList,
  NeedLevel,
  ScoreBreakdown,
  useAchievementName,
  type DistinctionListItem,
} from '@netpulse/ui';

import {
  ACHIEVEMENT_AWARDS,
  ACHIEVEMENT_CATEGORIES,
  ACHIEVEMENT_DEFINITIONS,
  NEED_LEVELS,
  NO_AWARDS,
  SCORE_COMPONENTS,
  SCORE_COMPONENTS_NEW,
  SCORE_TOTAL,
  SIZES,
} from '../fixtures';
import { Sample, Variant, type SectionDef } from '../parts';
import styles from '../reference.module.css';

const AWARDED_AT = '2026-05-18T14:30:00Z';

const DISTINCTIONS: DistinctionListItem[] = [
  {
    id: 'founding',
    name: 'Founding Contributor',
    category: 'founding',
    limited: true,
    awardedAt: '2026-03-02T09:00:00Z',
    description: 'Registered a node that passed validation before the cutoff date.',
  },
  {
    id: 'country',
    name: 'First in a Country',
    category: 'coverage',
    awardedAt: AWARDED_AT,
    description: 'The first validated node in a country that had none.',
  },
  {
    id: 'reliable',
    name: 'Reliable',
    category: 'reliability',
    grade: 2,
    awardedAt: '2026-09-01T00:00:00Z',
    description: 'All nodes online more than 99 % of 90 days.',
  },
  {
    id: 'long-runner',
    name: 'Long Runner',
    category: 'longevity',
    grade: 1,
    locked: true,
    description: 'Contributing for 12 months without a break longer than 7 days.',
  },
];

const NO_DISTINCTIONS: DistinctionListItem[] = [];

function DistinctionExample() {
  return (
    <>
      <Variant label="category" layout="columns">
        {ACHIEVEMENT_CATEGORIES.map((category) => (
          <Distinction key={category} name={category} category={category} awardedAt={AWARDED_AT} />
        ))}
      </Variant>
      <Variant label="size" layout="rowStart">
        {SIZES.map((size) => (
          <Distinction
            key={size}
            name={`Reliable (${size})`}
            category="reliability"
            grade={2}
            awardedAt={AWARDED_AT}
            description="All nodes online more than 99 % of 90 days."
            size={size}
          />
        ))}
      </Variant>
      <Variant label="grade" layout="rowStart">
        {[1, 2, 3].map((grade) => (
          <Distinction key={grade} name="Clean Data" category="quality" grade={grade} awardedAt={AWARDED_AT} />
        ))}
      </Variant>
      <Variant label="limited" layout="rowStart">
        <Distinction name="Founding Contributor" category="founding" limited awardedAt={AWARDED_AT} />
        <Distinction name="Early Adopter" category="milestone" limited awardedAt={AWARDED_AT} />
      </Variant>
      <Variant label="locked" layout="rowStart">
        <Distinction name="Network Pioneer" category="network" locked />
        <Distinction name="Long Runner" category="longevity" grade={3} locked size="sm" />
      </Variant>
    </>
  );
}

function DistinctionListExample() {
  return (
    <>
      {SIZES.map((size) => (
        <Variant key={size} label={`size="${size}"`} layout="block">
          <DistinctionList items={DISTINCTIONS} size={size} aria-label={`Distinctions, size ${size}`} />
        </Variant>
      ))}
      <Variant label="items={[]}" layout="block">
        <DistinctionList items={NO_DISTINCTIONS} />
      </Variant>
      <Variant label="emptyLabel" layout="block">
        <DistinctionList items={NO_DISTINCTIONS} emptyLabel="This contributor holds no distinction yet." />
      </Variant>
    </>
  );
}

function AwardListExample() {
  const achievementName = useAchievementName();
  return (
    <>
      <Variant label="awards, definitions" layout="block">
        <AwardList
          awards={ACHIEVEMENT_AWARDS}
          definitions={ACHIEVEMENT_DEFINITIONS}
          aria-label="Awards with their definitions"
        />
      </Variant>
      <Variant label='size="sm"' layout="block">
        <AwardList
          awards={ACHIEVEMENT_AWARDS}
          definitions={ACHIEVEMENT_DEFINITIONS}
          size="sm"
          aria-label="Awards in a table cell"
        />
      </Variant>
      <Variant label="without definitions" layout="block">
        <AwardList awards={ACHIEVEMENT_AWARDS.slice(0, 2)} aria-label="Awards without the catalog" />
      </Variant>
      <Variant label="awards={[]}" layout="block">
        <AwardList awards={NO_AWARDS} />
      </Variant>
      <Variant label="useAchievementName()" layout="stack">
        {['ipv6_pioneer', 'not_in_the_dictionary'].map((key) => (
          <code key={key} className={cx('np-mono', styles.readout)}>
            {key}: {achievementName(key, 'Fallback name of the API')}
          </code>
        ))}
      </Variant>
    </>
  );
}

function ScoreBreakdownExample() {
  return (
    <>
      <Variant label="components, score" layout="block">
        <div className={styles.fieldWide}>
          <ScoreBreakdown components={SCORE_COMPONENTS} score={SCORE_TOTAL} />
        </div>
      </Variant>
      <Variant label="compact" layout="block">
        <div className={styles.fieldWide}>
          <ScoreBreakdown components={SCORE_COMPONENTS} score={SCORE_TOTAL} compact />
        </div>
      </Variant>
      <Variant label="eligible={false}" layout="block">
        <div className={styles.fieldWide}>
          <ScoreBreakdown
            components={SCORE_COMPONENTS_NEW}
            score={null}
            eligible={false}
            notEligibleReason="A contributor is ranked after 14 days with at least one node online."
            compact
          />
        </div>
      </Variant>
      <Variant label="score={null}" layout="block">
        <div className={styles.fieldWide}>
          <ScoreBreakdown components={SCORE_COMPONENTS_NEW} score={null} compact />
        </div>
      </Variant>
    </>
  );
}

function NeedLevelExample() {
  return (
    <>
      <Variant label="level">
        {NEED_LEVELS.map((level) => (
          <NeedLevel key={level} level={level} />
        ))}
      </Variant>
      <Variant label="markOnly">
        {NEED_LEVELS.map((level) => (
          <Sample key={level} caption={level}>
            <NeedLevel level={level} markOnly />
          </Sample>
        ))}
      </Variant>
    </>
  );
}

export const community: SectionDef = {
  id: 'community',
  title: 'Community',
  examples: [
    { name: 'Distinction', Component: DistinctionExample },
    { name: 'DistinctionList', Component: DistinctionListExample },
    { name: 'AwardList', Component: AwardListExample },
    { name: 'ScoreBreakdown', Component: ScoreBreakdownExample },
    { name: 'NeedLevel', Component: NeedLevelExample },
  ],
};
