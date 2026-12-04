import { Skeleton } from '@netpulse/ui';

/** Shown while a route loads: the outline of a page, no spinner. */
export default function Loading() {
  return (
    <div className="np-page np-stack" aria-busy="true">
      <div>
        <Skeleton variant="text" width={220} height={28} />
        <Skeleton variant="text" width="min(520px, 80%)" />
      </div>
      <Skeleton variant="block" height={360} />
    </div>
  );
}
