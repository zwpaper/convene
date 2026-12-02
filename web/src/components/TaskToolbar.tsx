import type { RefObject } from 'react';
import {
  Filter,
  LayoutGrid,
  List,
  PanelLeft,
  Plus,
  Search,
  X,
} from 'lucide-react';
import { useActors, useLabels } from '@/lib/queries';
import type { DueFilter, TaskStatus } from '@/lib/types';
import { cn, PRIORITY_META, STATUS_META, TASK_STATUSES } from '@/lib/utils';
import { Badge } from './ui/badge';
import { Button } from './ui/button';
import { Checkbox } from './ui/checkbox';
import { Input } from './ui/input';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from './ui/select';
import { Separator } from './ui/separator';

export interface FilterState {
  statuses: TaskStatus[];
  priorities: number[];
  assigneeMode: 'all' | 'me' | 'unassigned' | 'actor';
  assigneeId: string;
  tags: string[];
  due: DueFilter | '';
  includeClosed: boolean;
  includeDeferred: boolean;
  topLevelOnly: boolean;
}

export const DEFAULT_FILTERS: FilterState = {
  statuses: [],
  priorities: [],
  assigneeMode: 'all',
  assigneeId: '',
  tags: [],
  due: '',
  includeClosed: false,
  includeDeferred: false,
  topLevelOnly: false,
};

export function countActiveFilters(f: FilterState): number {
  let count = 0;
  if (f.statuses.length > 0) count++;
  if (f.priorities.length > 0) count++;
  if (f.assigneeMode !== 'all') count++;
  if (f.tags.length > 0) count++;
  if (f.due) count++;
  if (f.includeClosed) count++;
  if (f.includeDeferred) count++;
  if (f.topLevelOnly) count++;
  return count;
}

interface TaskToolbarProps {
  title: string;
  subtitle?: string;
  count: number;
  viewMode: 'board' | 'list';
  onViewModeChange: (m: 'board' | 'list') => void;
  hideViewSwitcher?: boolean;
  searchQuery: string;
  onSearchChange: (q: string) => void;
  searchInputRef: RefObject<HTMLInputElement | null>;
  filters: FilterState;
  onFiltersChange: (f: FilterState) => void;
  onNewTask: () => void;
  sidebarCollapsed: boolean;
  onExpandSidebar: () => void;
}

