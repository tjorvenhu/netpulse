import {
  CircleCheck,
  Info,
  OctagonExclamationPoint,
  Square,
  TriangleExclamationPoint,
} from 'lucide-react';

export type MessageTone = 'neutral' | 'info' | 'ok' | 'warn' | 'crit';

/**
 * The icon of a message tone. Each tone has its own outline, so the tone is never carried by
 * color alone: square (neutral), circle with i (info), circle with check (ok), triangle
 * (warn), octagon (crit).
 */
export function ToneIcon({ tone, className }: { tone: MessageTone; className?: string }) {
  const props = { className, 'aria-hidden': true, 'data-tone-icon': tone } as const;
  switch (tone) {
    case 'info':
      return <Info {...props} />;
    case 'ok':
      return <CircleCheck {...props} />;
    case 'warn':
      return <TriangleExclamationPoint {...props} />;
    case 'crit':
      return <OctagonExclamationPoint {...props} />;
    case 'neutral':
      return <Square {...props} />;
  }
}
