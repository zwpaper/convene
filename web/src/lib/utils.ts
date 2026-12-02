import { clsx, type ClassValue } from 'clsx';
import { twMerge } from 'tailwind-merge';
import type { ActorSummary, EventView, TaskStatus, TaskView } from './types';

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

export const TASK_STATUSES: TaskStatus[] = [
  'backlog',
  'todo',
  'in_progress',
  'done',
  'cancelled',
];

export const OPEN_TASK_STATUSES: TaskStatus[] = [
  'backlog',
  'todo',
  'in_progress',
];

export const STATUS_META: Record<
  TaskStatus,
  { label: string; shortLabel: string; colorClass: string }
> = {
  backlog: {
    label: 'Backlog',
    shortLabel: 'Backlog',
    colorClass: 'text-[#86868B] dark:text-[#8E8E93]',
  },
  todo: {
    label: 'Todo',
    shortLabel: 'Todo',
    colorClass: 'text-[#0071E3] dark:text-[#0A84FF]',
  },
  in_progress: {
    label: 'In Progress',
    shortLabel: 'In Progress',
    colorClass: 'text-[#FF9500] dark:text-[#FF9F0A]',
  },
  done: {
    label: 'Done',
    shortLabel: 'Done',
    colorClass: 'text-[#248A3D] dark:text-[#30D158]',
  },
  cancelled: {
    label: 'Cancelled',
    shortLabel: 'Cancelled',
    colorClass: 'text-[#86868B] dark:text-[#6E6E73]',
  },
};

export const PRIORITY_META: Record<
  number,
  { label: string; short: string; color: string; bg: string }
> = {
  0: {
    label: 'None',
    short: 'P0',
    color: 'text-[#86868B]',
    bg: 'bg-black/5 dark:bg-white/8',
  },
  1: {
    label: 'Low',
    short: 'P1',
    color: 'text-[#6E6E73] dark:text-[#98989D]',
    bg: 'bg-black/5 dark:bg-white/8',
  },
  2: {
    label: 'Medium',
    short: 'P2',
    color: 'text-[#0071E3] dark:text-[#0A84FF]',
    bg: 'bg-[#0071E3]/10 dark:bg-[#0A84FF]/15',
  },
  3: {
    label: 'High',
    short: 'P3',
    color: 'text-[#B25000] dark:text-[#FF9F0A]',
    bg: 'bg-[#FF9500]/14 dark:bg-[#FF9F0A]/16',
  },
  4: {
    label: 'Urgent',
    short: 'P4',
    color: 'text-[#D70015] dark:text-[#FF453A]',
    bg: 'bg-[#D70015]/10 dark:bg-[#FF453A]/16',
  },
};

export function isTaskDeferred(task: Pick<TaskView, 'start_at'>): boolean {
  return task.start_at !== null && task.start_at > Date.now();
}

export function isTaskOverdue(
  task: Pick<TaskView, 'due_at' | 'status'>
): boolean {
  if (task.due_at === null) return false;
  if (task.status === 'done' || task.status === 'cancelled') return false;
  return task.due_at < Date.now();
}

export function formatShortDate(ms: number | null | undefined): string {
  if (!ms) return '';
  const date = new Date(ms);
  const now = new Date();
  const sameYear = date.getFullYear() === now.getFullYear();
  return date.toLocaleDateString(undefined, {
    month: 'short',
    day: 'numeric',
    ...(sameYear ? {} : { year: 'numeric' }),
  });
}

export function formatDateTime(ms: number | null | undefined): string {
  if (!ms) return '';
  return new Date(ms).toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: 'numeric',
    minute: '2-digit',
  });
}

export function formatRelativeTime(ms: number): string {
  const diff = Date.now() - ms;
  const abs = Math.abs(diff);
  const future = diff < 0;
  const mins = Math.round(abs / 60000);
  const hours = Math.round(abs / 3600000);
  const days = Math.round(abs / 86400000);

  if (abs < 45_000) return 'just now';
  if (mins < 60) return future ? `in ${mins}m` : `${mins}m ago`;
  if (hours < 24) return future ? `in ${hours}h` : `${hours}h ago`;
  if (days < 7) return future ? `in ${days}d` : `${days}d ago`;
  return formatShortDate(ms);
}