export function TaskToolbar({
  title,
  subtitle,
  count,
  viewMode,
  onViewModeChange,
  hideViewSwitcher,
  searchQuery,
  onSearchChange,
  searchInputRef,
  filters,
  onFiltersChange,
  onNewTask,
  sidebarCollapsed,
  onExpandSidebar,
}: TaskToolbarProps) {
  const { data: actors = [] } = useActors();
  const { data: labels = [] } = useLabels();
  const activeCount = countActiveFilters(filters);

  const toggleStatus = (s: TaskStatus) => {
    const next = filters.statuses.includes(s)
      ? filters.statuses.filter((x) => x !== s)
      : [...filters.statuses, s];
    onFiltersChange({ ...filters, statuses: next });
  };

  const togglePriority = (p: number) => {
    const next = filters.priorities.includes(p)
      ? filters.priorities.filter((x) => x !== p)
      : [...filters.priorities, p];
    onFiltersChange({ ...filters, priorities: next });
  };

  const toggleTag = (tag: string) => {
    const next = filters.tags.includes(tag)
      ? filters.tags.filter((x) => x !== tag)
      : [...filters.tags, tag];
    onFiltersChange({ ...filters, tags: next });
  };

  return (
    <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center justify-between gap-3 border-b border-[var(--border-hairline)] bg-[var(--bg-glass)] px-5 backdrop-blur-xl">
      <div className="flex min-w-0 items-center gap-2.5">
        {sidebarCollapsed && (
          <Button
            variant="ghost"
            size="icon"
            onClick={onExpandSidebar}
            aria-label="Show sidebar"
          >
            <PanelLeft className="h-4 w-4" />
          </Button>
        )}
        <div className="flex items-baseline gap-2 min-w-0">
          <h1 className="truncate text-[16px] font-semibold tracking-tight text-[var(--text-primary)]">
            {title}
          </h1>
          {subtitle && (
            <span className="font-mono-id shrink-0 rounded-md bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[11px] font-medium text-[var(--text-secondary)]">
              {subtitle}
            </span>
          )}
          <span className="tabular-nums text-[12px] font-medium text-[var(--text-tertiary)]">
            {count}
          </span>
        </div>
      </div>

      <div className="flex items-center gap-2">
        {/* Search */}
        <div className="relative w-52 sm:w-64">
          <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-tertiary)]" />
          <Input
            ref={searchInputRef}
            value={searchQuery}
            onChange={(e) => onSearchChange(e.target.value)}
            placeholder="Search tasks… (/)"
            className="h-8 pl-8 pr-7 text-[12.5px] bg-[var(--bg-elevated)]/80"
          />
          {searchQuery && (
            <button
              type="button"
              onClick={() => onSearchChange('')}
              className="absolute right-2 top-1/2 -translate-y-1/2 text-[var(--text-tertiary)] hover:text-[var(--text-primary)] cursor-pointer"
              aria-label="Clear search"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>

        {/* Filter Popover */}
        <Popover>
          <PopoverTrigger asChild>
            <Button
              variant={activeCount > 0 ? 'secondary' : 'outline'}
              size="default"
              className={cn(
                activeCount > 0 &&
                  'border-[var(--accent)]/40 bg-[var(--accent-soft)] text-[var(--accent)]'
              )}
            >
              <Filter className="h-3.5 w-3.5" />
              <span>Filter</span>
              {activeCount > 0 && (
                <Badge variant="accent" className="h-4 px-1.5 text-[10px]">
                  {activeCount}
                </Badge>
              )}
            </Button>
          </PopoverTrigger>
          <PopoverContent align="end" className="w-80">
            <div className="flex flex-col gap-3">
              <div className="flex items-center justify-between">
                <span className="text-[13px] font-semibold">Filter Tasks</span>
                {activeCount > 0 && (
                  <button
                    type="button"
                    onClick={() => onFiltersChange(DEFAULT_FILTERS)}
                    className="text-[11px] font-medium text-[var(--accent)] hover:underline cursor-pointer"
                  >
                    Reset all
                  </button>
                )}
              </div>

              <div>
                <div className="mb-1.5 text-[11px] font-medium text-[var(--text-secondary)]">
                  Status
                </div>
                <div className="flex flex-wrap gap-1">
                  {TASK_STATUSES.map((s) => {
                    const active = filters.statuses.includes(s);
                    return (
                      <button
                        key={s}
                        type="button"
                        onClick={() => toggleStatus(s)}
                        className={cn(
                          'rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors cursor-pointer',
                          active
                            ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                            : 'border-[var(--border-hairline)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                        )}
                      >
                        {STATUS_META[s].label}
                      </button>
                    );
                  })}
                </div>
              </div>

              <div>
                <div className="mb-1.5 text-[11px] font-medium text-[var(--text-secondary)]">
                  Priority
                </div>
                <div className="flex flex-wrap gap-1">
                  {[4, 3, 2, 1, 0].map((p) => {
                    const active = filters.priorities.includes(p);
                    return (
                      <button
                        key={p}
                        type="button"
                        onClick={() => togglePriority(p)}
                        className={cn(
                          'rounded-md border px-2 py-0.5 text-[11px] font-medium transition-colors cursor-pointer',
                          active
                            ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                            : 'border-[var(--border-hairline)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                        )}
                      >
                        {PRIORITY_META[p].short}
                      </button>
                    );
                  })}
                </div>
              </div>

              <div className="grid grid-cols-2 gap-2">
                <div>
                  <div className="mb-1 text-[11px] font-medium text-[var(--text-secondary)]">
                    Assignee
                  </div>
                  <Select
                    value={
                      filters.assigneeMode === 'actor'
                        ? `actor:${filters.assigneeId}`
                        : filters.assigneeMode
                    }
                    onValueChange={(val) => {
                      if (val === 'all' || val === 'me' || val === 'unassigned') {
                        onFiltersChange({
                          ...filters,
                          assigneeMode: val,
                          assigneeId: '',
                        });
                      } else if (val.startsWith('actor:')) {
                        onFiltersChange({
                          ...filters,
                          assigneeMode: 'actor',
                          assigneeId: val.slice(6),
                        });
                      }
                    }}
                  >
                    <SelectTrigger className="h-7 text-[12px]">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="all">Anyone</SelectItem>
                      <SelectItem value="me">Assigned to me</SelectItem>
                      <SelectItem value="unassigned">Unassigned</SelectItem>
                      {actors.map((a) => (
                        <SelectItem key={a.id} value={`actor:${a.id}`}>
                          {a.display_name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                <div>
                  <div className="mb-1 text-[11px] font-medium text-[var(--text-secondary)]">
                    Due
                  </div>
                  <Select
                    value={filters.due || 'any'}
                    onValueChange={(val) =>
                      onFiltersChange({
                        ...filters,
                        due: val === 'any' ? '' : (val as DueFilter),
                      })
                    }
                  >
                    <SelectTrigger className="h-7 text-[12px]">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="any">Any time</SelectItem>
                      <SelectItem value="overdue">Overdue</SelectItem>
                      <SelectItem value="today">Today</SelectItem>
                      <SelectItem value="week">This week</SelectItem>
                      <SelectItem value="month">This month</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
              </div>

              {labels.length > 0 && (
                <div>
                  <div className="mb-1.5 text-[11px] font-medium text-[var(--text-secondary)]">
                    Labels
                  </div>
                  <div className="flex flex-wrap gap-1 max-h-24 overflow-y-auto">
                    {labels.map((lbl) => {
                      const active = filters.tags.includes(lbl.name);
                      return (
                        <button
                          key={lbl.id}
                          type="button"
                          onClick={() => toggleTag(lbl.name)}
                          className={cn(
                            'inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium cursor-pointer',
                            active
                              ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)]'
                              : 'border-[var(--border-hairline)] text-[var(--text-secondary)]'
                          )}
                        >
                          <span
                            className="h-1.5 w-1.5 rounded-full"
                            style={{ backgroundColor: lbl.color || '#6E6E73' }}
                          />
                          {lbl.name}
                        </button>
                      );
                    })}
                  </div>
                </div>
              )}

              <Separator />

              <div className="flex flex-col gap-2">
                <label className="flex items-center gap-2 text-[12px] cursor-pointer">
                  <Checkbox
                    checked={filters.includeClosed}
                    onCheckedChange={(v) =>
                      onFiltersChange({
                        ...filters,
                        includeClosed: Boolean(v),
                      })
                    }
                  />
                  <span>Include Done & Cancelled</span>
                </label>
                <label className="flex items-center gap-2 text-[12px] cursor-pointer">
                  <Checkbox
                    checked={filters.includeDeferred}
                    onCheckedChange={(v) =>
                      onFiltersChange({
                        ...filters,
                        includeDeferred: Boolean(v),
                      })
                    }
                  />
                  <span>Include Deferred tasks</span>
                </label>
                <label className="flex items-center gap-2 text-[12px] cursor-pointer">
                  <Checkbox
                    checked={filters.topLevelOnly}
                    onCheckedChange={(v) =>
                      onFiltersChange({
                        ...filters,
                        topLevelOnly: Boolean(v),
                      })
                    }
                  />
                  <span>Top-level tasks only</span>
                </label>
              </div>
            </div>
          </PopoverContent>
        </Popover>

        {/* Apple Segmented Control (Board | List) */}
        {!hideViewSwitcher && (
          <div className="inline-flex h-8 items-center rounded-lg bg-[var(--bg-subtle)] p-0.5">
            <button
              type="button"
              onClick={() => onViewModeChange('board')}
              className={cn(
                'inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-[12px] font-medium transition-all cursor-pointer',
                viewMode === 'board'
                  ? 'bg-[var(--bg-elevated)] text-[var(--text-primary)] shadow-xs'
                  : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
              )}
            >
              <LayoutGrid className="h-3.5 w-3.5" />
              <span>Board</span>
            </button>
            <button
              type="button"
              onClick={() => onViewModeChange('list')}
              className={cn(
                'inline-flex h-7 items-center gap-1.5 rounded-md px-2.5 text-[12px] font-medium transition-all cursor-pointer',
                viewMode === 'list'
                  ? 'bg-[var(--bg-elevated)] text-[var(--text-primary)] shadow-xs'
                  : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
              )}
            >
              <List className="h-3.5 w-3.5" />
              <span>List</span>
            </button>
          </div>
        )}

        {/* Primary Action */}
        <Button onClick={onNewTask} size="default">
          <Plus className="h-3.5 w-3.5" />
          <span>New Task</span>
        </Button>
      </div>
    </header>
  );
}
