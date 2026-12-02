import { Bot, Clock, Lock, User } from 'lucide-react';
import type { ActorSummary, Label, TaskStatus } from '@/lib/types';
import { cn, getInitials, PRIORITY_META } from '@/lib/utils';
import { Badge } from './ui/badge';

export function StatusIcon({
  status,
  className,
}: {
  status: TaskStatus;
  className?: string;
}) {
  switch (status) {
    case 'backlog':
      return (
        <svg
          viewBox="0 0 16 16"
          fill="none"
          className={cn('h-4 w-4 shrink-0 text-[#86868B]', className)}
          aria-hidden="true"
        >
          <circle
            cx="8"
            cy="8"
            r="6"
            stroke="currentColor"
            strokeWidth="1.5"
            strokeDasharray="2.2 2.2"
          />
        </svg>
      );
    case 'todo':
      return (
        <svg
          viewBox="0 0 16 16"
          fill="none"
          className={cn(
            'h-4 w-4 shrink-0 text-[#0071E3] dark:text-[#0A84FF]',
            className
          )}
          aria-hidden="true"
        >
          <circle
            cx="8"
            cy="8"
            r="6"
            stroke="currentColor"
            strokeWidth="1.5"
          />
        </svg>
      );
    case 'in_progress':
      return (
        <svg
          viewBox="0 0 16 16"
          fill="none"
          className={cn(
            'h-4 w-4 shrink-0 text-[#FF9500] dark:text-[#FF9F0A]',
            className
          )}
          aria-hidden="true"
        >
          <circle
            cx="8"
            cy="8"
            r="6"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <path d="M8 2 A6 6 0 0 1 8 14 Z" fill="currentColor" />
        </svg>
      );
    case 'done':
      return (
        <svg
          viewBox="0 0 16 16"
          fill="none"
          className={cn(
            'h-4 w-4 shrink-0 text-[#248A3D] dark:text-[#30D158]',
            className
          )}
          aria-hidden="true"
        >
          <circle cx="8" cy="8" r="6.5" fill="currentColor" />
          <path
            d="M5.2 8.2 L7.1 10.1 L11 6.1"
            stroke="white"
            strokeWidth="1.6"
            strokeLinecap="round"
            strokeLinejoin="round"
          />
        </svg>
      );
    case 'cancelled':
      return (
        <svg
          viewBox="0 0 16 16"
          fill="none"
          className={cn('h-4 w-4 shrink-0 text-[#86868B]', className)}
          aria-hidden="true"
        >
          <circle
            cx="8"
            cy="8"
            r="6"
            stroke="currentColor"
            strokeWidth="1.5"
          />
          <path
            d="M5.75 5.75 L10.25 10.25 M10.25 5.75 L5.75 10.25"
            stroke="currentColor"
            strokeWidth="1.4"
            strokeLinecap="round"
          />
        </svg>
      );
  }
}

export function PriorityBadge({
  priority,
  compact = false,
}: {
  priority: number;
  compact?: boolean;
}) {
  const meta = PRIORITY_META[priority] ?? PRIORITY_META[0];
  if (compact && priority === 0) return null;

  return (
    <span
      className={cn(
        'inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium tabular-nums select-none',
        meta.bg,
        meta.color
      )}
      title={`Priority: ${meta.label}`}
    >
      <PriorityBars level={priority} />
      {!compact && <span>{meta.label}</span>}
      {compact && <span>{meta.short}</span>}
    </span>
  );
}

export function PriorityBars({ level }: { level: number }) {
  return (
    <span className="inline-flex items-end gap-[1.5px] h-2.5" aria-hidden="true">
      {[1, 2, 3, 4].map((bar) => (
        <span
          key={bar}
          className={cn(
            'w-[2px] rounded-[0.5px]',
            bar === 1 && 'h-[4px]',
            bar === 2 && 'h-[6px]',
            bar === 3 && 'h-[8px]',
            bar === 4 && 'h-[10px]',
            bar <= level ? 'bg-current' : 'bg-current opacity-20'
          )}
        />
      ))}
    </span>
  );
}

export function BlockedBadge() {
  return (
    <Badge variant="danger" className="gap-1">
      <Lock className="h-2.5 w-2.5" />
      Blocked
    </Badge>
  );
}

export function DeferredBadge() {
  return (
    <Badge variant="warning" className="gap-1">
      <Clock className="h-2.5 w-2.5" />
      Deferred
    </Badge>
  );
}

export function LabelChip({
  label,
  onRemove,
}: {
  label: Label;
  onRemove?: () => void;
}) {
  const color = label.color || '#6E6E73';
  return (
    <span className="inline-flex items-center gap-1 rounded-full border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/70 px-2 py-0.5 text-[11px] font-medium text-[var(--text-primary)]">
      <span
        className="h-1.5 w-1.5 rounded-full shrink-0"
        style={{ backgroundColor: color }}
      />
      <span>{label.name}</span>
      {onRemove && (
        <button
          type="button"
          onClick={(e) => {
            e.stopPropagation();
            onRemove();
          }}
          className="ml-0.5 rounded-full text-[var(--text-tertiary)] hover:text-[var(--text-primary)] cursor-pointer"
          aria-label={`Remove ${label.name}`}
        >
          ×
        </button>
      )}
    </span>
  );
}

export function ActorChip({
  actor,
  showVia = true,
  size = 'sm',
}: {
  actor: ActorSummary | null | undefined;
  showVia?: boolean;
  size?: 'xs' | 'sm';
}) {
  if (!actor) {
    return (
      <span className="inline-flex items-center gap-1 text-[12px] text-[var(--text-tertiary)]">
        <User className="h-3 w-3" />
        <span>Unassigned</span>
      </span>
    );
  }

  const isAgent = Boolean(actor.profile || actor.via);
  const avatarSize = size === 'xs' ? 'h-4 w-4 text-[9px]' : 'h-5 w-5 text-[10px]';

  return (
    <span className="inline-flex items-center gap-1.5 min-w-0">
      {actor.avatar_url ? (
        <img
          src={actor.avatar_url}
          alt={actor.display_name}
          className={cn('rounded-full object-cover shrink-0', avatarSize)}
        />
      ) : (
        <span
          className={cn(
            'inline-flex items-center justify-center rounded-full font-semibold shrink-0',
            avatarSize,
            isAgent
              ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
              : 'bg-black/8 dark:bg-white/12 text-[var(--text-secondary)]'
          )}
        >
          {isAgent ? (
            <Bot className={size === 'xs' ? 'h-2.5 w-2.5' : 'h-3 w-3'} />
          ) : (
            getInitials(actor.display_name || actor.handle)
          )}
        </span>
      )}
      <span className="truncate text-[12px] font-medium text-[var(--text-primary)]">
        {actor.display_name || actor.handle}
      </span>
      {showVia && actor.via && (
        <span className="shrink-0 rounded-md bg-[var(--accent-soft)] px-1.5 py-0.2 text-[10px] font-medium text-[var(--accent)]">
          via {actor.via}
        </span>
      )}
    </span>
  );
}