/** Converts epoch ms to a local `datetime-local` input value (YYYY-MM-DDTHH:mm). */
export function msToDatetimeLocal(ms: number | null | undefined): string {
  if (!ms) return '';
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(
    d.getHours()
  )}:${pad(d.getMinutes())}`;
}

/** Converts a `datetime-local` input value to epoch ms or null. */
export function datetimeLocalToMs(val: string): number | null {
  if (!val.trim()) return null;
  const parsed = new Date(val).getTime();
  return Number.isNaN(parsed) ? null : parsed;
}

export function formatActorLabel(actor: ActorSummary | null | undefined): string {
  if (!actor) return 'Unassigned';
  if (actor.via) {
    return `${actor.display_name} via ${actor.via}`;
  }
  return actor.display_name || actor.handle;
}

export function getInitials(name: string): string {
  const parts = name.trim().split(/[\s/_-]+/).filter(Boolean);
  if (parts.length === 0) return '?';
  if (parts.length === 1) return parts[0].slice(0, 2).toUpperCase();
  return (parts[0][0] + parts[1][0]).toUpperCase();
}

export function parseEventPayload(ev: EventView): Record<string, unknown> {
  try {
    const parsed = JSON.parse(ev.payload);
    return typeof parsed === 'object' && parsed !== null
      ? (parsed as Record<string, unknown>)
      : {};
  } catch {
    return {};
  }
}

export function describeActivityEvent(ev: EventView): string {
  const p = parseEventPayload(ev);
  switch (ev.type) {
    case 'task.created':
      return `created this task`;
    case 'task.status_changed':
      return `moved status from ${String(p.from ?? '?')} to ${String(p.to ?? '?')}`;
    case 'task.assigned':
      return p.to ? `updated assignee` : `unassigned task`;
    case 'task.parent_changed':
      return p.to ? `linked parent task` : `cleared parent task`;
    case 'task.updated': {
      const fields = Array.isArray(p.fields) ? p.fields.join(', ') : 'fields';
      return `updated ${fields}`;
    }
    case 'task.moved':
      return `reordered in ${String(p.to_status ?? 'board')}`;
    case 'task.deleted':
      return `moved task to trash`;
    case 'task.restored':
      return `restored task from trash`;
    case 'task.unblocked':
      return p.unblocked_by_number
        ? `unblocked after TASK-${String(p.unblocked_by_number)}`
        : `task unblocked`;
    case 'task.labels_added': {
      const labels = Array.isArray(p.labels) ? p.labels.join(', ') : '';
      return labels ? `added label ${labels}` : `added labels`;
    }
    case 'task.label_removed':
      return p.label ? `removed label ${String(p.label)}` : `removed label`;
    case 'task.dependency_added':
      return p.depends_on_number
        ? `added dependency on TASK-${String(p.depends_on_number)}`
        : `added dependency`;
    case 'task.dependency_removed':
      return p.depends_on_number
        ? `removed dependency on TASK-${String(p.depends_on_number)}`
        : `removed dependency`;
    case 'task.external_ref_upserted':
      return `linked ${String(p.provider ?? 'external')} ref ${String(p.external_id ?? '')}`;
    case 'task.external_ref_deleted':
      return `removed ${String(p.provider ?? 'external')} ref ${String(p.external_id ?? '')}`;
    case 'comment.updated':
      return `edited a comment`;
    case 'comment.deleted':
      return `deleted a comment`;
    default:
      return ev.type.replace(/^task\./, '').replaceAll('_', ' ');
  }
}

export const LABEL_PALETTE = [
  '#0071E3',
  '#5856D6',
  '#AF52DE',
  '#FF2D55',
  '#FF3B30',
  '#FF9500',
  '#34C759',
  '#00C7BE',
  '#6E6E73',
];
