import { useCallback, useMemo, useState } from 'react';
import {
  flexRender,
  getCoreRowModel,
  getExpandedRowModel,
  getSortedRowModel,
  type ColumnDef,
  type ExpandedState,
  type RowSelectionState,
  type SortingState,
  useReactTable,
} from '@tanstack/react-table';
import {
  ArrowUpDown,
  CheckCheck,
  ChevronDown,
  ChevronRight,
  CornerDownRight,
  RotateCcw,
  UserPlus,
  X,
} from 'lucide-react';
import {
  useActors,
  useBulkCompleteTasks,
  useBulkPatchTasks,
  usePatchTask,
  useRestoreTask,
} from '@/lib/queries';
import type { TaskStatus, TaskView } from '@/lib/types';
import {
  cn,
  formatShortDate,
  isTaskDeferred,
  isTaskOverdue,
  STATUS_META,
  TASK_STATUSES,
} from '@/lib/utils';
import {
  ActorChip,
  BlockedBadge,
  DeferredBadge,
  LabelChip,
  PriorityBadge,
  StatusIcon,
} from './StatusIcon';
import { Button } from './ui/button';
import { Checkbox } from './ui/checkbox';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from './ui/dropdown-menu';

interface ListViewProps {
  tasks: TaskView[];
  isTrash?: boolean;
  selectedTaskRef?: string;
  onSelectTask: (ref: string) => void;
}

