import { Fingerprint } from 'lucide-react';
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip';
import { cn } from '@/lib/utils';

export function AmbtiButton({
  pressed,
  onClick,
  parsedSessions,
}: {
  pressed: boolean;
  onClick: () => void;
  parsedSessions: number;
}) {
  const disabled = parsedSessions < 5;
  const tip = disabled
    ? 'Your AMBTI is taking shape. It’ll be ready once coSlash has parsed at least 5 sessions. Keep working with your agents, then check back!'
    : 'Check your AMBTI — discover your agent-management style and watch your typical session come to life.';
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <span
          className={cn(
            'focus-visible:ring-coslash-accent inline-flex shrink-0 rounded-[10px] focus-visible:ring-2 focus-visible:outline-none',
            { 'cursor-not-allowed': disabled },
          )}
          tabIndex={disabled ? 0 : undefined}
          aria-label={disabled ? 'AMBTI will be ready after 5 sessions are parsed' : undefined}
        >
          <button
            type="button"
            aria-label="Open your AMBTI"
            aria-pressed={pressed}
            disabled={disabled}
            onClick={onClick}
            className={cn(
              'bg-coslash-soft text-coslash-ink focus-visible:ring-coslash-accent flex shrink-0 cursor-pointer items-center gap-2 rounded-[10px] p-2 text-xs font-semibold focus-visible:ring-2 focus-visible:outline-none disabled:pointer-events-none disabled:cursor-not-allowed disabled:opacity-50',
              { 'ring-coslash-accent ring-1': pressed },
            )}
          >
            <Fingerprint className="size-4" aria-hidden="true" />
            <span className="max-sm:hidden">AMBTI</span>
          </button>
        </span>
      </TooltipTrigger>
      <TooltipContent side="bottom" sideOffset={8}>
        {tip}
      </TooltipContent>
    </Tooltip>
  );
}
