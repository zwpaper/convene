import { useState } from 'react';
import { Calendar, Check, GitBranch, Plus } from 'lucide-react';
import {
  useCompleteTask,
  useCreateTask,
  useMoveTask,
  useReopenTask,
} from '@/lib/queries';
import type { TaskStatus, TaskView } from '@/lib/types';
import {
  cn,
  formatShortDate,
  isTaskDeferred,
  isTaskOverdue,
  STATUS_META,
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
import { Input } from './ui/input';

interface BoardViewProps {
  tasks: TaskView[];
  includeClosed: boolean;
  defaultProjectId?: string;
  selectedTaskRef?: string;
  onSelectTask: (ref: string) => void;
  onQuickCreateWithDialog: (status: TaskStatus) => void;
}

export function BoardView({
  tasks,
  includeClosed,
  defaultProjectId,
  selectedTaskRef,
  onSelectTask,
  onQuickCreateWithDialog,
}: BoardViewProps) {
  const columns: TaskStatus[] = includeClosed
    ? ['backlog', 'todo', 'in_progress', 'done', 'cancelled']
    : ['backlog', 'todo', 'in_progress', 'done'];

  const moveTask = useMoveTask();
  const completeTask = useCompleteTask();
  const reopenTask = useReopenTask();
  const createTask = useCreateTask();

  const [draggingId, setDraggingId] = useState<string | null>(null);
  const [dragOverColumn, setDragOverColumn] = useState<TaskStatus | null>(null);
  const [dragOverTaskId, setDragOverTaskId] = useState<string | null>(null);

  const [quickAddStatus, setQuickAddStatus] = useState<TaskStatus | null>(null);
  const [quickAddTitle, setQuickAddTitle] = useState('');

  const tasksByStatus = new Map<TaskStatus, TaskView[]>();
  for (const col of columns) tasksByStatus.set(col, []);
  for (const t of tasks) {
    const arr = tasksByStatus.get(t.status);
    if (arr) arr.push(t);
  }
  for (const arr of tasksByStatus.values()) {
    arr.sort((a, b) => a.position - b.position || a.number - b.number);
  }

  const handleDropOnColumn = (
    targetStatus: TaskStatus,
    targetBeforeTaskId?: string
  ) => {
    if (!draggingId) return;
    const dragged = tasks.find((t) => t.id === draggingId);
    setDraggingId(null);
    setDragOverColumn(null);
    setDragOverTaskId(null);

    if (!dragged) return;
    if (targetBeforeTaskId && targetBeforeTaskId === dragged.id) return;

    const colTasks = (tasksByStatus.get(targetStatus) ?? []).filter(
      (t) => t.id !== dragged.id
    );

    if (targetBeforeTaskId) {
      const idx = colTasks.findIndex((t) => t.id === targetBeforeTaskId);
      if (idx !== -1) {
        const beforeRef = colTasks[idx].id;
        const afterRef = idx > 0 ? colTasks[idx - 1].id : undefined;
        moveTask.mutate({
          ref: dragged.id,
          version: dragged.version,
          input: {
            status: targetStatus,
            before: beforeRef,
            ...(afterRef ? { after: afterRef } : {}),
          },
        });
        return;
      }
    }

    // Dropped at bottom of column
    if (
      dragged.status === targetStatus &&
      colTasks.length > 0 &&
      tasks.filter((t) => t.status === targetStatus).at(-1)?.id === dragged.id
    ) {
      return;
    }

    const last = colTasks.at(-1);
    moveTask.mutate({
      ref: dragged.id,
      version: dragged.version,
      input: {
        status: targetStatus,
        ...(last ? { after: last.id } : {}),
      },
    });
  };

  const handleQuickAddSubmit = async (
    e: React.FormEvent,
    status: TaskStatus
  ) => {
    e.preventDefault();
    if (!quickAddTitle.trim()) return;
    if (!defaultProjectId) {
      onQuickCreateWithDialog(status);
      setQuickAddStatus(null);
      setQuickAddTitle('');
      return;
    }
    await createTask.mutateAsync({
      project_id: defaultProjectId,
      title: quickAddTitle.trim(),
      status,
      priority: 2,
    });
    setQuickAddTitle('');
    setQuickAddStatus(null);
  };

  return (
    <div className="flex h-full min-h-0 gap-4 overflow-x-auto p-5">
      {columns.map((colStatus) => {
        const colTasks = tasksByStatus.get(colStatus) ?? [];
        const isColumnTarget = dragOverColumn === colStatus;

        return (
          <div
            key={colStatus}
            onDragOver={(e) => {
              e.preventDefault();
              setDragOverColumn(colStatus);
            }}
            onDragLeave={(e) => {
              if (!e.currentTarget.contains(e.relatedTarget as Node)) {
                setDragOverColumn(null);
                setDragOverTaskId(null);
              }
            }}
            onDrop={(e) => {
              e.preventDefault();
              handleDropOnColumn(colStatus);
            }}
            className={cn(
              'flex w-[304px] shrink-0 flex-col rounded-2xl border border-transparent bg-black/[0.025] p-2.5 transition-colors dark:bg-white/[0.025]',
              isColumnTarget &&
                'border-[var(--accent)]/40 bg-[var(--accent-soft)]/30'
            )}
          >
            {/* Column Header */}
            <div className="mb-2.5 flex items-center justify-between px-1.5">
              <div className="flex items-center gap-2">
                <StatusIcon status={colStatus} />
                <span className="text-[13px] font-semibold text-[var(--text-primary)]">
                  {STATUS_META[colStatus].label}
                </span>
                <span className="tabular-nums rounded-full bg-black/[0.06] px-1.5 py-0.5 text-[11px] font-medium text-[var(--text-secondary)] dark:bg-white/[0.08]">
                  {colTasks.length}
                </span>
              </div>
              <button
                type="button"
                onClick={() => {
                  if (defaultProjectId) {
                    setQuickAddStatus(colStatus);
                    setQuickAddTitle('');
                  } else {
                    onQuickCreateWithDialog(colStatus);
                  }
                }}
                className="rounded-md p-1 text-[var(--text-tertiary)] hover:bg-black/[0.05] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.07] cursor-pointer"
                aria-label={`Add task to ${STATUS_META[colStatus].label}`}
              >
                <Plus className="h-3.5 w-3.5" />
              </button>
            </div>

            {/* Inline Quick Add */}
            {quickAddStatus === colStatus && (
              <form
                onSubmit={(e) => handleQuickAddSubmit(e, colStatus)}
                className="mb-2 rounded-xl border border-[var(--accent)]/40 bg-[var(--bg-elevated)] p-2 shadow-[var(--shadow-card)]"
              >
                <Input
                  autoFocus
                  placeholder="Task title… (Enter to save)"
                  value={quickAddTitle}
                  onChange={(e) => setQuickAddTitle(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Escape') {
                      setQuickAddStatus(null);
                      setQuickAddTitle('');
                    }
                  }}
                  className="h-7 text-[12.5px]"
                />
                <div className="mt-1.5 flex justify-end gap-1">
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    onClick={() => setQuickAddStatus(null)}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="submit"
                    size="sm"
                    disabled={!quickAddTitle.trim() || createTask.isPending}
                  >
                    Add
                  </Button>
                </div>
              </form>
            )}

            {/* Cards */}
            <div className="flex flex-1 flex-col gap-2 overflow-y-auto pr-0.5">
              {colTasks.map((task) => {
                const isSelected =
                  selectedTaskRef === task.readable_id ||
                  selectedTaskRef === task.id;
                const deferred = isTaskDeferred(task);
                const overdue = isTaskOverdue(task);
                const subtaskCount = task.subtasks?.length ?? 0;
                const doneSubtasks =
                  task.subtasks?.filter((s) => s.status === 'done').length ?? 0;

                return (
                  <div
                    key={task.id}
                    draggable
                    onDragStart={(e) => {
                      setDraggingId(task.id);
                      e.dataTransfer.effectAllowed = 'move';
                      e.dataTransfer.setData('text/plain', task.id);
                    }}
                    onDragEnd={() => {
                      setDraggingId(null);
                      setDragOverColumn(null);
                      setDragOverTaskId(null);
                    }}
                    onDragOver={(e) => {
                      e.preventDefault();
                      e.stopPropagation();
                      setDragOverColumn(colStatus);
                      setDragOverTaskId(task.id);
                    }}
                    onDrop={(e) => {
                      e.preventDefault();
                      e.stopPropagation();
                      handleDropOnColumn(colStatus, task.id);
                    }}
                    onClick={() => onSelectTask(task.readable_id)}
                    className={cn(
                      'group relative flex flex-col gap-2 rounded-xl bg-[var(--bg-elevated)] p-3 text-left shadow-[var(--shadow-card)] transition-all duration-150 hover:shadow-md cursor-pointer',
                      isSelected &&
                        'ring-2 ring-[var(--accent)]',
                      draggingId === task.id && 'opacity-40',
                      dragOverTaskId === task.id &&
                        draggingId !== task.id &&
                        'border-t-2 border-t-[var(--accent)]'
                    )}
                  >
                    {/* Top row: ID, badges, quick complete */}
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-1.5 min-w-0">
                        <span className="font-mono-id text-[11px] font-medium text-[var(--text-tertiary)]">
                          {task.readable_id}
                        </span>
                        <PriorityBadge priority={task.priority} compact />
                      </div>

                      <button
                        type="button"
                        onClick={(e) => {
                          e.stopPropagation();
                          if (task.status === 'done') {
                            reopenTask.mutate({
                              ref: task.id,
                              version: task.version,
                              status: 'todo',
                            });
                          } else {
                            completeTask.mutate({
                              ref: task.id,
                              version: task.version,
                            });
                          }
                        }}
                        title={
                          task.status === 'done'
                            ? 'Reopen task'
                            : 'Mark as done'
                        }
                        className={cn(
                          'flex h-5 w-5 shrink-0 items-center justify-center rounded-full border transition-all cursor-pointer',
                          task.status === 'done'
                            ? 'border-[#248A3D] bg-[#248A3D] text-white dark:border-[#30D158] dark:bg-[#30D158]'
                            : 'border-[var(--border-strong)] text-transparent opacity-0 group-hover:opacity-100 hover:border-[var(--accent)] hover:text-[var(--accent)]'
                        )}
                      >
                        <Check className="h-3 w-3 stroke-[2.5]" />
                      </button>
                    </div>

                    {/* Title */}
                    <div
                      className={cn(
                        'text-[13.5px] font-medium leading-snug text-[var(--text-primary)] line-clamp-2',
                        task.status === 'done' &&
                          'line-through text-[var(--text-secondary)]'
                      )}
                    >
                      {task.title}
                    </div>

                    {/* Status Pills: Blocked / Deferred / Labels */}
                    {(task.is_blocked ||
                      deferred ||
                      (task.labels && task.labels.length > 0)) && (
                      <div className="flex flex-wrap items-center gap-1">
                        {task.is_blocked && <BlockedBadge />}
                        {deferred && <DeferredBadge />}
                        {task.labels?.slice(0, 3).map((lbl) => (
                          <LabelChip key={lbl.id} label={lbl} />
                        ))}
                        {task.labels && task.labels.length > 3 && (
                          <span className="text-[10px] text-[var(--text-tertiary)]">
                            +{task.labels.length - 3}
                          </span>
                        )}
                      </div>
                    )}

                    {/* Footer: Due date, subtasks, assignee */}
                    <div className="flex items-center justify-between gap-2 pt-0.5">
                      <div className="flex items-center gap-2 text-[11px] tabular-nums text-[var(--text-tertiary)]">
                        {task.due_at && (
                          <span
                            className={cn(
                              'inline-flex items-center gap-1',
                              overdue &&
                                'font-semibold text-[var(--danger)]'
                            )}
                          >
                            <Calendar className="h-3 w-3" />
                            {formatShortDate(task.due_at)}
                          </span>
                        )}
                        {subtaskCount > 0 && (
                          <span className="inline-flex items-center gap-1">
                            <GitBranch className="h-3 w-3" />
                            {doneSubtasks}/{subtaskCount}
                          </span>
                        )}
                      </div>

                      {task.assignee_actor && (
                        <ActorChip
                          actor={task.assignee_actor}
                          size="xs"
                          showVia
                        />
                      )}
                    </div>
                  </div>
                );
              })}

              {colTasks.length === 0 && quickAddStatus !== colStatus && (
                <div className="flex h-20 items-center justify-center rounded-xl border border-dashed border-[var(--border-hairline)] text-[12px] text-[var(--text-tertiary)]">
                  No tasks
                </div>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}