function stripMarkdownForSnippet(md: string | null | undefined): string {
  if (!md) return '';
  return md
    .replace(/```[\s\S]*?```/g, (m) =>
      m.replace(/```[^\n]*\n?/g, '').replace(/```/g, ' ')
    )
    .replace(/`([^`]*)`/g, '$1')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^\s{0,3}#{1,6}\s+/gm, '')
    .replace(/^\s{0,3}>\s?/gm, '')
    .replace(/^\s*[-*+]\s+(\[[ xX]\]\s+)?/gm, '')
    .replace(/^\s*\d+\.\s+/gm, '')
    .replace(/(\*\*|__|\*|_|~~)/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

export function ListView({
  tasks,
  isTrash = false,
  selectedTaskRef,
  onSelectTask,
}: ListViewProps) {
  const [sorting, setSorting] = useState<SortingState>([]);
  const [rowSelection, setRowSelection] = useState<RowSelectionState>({});
  const [collapsedIds, setCollapsedIds] = useState<Set<string>>(
    () => new Set()
  );

  const toggleCollapse = useCallback((id: string) => {
    setCollapsedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  }, []);

  const { rootTasks, childrenByParentId } = useMemo(() => {
    const byId = new Map<string, TaskView>();
    for (const t of tasks) byId.set(t.id, t);

    const childrenMap = new Map<string, TaskView[]>();
    const roots: TaskView[] = [];

    for (const t of tasks) {
      if (
        t.parent_task_id &&
        t.parent_task_id !== t.id &&
        byId.has(t.parent_task_id)
      ) {
        const arr = childrenMap.get(t.parent_task_id);
        if (arr) arr.push(t);
        else childrenMap.set(t.parent_task_id, [t]);
      } else {
        roots.push(t);
      }
    }

    const visited = new Set<string>();
    const stack = [...roots];
    while (stack.length > 0) {
      const cur = stack.pop()!;
      if (visited.has(cur.id)) continue;
      visited.add(cur.id);
      const kids = childrenMap.get(cur.id);
      if (kids) {
        for (const k of kids) stack.push(k);
      }
    }
    if (visited.size < tasks.length) {
      for (const t of tasks) {
        if (!visited.has(t.id)) {
          roots.push(t);
        }
      }
    }

    return { rootTasks: roots, childrenByParentId: childrenMap };
  }, [tasks]);

  const expanded = useMemo<ExpandedState>(() => {
    const map: Record<string, boolean> = {};
    for (const t of tasks) {
      if (!collapsedIds.has(t.id)) {
        map[t.id] = true;
      }
    }
    return map;
  }, [tasks, collapsedIds]);

  const { data: actors = [] } = useActors();
  const patchTask = usePatchTask();
  const restoreTask = useRestoreTask();
  const bulkComplete = useBulkCompleteTasks();
  const bulkPatch = useBulkPatchTasks();

  const columns = useMemo<ColumnDef<TaskView>[]>(
    () => [
      {
        id: 'select',
        header: ({ table }) => (
          <Checkbox
            checked={
              table.getIsAllPageRowsSelected() ||
              (table.getIsSomePageRowsSelected() && 'indeterminate')
            }
            onCheckedChange={(v) => table.toggleAllPageRowsSelected(Boolean(v))}
            aria-label="Select all"
          />
        ),
        cell: ({ row }) => (
          <div onClick={(e) => e.stopPropagation()}>
            <Checkbox
              checked={row.getIsSelected()}
              onCheckedChange={(v) => row.toggleSelected(Boolean(v))}
              aria-label={`Select ${row.original.readable_id}`}
            />
          </div>
        ),
        size: 36,
      },
      {
        accessorKey: 'number',
        header: 'ID',
        cell: ({ row }) => (
          <span className="font-mono-id text-[12px] font-medium text-[var(--text-tertiary)]">
            {row.original.readable_id}
          </span>
        ),
        size: 96,
      },
      {
        accessorKey: 'status',
        header: 'Status',
        cell: ({ row }) => {
          const task = row.original;
          if (isTrash) {
            return (
              <span className="inline-flex items-center gap-1.5 text-[12px] text-[var(--text-secondary)]">
                <StatusIcon status={task.status} />
                {STATUS_META[task.status].label}
              </span>
            );
          }
          return (
            <div onClick={(e) => e.stopPropagation()}>
              <DropdownMenu>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    className="inline-flex items-center gap-1.5 rounded-md px-1.5 py-0.5 text-[12px] font-medium text-[var(--text-secondary)] hover:bg-black/[0.05] dark:hover:bg-white/[0.08] cursor-pointer"
                  >
                    <StatusIcon status={task.status} />
                    <span>{STATUS_META[task.status].label}</span>
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="start">
                  {TASK_STATUSES.map((s) => (
                    <DropdownMenuItem
                      key={s}
                      onClick={() =>
                        patchTask.mutate({
                          ref: task.id,
                          version: task.version,
                          input: { status: s },
                        })
                      }
                    >
                      <StatusIcon status={s} />
                      <span>{STATUS_META[s].label}</span>
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>
            </div>
          );
        },
        size: 132,
      },
      {
        accessorKey: 'title',
        header: 'Title',
        cell: ({ row }) => {
          const task = row.original;
          const deferred = isTaskDeferred(task);
          const depth = row.depth;
          const childCount = row.subRows.length;
          const isCollapsed = collapsedIds.has(task.id);
          const snippet = stripMarkdownForSnippet(task.description);

          return (
            <div
              className="flex min-w-0 items-center gap-2"
              style={depth > 0 ? { paddingLeft: depth * 24 } : undefined}
            >
              {depth > 0 && (
                <CornerDownRight className="h-3.5 w-3.5 shrink-0 text-[var(--text-tertiary)]" />
              )}
              {childCount > 0 && (
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    toggleCollapse(task.id);
                  }}
                  aria-label={
                    isCollapsed
                      ? `Expand ${childCount} subtasks`
                      : `Collapse ${childCount} subtasks`
                  }
                  className="inline-flex h-5 shrink-0 items-center gap-1 rounded-md px-1 text-[11px] font-medium text-[var(--text-secondary)] hover:bg-black/[0.06] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.09] cursor-pointer"
                >
                  {isCollapsed ? (
                    <ChevronRight className="h-3.5 w-3.5" />
                  ) : (
                    <ChevronDown className="h-3.5 w-3.5" />
                  )}
                  <span className="tabular-nums rounded bg-black/[0.06] px-1 text-[10px] font-semibold text-[var(--text-secondary)] dark:bg-white/[0.1]">
                    {childCount}
                  </span>
                </button>
              )}
              <div className="min-w-0 flex-1 flex items-center gap-2">
                <span
                  className={cn(
                    'truncate text-[13.5px] font-medium text-[var(--text-primary)]',
                    snippet && 'shrink-0 max-w-[65%]',
                    task.status === 'done' &&
                      'line-through text-[var(--text-secondary)]'
                  )}
                >
                  {task.title}
                </span>
                {snippet && (
                  <span className="min-w-0 flex-1 truncate text-[12px] text-[var(--text-tertiary)]">
                    {snippet}
                  </span>
                )}
              </div>
              {task.is_blocked && <BlockedBadge />}
              {deferred && <DeferredBadge />}
              <div className="hidden lg:flex items-center gap-1 shrink-0">
                {task.labels?.slice(0, 2).map((lbl) => (
                  <LabelChip key={lbl.id} label={lbl} />
                ))}
              </div>
            </div>
          );
        },
      },
      {
        accessorKey: 'priority',
        header: 'Priority',
        cell: ({ row }) => (
          <PriorityBadge priority={row.original.priority} compact={false} />
        ),
        size: 100,
      },
      {
        id: 'assignee',
        accessorFn: (row) => row.assignee_actor?.display_name ?? '',
        header: 'Assignee',
        cell: ({ row }) => (
          <ActorChip actor={row.original.assignee_actor} size="xs" showVia />
        ),
        size: 180,
      },
      {
        accessorKey: 'due_at',
        header: 'Due',
        cell: ({ row }) => {
          const task = row.original;
          if (!task.due_at) {
            return <span className="text-[12px] text-[var(--text-tertiary)]">—</span>;
          }
          const overdue = isTaskOverdue(task);
          return (
            <span
              className={cn(
                'tabular-nums text-[12px]',
                overdue
                  ? 'font-semibold text-[var(--danger)]'
                  : 'text-[var(--text-secondary)]'
              )}
            >
              {formatShortDate(task.due_at)}
            </span>
          );
        },
        size: 110,
      },
      ...(isTrash
        ? [
            {
              id: 'actions',
              header: '',
              cell: ({ row }: { row: { original: TaskView } }) => (
                <div
                  className="flex justify-end"
                  onClick={(e) => e.stopPropagation()}
                >
                  <Button
                    size="sm"
                    variant="outline"
                    onClick={() =>
                      restoreTask.mutate({
                        ref: row.original.id,
                        version: row.original.version,
                      })
                    }
                    disabled={restoreTask.isPending}
                  >
                    <RotateCcw className="h-3 w-3" />
                    Restore
                  </Button>
                </div>
              ),
              size: 110,
            } satisfies ColumnDef<TaskView>,
          ]
        : []),
    ],
    [isTrash, patchTask, restoreTask, collapsedIds, toggleCollapse]
  );

  const table = useReactTable({
    data: rootTasks,
    columns,
    getRowId: (row) => row.id,
    getSubRows: (row) => childrenByParentId.get(row.id),
    enableSubRowSelection: false,
    paginateExpandedRows: true,
    state: { sorting, rowSelection, expanded },
    onSortingChange: setSorting,
    onRowSelectionChange: setRowSelection,
    getCoreRowModel: getCoreRowModel(),
    getSortedRowModel: getSortedRowModel(),
    getExpandedRowModel: getExpandedRowModel(),
  });

  const selectedRows = table
    .getSelectedRowModel()
    .flatRows.map((r) => r.original);

  const handleBulkComplete = async () => {
    await bulkComplete.mutateAsync(
      selectedRows.map((t) => ({
        ref: t.id,
        if_match: `"v${t.version}"`,
      }))
    );
    setRowSelection({});
  };

  const handleBulkStatus = async (status: TaskStatus) => {
    await bulkPatch.mutateAsync(
      selectedRows.map((t) => ({
        ref: t.id,
        if_match: `"v${t.version}"`,
        status,
      }))
    );
    setRowSelection({});
  };

  const handleBulkAssign = async (assigneeId: string | null) => {
    await bulkPatch.mutateAsync(
      selectedRows.map((t) => ({
        ref: t.id,
        if_match: `"v${t.version}"`,
        assignee_id: assigneeId,
      }))
    );
    setRowSelection({});
  };

  return (
    <div className="relative flex flex-1 flex-col overflow-auto p-5">
      <div className="overflow-x-auto rounded-2xl border border-[var(--border-hairline)] bg-[var(--bg-elevated)] shadow-[var(--shadow-card)]">
        <table className="w-full min-w-[780px] table-fixed border-collapse text-left">
          <thead>
            {table.getHeaderGroups().map((hg) => (
              <tr
                key={hg.id}
                className="border-b border-[var(--border-hairline)] bg-black/[0.015] dark:bg-white/[0.02]"
              >
                {hg.headers.map((header) => {
                  const canSort = header.column.getCanSort();
                  return (
                    <th
                      key={header.id}
                      style={{
                        width:
                          header.getSize() !== 150
                            ? header.getSize()
                            : undefined,
                      }}
                      className="px-3 py-2.5 text-[11px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)] select-none"
                    >
                      {header.isPlaceholder ? null : canSort ? (
                        <button
                          type="button"
                          onClick={header.column.getToggleSortingHandler()}
                          className="inline-flex items-center gap-1 hover:text-[var(--text-primary)] cursor-pointer"
                        >
                          {flexRender(
                            header.column.columnDef.header,
                            header.getContext()
                          )}
                          <ArrowUpDown className="h-3 w-3 opacity-60" />
                        </button>
                      ) : (
                        flexRender(
                          header.column.columnDef.header,
                          header.getContext()
                        )
                      )}
                    </th>
                  );
                })}
              </tr>
            ))}
          </thead>
          <tbody>
            {table.getRowModel().rows.length === 0 ? (
              <tr>
                <td
                  colSpan={columns.length}
                  className="py-12 text-center text-[13px] text-[var(--text-tertiary)]"
                >
                  {isTrash
                    ? 'Trash is empty.'
                    : 'No tasks match your current filters.'}
                </td>
              </tr>
            ) : (
              table.getRowModel().rows.map((row) => {
                const task = row.original;
                const isSelected =
                  selectedTaskRef === task.readable_id ||
                  selectedTaskRef === task.id;
                return (
                  <tr
                    key={row.id}
                    onClick={() => !isTrash && onSelectTask(task.readable_id)}
                    className={cn(
                      'border-b border-[var(--border-hairline)] last:border-b-0 transition-colors',
                      !isTrash &&
                        'hover:bg-black/[0.025] dark:hover:bg-white/[0.03] cursor-pointer',
                      isSelected && 'bg-[var(--accent-soft)]/50',
                      row.getIsSelected() && 'bg-[var(--accent-soft)]/30'
                    )}
                  >
                    {row.getVisibleCells().map((cell) => (
                      <td key={cell.id} className="px-3 py-2.5 align-middle">
                        {flexRender(
                          cell.column.columnDef.cell,
                          cell.getContext()
                        )}
                      </td>
                    ))}
                  </tr>
                );
              })
            )}
          </tbody>
        </table>
      </div>

      {/* Floating Frosted Bulk Action Bar */}
      {selectedRows.length > 0 && !isTrash && (
        <div className="fixed bottom-6 left-1/2 z-30 flex -translate-x-1/2 items-center gap-2 rounded-2xl border border-[var(--border-hairline)] bg-[var(--bg-glass)] px-3.5 py-2 shadow-[var(--shadow-float)] backdrop-blur-xl">
          <span className="tabular-nums text-[12.5px] font-semibold text-[var(--text-primary)] pr-1">
            {selectedRows.length} selected
          </span>

          <Button
            size="sm"
            onClick={handleBulkComplete}
            disabled={bulkComplete.isPending}
          >
            <CheckCheck className="h-3.5 w-3.5" />
            Complete
          </Button>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button size="sm" variant="outline">
                Set Status
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="center" side="top">
              {TASK_STATUSES.map((s) => (
                <DropdownMenuItem key={s} onClick={() => handleBulkStatus(s)}>
                  <StatusIcon status={s} />
                  <span>{STATUS_META[s].label}</span>
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button size="sm" variant="outline">
                <UserPlus className="h-3.5 w-3.5" />
                Assign
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="center" side="top">
              <DropdownMenuItem onClick={() => handleBulkAssign(null)}>
                Unassigned
              </DropdownMenuItem>
              {actors.map((a) => (
                <DropdownMenuItem
                  key={a.id}
                  onClick={() => handleBulkAssign(a.id)}
                >
                  {a.display_name} (@{a.handle})
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>

          <Button
            size="sm"
            variant="ghost"
            onClick={() => setRowSelection({})}
          >
            <X className="h-3.5 w-3.5" />
            Clear
          </Button>
        </div>
      )}
    </div>
  );
}
