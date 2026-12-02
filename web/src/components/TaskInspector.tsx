import { useEffect, useMemo, useRef, useState } from 'react';
import {
  Bot,
  Check,
  ChevronDown,
  CornerDownRight,
  ExternalLink,
  GitBranch,
  Link2,
  Loader2,
  Maximize2,
  MessageSquare,
  Pencil,
  Plus,
  Search,
  Send,
  Trash2,
  X,
} from 'lucide-react';
import { ApiError } from '@/lib/api';
import {
  useActors,
  useCommentMutations,
  useCompleteTask,
  useCreateTask,
  useDeleteTask,
  useExternalRefsMutation,
  useLabels,
  usePatchTask,
  useReopenTask,
  useTaskDependenciesMutation,
  useTaskDetail,
  useTaskEvents,
  useTaskLabelsMutation,
  useTasksQuery,
  useTaskWait,
} from '@/lib/queries';
import type { EventView, TaskStatus, TaskView } from '@/lib/types';
import {
  cn,
  datetimeLocalToMs,
  describeActivityEvent,
  formatActorLabel,
  formatRelativeTime,
  getInitials,
  isTaskDeferred,
  msToDatetimeLocal,
  parseEventPayload,
  PRIORITY_META,
  STATUS_META,
  TASK_STATUSES,
} from '@/lib/utils';
import { MarkdownRenderer } from './MarkdownRenderer';
import {
  ActorChip,
  BlockedBadge,
  DeferredBadge,
  LabelChip,
  StatusIcon,
} from './StatusIcon';
import { Button } from './ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from './ui/dialog';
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
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetTitle,
} from './ui/sheet';
import { Textarea } from './ui/textarea';
import { toast } from './ui/toast';

interface TaskInspectorProps {
  taskRef: string | null;
  onClose: () => void;
  onSelectTask: (ref: string) => void;
}

export function TaskInspector({
  taskRef,
  onClose,
  onSelectTask,
}: TaskInspectorProps) {
  const {
    data: task,
    isLoading,
    isError,
    error,
  } = useTaskDetail(taskRef, [
    'labels',
    'dependencies',
    'external_refs',
    'subtasks',
  ]);
  const { data: events = [] } = useTaskEvents(taskRef);
  const { data: actors = [] } = useActors();
  const { data: allLabels = [] } = useLabels();
  const projectTasksQuery = useMemo(
    () => ({
      project_id: task?.project_id ?? '',
      include_closed: true,
      include_deferred: true,
      limit: 200,
    }),
    [task?.project_id]
  );
  const { data: projectTasksData } = useTasksQuery(projectTasksQuery, {
    enabled: Boolean(task?.project_id),
  });
  const projectTasks = projectTasksData?.tasks ?? [];

  // Live /wait sync while inspector is open
  useTaskWait(taskRef, task?.last_event_id);

  const patchTask = usePatchTask();
  const completeTask = useCompleteTask();
  const reopenTask = useReopenTask();
  const deleteTask = useDeleteTask();
  const createTask = useCreateTask();

  const effectiveRef = task?.id || taskRef || '';
  const { addLabels, removeLabel } = useTaskLabelsMutation(effectiveRef);
  const { addDep, removeDep } = useTaskDependenciesMutation(effectiveRef);
  const { upsertRef, deleteRef } = useExternalRefsMutation(effectiveRef);
  const { addComment, patchComment, deleteComment } =
    useCommentMutations(effectiveRef);

  // Local editable drafts
  const [titleDraft, setTitleDraft] = useState('');
  const [descDraft, setDescDraft] = useState('');
  const [startDraft, setStartDraft] = useState('');
  const [dueDraft, setDueDraft] = useState('');
  const [editingTitle, setEditingTitle] = useState(false);
  const [editingDesc, setEditingDesc] = useState(false);
  const [descModalOpen, setDescModalOpen] = useState(false);
  const [descModalMode, setDescModalMode] = useState<'preview' | 'edit'>(
    'preview'
  );
  const [editingStart, setEditingStart] = useState(false);
  const [editingDue, setEditingDue] = useState(false);
  const [parentPopoverOpen, setParentPopoverOpen] = useState(false);
  const [parentSearch, setParentSearch] = useState('');

  // Subtask quick add
  const [addingSubtask, setAddingSubtask] = useState(false);
  const [subtaskTitle, setSubtaskTitle] = useState('');

  // Dependency quick add
  const [addingDep, setAddingDep] = useState(false);
  const [depRefInput, setDepRefInput] = useState('');
  const [depError, setDepError] = useState<string | null>(null);

  // External Ref quick add
  const [addingExtRef, setAddingExtRef] = useState(false);
  const [extProvider, setExtProvider] = useState('github');
  const [extId, setExtId] = useState('');
  const [extUrl, setExtUrl] = useState('');

  // Label quick add
  const [newLabelName, setNewLabelName] = useState('');

  // Timeline & Comments
  const [timelineFilter, setTimelineFilter] = useState<
    'all' | 'comments' | 'activity'
  >('all');
  const [commentDraft, setCommentDraft] = useState('');
  const [replyToEvent, setReplyToEvent] = useState<EventView | null>(null);
  const [editingEventId, setEditingEventId] = useState<number | null>(null);
  const [editingCommentBody, setEditingCommentBody] = useState('');

  const seededTaskIdRef = useRef<string | null>(null);

  useEffect(() => {
    if (!task) return;
    const taskChanged = seededTaskIdRef.current !== task.id;
    seededTaskIdRef.current = task.id;
    if (taskChanged || !editingTitle) setTitleDraft(task.title);
    if (taskChanged || (!editingDesc && !(descModalOpen && descModalMode === 'edit'))) {
      setDescDraft(task.description);
    }
    if (taskChanged || !editingStart) {
      setStartDraft(msToDatetimeLocal(task.start_at));
    }
    if (taskChanged || !editingDue) {
      setDueDraft(msToDatetimeLocal(task.due_at));
    }
    // Intentionally task-scoped: focus flags are read from the current render so a
    // live /wait refresh never clobbers an in-progress edit.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [
    task?.id,
    task?.version,
    task?.title,
    task?.description,
    task?.parent_task_id,
    task?.start_at,
    task?.due_at,
  ]);

  useEffect(() => {
    setDepError(null);
    setReplyToEvent(null);
    setEditingEventId(null);
    setAddingSubtask(false);
    setAddingDep(false);
    setAddingExtRef(false);
    setEditingDesc(false);
    setDescModalOpen(false);
    setParentPopoverOpen(false);
    setParentSearch('');
  }, [taskRef]);

  const subtasks = useMemo(() => {
    if (!task) return [];
    if (task.subtasks && task.subtasks.length > 0) return task.subtasks;
    return projectTasks.filter((t) => t.parent_task_id === task.id);
  }, [task, projectTasks]);

  const parentFromList = useMemo(
    () =>
      task?.parent_task_id
        ? projectTasks.find((t) => t.id === task.parent_task_id)
        : undefined,
    [projectTasks, task?.parent_task_id]
  );

  const { data: parentFallback } = useTaskDetail(
    task?.parent_task_id && !parentFromList ? task.parent_task_id : null,
    []
  );
  const resolvedParent = parentFromList ?? parentFallback;

  const parentCandidates = useMemo(() => {
    if (!task) return [];
    const directChildIds = new Set<string>(subtasks.map((s) => s.id));
    for (const t of projectTasks) {
      if (t.parent_task_id === task.id) directChildIds.add(t.id);
    }
    const q = parentSearch.trim().toLowerCase();
    return projectTasks.filter((candidate) => {
      if (candidate.id === task.id) return false;
      if (directChildIds.has(candidate.id)) return false;
      if (!q) return true;
      return (
        candidate.readable_id.toLowerCase().includes(q) ||
        candidate.title.toLowerCase().includes(q)
      );
    });
  }, [task, projectTasks, subtasks, parentSearch]);

  const filteredEvents = useMemo(() => {
    if (timelineFilter === 'comments') {
      return events.filter((e) => e.category === 'comment');
    }
    if (timelineFilter === 'activity') {
      return events.filter((e) => e.category !== 'comment');
    }
    return events;
  }, [events, timelineFilter]);

  const eventMap = useMemo(() => {
    const m = new Map<number, EventView>();
    for (const ev of events) m.set(ev.id, ev);
    return m;
  }, [events]);

  const saveTitle = () => {
    if (!task) return;
    const trimmed = titleDraft.trim();
    if (!trimmed) {
      setTitleDraft(task.title);
      return;
    }
    if (trimmed !== task.title) {
      patchTask.mutate({
        ref: task.id,
        version: task.version,
        input: { title: trimmed },
      });
    }
  };

  const saveDescription = () => {
    if (!task) return;
    if (descDraft !== task.description) {
      patchTask.mutate({
        ref: task.id,
        version: task.version,
        input: { description: descDraft },
      });
    }
  };

  const commitStart = () => {
    if (!task) return;
    const next = datetimeLocalToMs(startDraft);
    if (next !== task.start_at) {
      patchTask.mutate({
        ref: task.id,
        version: task.version,
        input: { start_at: next },
      });
    }
  };

  const commitDue = () => {
    if (!task) return;
    const next = datetimeLocalToMs(dueDraft);
    if (next !== task.due_at) {
      patchTask.mutate({
        ref: task.id,
        version: task.version,
        input: { due_at: next },
      });
    }
  };

  const handleAddSubtask = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!task || !subtaskTitle.trim()) return;
    await createTask.mutateAsync({
      project_id: task.project_id,
      parent_task_id: task.id,
      title: subtaskTitle.trim(),
      status: 'todo',
      priority: task.priority,
    });
    setSubtaskTitle('');
    setAddingSubtask(false);
  };

  const handleAddDependency = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!depRefInput.trim()) return;
    setDepError(null);
    try {
      await addDep.mutateAsync(depRefInput.trim());
      setDepRefInput('');
      setAddingDep(false);
    } catch (err) {
      if (err instanceof ApiError) {
        setDepError(err.detail || err.title);
      }
    }
  };

  const handleAddExternalRef = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!task || !extProvider.trim() || !extId.trim()) return;
    await upsertRef.mutateAsync({
      entity_type: 'task',
      entity_id: task.id,
      provider: extProvider.trim(),
      external_id: extId.trim(),
      external_url: extUrl.trim() || null,
    });
    setExtId('');
    setExtUrl('');
    setAddingExtRef(false);
  };

  const handleSendComment = async () => {
    const body = commentDraft.trim();
    if (!body || !task) return;
    await addComment.mutateAsync({
      body,
      parentEventId: replyToEvent?.id ?? null,
    });
    setCommentDraft('');
    setReplyToEvent(null);
  };

  const deferred = task ? isTaskDeferred(task) : false;

  return (
    <Sheet
      open={Boolean(taskRef)}
      onOpenChange={(open) => !open && !descModalOpen && onClose()}
    >
      <SheetContent>
        <SheetTitle className="sr-only">
          {task ? `${task.readable_id} ${task.title}` : 'Task Inspector'}
        </SheetTitle>
        <SheetDescription className="sr-only">
          Task details, metadata, dependencies, external links, and activity
        </SheetDescription>

        {/* Top Bar */}
        <div className="flex h-13 shrink-0 items-center justify-between border-b border-[var(--border-hairline)] px-4">
          <div className="flex items-center gap-2">
            <span className="font-mono-id text-[13px] font-semibold text-[var(--text-primary)]">
              {task?.readable_id ?? taskRef}
            </span>
            {task && (
              <span className="font-mono-id rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--text-tertiary)]">
                v{task.version}
              </span>
            )}
            <span
              className="inline-flex items-center gap-1 rounded-full bg-[var(--success-soft)] px-2 py-0.5 text-[10px] font-medium text-[var(--success)]"
              title="Live event sync via POST /wait"
            >
              <span className="h-1.5 w-1.5 rounded-full bg-current" />
              Live
            </span>
          </div>

          <div className="flex items-center gap-1">
            {task && (
              <>
                <Button
                  size="sm"
                  variant={task.status === 'done' ? 'secondary' : 'outline'}
                  onClick={() =>
                    task.status === 'done'
                      ? reopenTask.mutate({
                          ref: task.id,
                          version: task.version,
                          status: 'todo',
                        })
                      : completeTask.mutate({
                          ref: task.id,
                          version: task.version,
                        })
                  }
                >
                  <Check className="h-3.5 w-3.5" />
                  {task.status === 'done' ? 'Reopen' : 'Complete'}
                </Button>
                <Button
                  size="icon"
                  variant="ghost"
                  onClick={() => {
                    deleteTask.mutate(
                      { ref: task.id, version: task.version },
                      { onSuccess: onClose }
                    );
                  }}
                  title="Move to Trash"
                  className="text-[var(--text-tertiary)] hover:text-[var(--danger)]"
                >
                  <Trash2 className="h-4 w-4" />
                </Button>
              </>
            )}
            <Button
              size="icon"
              variant="ghost"
              onClick={onClose}
              aria-label="Close inspector"
            >
              <X className="h-4 w-4" />
            </Button>
          </div>
        </div>

        {/* Body */}
        {isLoading && !task ? (
          <div className="flex flex-1 items-center justify-center text-[13px] text-[var(--text-secondary)]">
            <Loader2 className="mr-2 h-4 w-4 animate-spin" />
            Loading task…
          </div>
        ) : isError || !task ? (
          <div className="p-6 text-[13px] text-[var(--danger)]">
            Failed to load task:{' '}
            {error instanceof Error ? error.message : 'Not found'}
          </div>
        ) : (
          <div className="flex flex-1 flex-col overflow-y-auto">
            <div className="flex flex-col gap-5 p-5">
              {/* Status Badges */}
              {(task.is_blocked || deferred) && (
                <div className="flex items-center gap-1.5">
                  {task.is_blocked && <BlockedBadge />}
                  {deferred && <DeferredBadge />}
                </div>
              )}

              {/* Title & Description */}
              <div className="flex flex-col gap-2">
                <input
                  value={titleDraft}
                  onChange={(e) => setTitleDraft(e.target.value)}
                  onFocus={() => setEditingTitle(true)}
                  onBlur={() => {
                    setEditingTitle(false);
                    saveTitle();
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.currentTarget.blur();
                    }
                  }}
                  className="w-full bg-transparent text-[18px] font-semibold tracking-tight text-[var(--text-primary)] outline-none placeholder:text-[var(--text-tertiary)] focus:rounded-lg focus:bg-[var(--bg-subtle)]/40 focus:px-2 focus:-mx-2 py-0.5 transition-all"
                  placeholder="Task title"
                />

                <div className="flex flex-col gap-1.5">
                  <div className="flex items-center justify-between">
                    <span className="text-[11px] font-medium text-[var(--text-tertiary)]">
                      Description
                    </span>
                    <div className="flex items-center gap-1">
                      {editingDesc ? (
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="h-6 px-2 text-[11px]"
                          onMouseDown={(e) => e.preventDefault()}
                          onClick={() => {
                            saveDescription();
                            setEditingDesc(false);
                          }}
                        >
                          Done
                        </Button>
                      ) : (
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="h-6 px-1.5 text-[11px] text-[var(--text-tertiary)] hover:text-[var(--text-primary)]"
                          onClick={() => setEditingDesc(true)}
                          title="Edit description"
                        >
                          <Pencil className="h-3 w-3" />
                          Edit
                        </Button>
                      )}
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        className="h-6 px-1.5 text-[11px] text-[var(--text-tertiary)] hover:text-[var(--text-primary)]"
                        onClick={() => {
                          setDescModalMode('preview');
                          setDescModalOpen(true);
                        }}
                        title="Expand description"
                      >
                        <Maximize2 className="h-3 w-3" />
                        Expand
                      </Button>
                    </div>
                  </div>

                  {editingDesc ? (
                    <Textarea
                      autoFocus
                      value={descDraft}
                      onChange={(e) => setDescDraft(e.target.value)}
                      onBlur={() => {
                        setEditingDesc(false);
                        saveDescription();
                      }}
                      onKeyDown={(e) => {
                        if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                          e.currentTarget.blur();
                        } else if (e.key === 'Escape') {
                          setDescDraft(task.description);
                          setEditingDesc(false);
                        }
                      }}
                      placeholder="Add description… (Markdown supported · ⌘↵ or blur to save)"
                      rows={5}
                      className="border-[var(--accent)] bg-[var(--bg-elevated)] font-mono-id text-[12.5px] leading-relaxed"
                    />
                  ) : (
                    <div
                      role="button"
                      tabIndex={0}
                      onClick={(e) => {
                        if ((e.target as HTMLElement).closest('a')) return;
                        setEditingDesc(true);
                      }}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' || e.key === ' ') {
                          e.preventDefault();
                          setEditingDesc(true);
                        }
                      }}
                      className="max-h-60 overflow-y-auto rounded-xl border border-transparent bg-black/[0.02] px-3 py-2.5 text-left transition-colors hover:border-[var(--border-hairline)] hover:bg-black/[0.035] dark:bg-white/[0.025] dark:hover:bg-white/[0.04] cursor-text"
                    >
                      {task.description.trim() ? (
                        <MarkdownRenderer content={task.description} />
                      ) : (
                        <p className="text-[12.5px] text-[var(--text-tertiary)]">
                          Add description… (click to edit, supports Markdown)
                        </p>
                      )}
                    </div>
                  )}
                </div>
              </div>

              {/* 2-Column Metadata Inspector */}
              <div className="grid grid-cols-2 gap-x-4 gap-y-3 rounded-2xl border border-[var(--border-hairline)] bg-black/[0.015] p-3.5 dark:bg-white/[0.02]">
                <div>
                  <div className="mb-1 text-[11px] font-medium text-[var(--text-tertiary)]">
                    Status
                  </div>
                  <Select
                    value={task.status}
                    onValueChange={(v) =>
                      patchTask.mutate({
                        ref: task.id,
                        version: task.version,
                        input: { status: v as TaskStatus },
                      })
                    }
                  >
                    <SelectTrigger className="h-7 text-[12px]">
                      <div className="flex items-center gap-1.5">
                        <StatusIcon status={task.status} className="h-3.5 w-3.5" />
                        <span>{STATUS_META[task.status].label}</span>
                      </div>
                    </SelectTrigger>
                    <SelectContent>
                      {TASK_STATUSES.map((s) => (
                        <SelectItem key={s} value={s}>
                          {STATUS_META[s].label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                <div>
                  <div className="mb-1 text-[11px] font-medium text-[var(--text-tertiary)]">
                    Priority
                  </div>
                  <Select
                    value={String(task.priority)}
                    onValueChange={(v) =>
                      patchTask.mutate({
                        ref: task.id,
                        version: task.version,
                        input: { priority: Number(v) },
                      })
                    }
                  >
                    <SelectTrigger className="h-7 text-[12px]">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {[0, 1, 2, 3, 4].map((p) => (
                        <SelectItem key={p} value={String(p)}>
                          {PRIORITY_META[p].short} · {PRIORITY_META[p].label}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                <div>
                  <div className="mb-1 text-[11px] font-medium text-[var(--text-tertiary)]">
                    Assignee
                  </div>
                  <Select
                    value={task.assignee_id ?? 'unassigned'}
                    onValueChange={(v) =>
                      patchTask.mutate({
                        ref: task.id,
                        version: task.version,
                        input: {
                          assignee_id: v === 'unassigned' ? null : v,
                        },
                      })
                    }
                  >
                    <SelectTrigger className="h-7 text-[12px]">
                      <ActorChip actor={task.assignee_actor} size="xs" showVia />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="unassigned">Unassigned</SelectItem>
                      {actors.map((a) => (
                        <SelectItem key={a.id} value={a.id}>
                          {a.display_name} (@{a.handle})
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </div>

                <div className="min-w-0">
                  <div className="mb-1 flex items-center justify-between text-[11px] font-medium text-[var(--text-tertiary)]">
                    <span>Parent Task</span>
                    {task.parent_task_id && (
                      <div className="flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => setParentPopoverOpen(true)}
                          className="text-[var(--accent)] hover:underline cursor-pointer"
                        >
                          Change
                        </button>
                        <button
                          type="button"
                          onClick={() =>
                            patchTask.mutate({
                              ref: task.id,
                              version: task.version,
                              input: { parent_task_id: null },
                            })
                          }
                          className="text-[var(--text-tertiary)] hover:text-[var(--danger)] cursor-pointer"
                          title="Clear parent"
                          aria-label="Clear parent"
                        >
                          <X className="h-3 w-3" />
                        </button>
                      </div>
                    )}
                  </div>

                  <Popover
                    open={parentPopoverOpen}
                    onOpenChange={(open) => {
                      setParentPopoverOpen(open);
                      if (!open) setParentSearch('');
                    }}
                  >
                    {task.parent_task_id ? (
                      <div className="flex h-7 items-center gap-1 min-w-0">
                        {resolvedParent ? (
                          <button
                            type="button"
                            onClick={() =>
                              onSelectTask(resolvedParent.readable_id)
                            }
                            className="flex min-w-0 flex-1 items-center gap-1.5 rounded-md px-1 py-0.5 -mx-1 text-left hover:bg-black/[0.04] dark:hover:bg-white/[0.06] cursor-pointer"
                            title={`${resolvedParent.readable_id} ${resolvedParent.title}`}
                          >
                            <span className="font-mono-id shrink-0 rounded bg-[var(--accent-soft)] px-1.5 py-0.5 text-[10.5px] font-semibold text-[var(--accent)]">
                              {resolvedParent.readable_id}
                            </span>
                            <span className="truncate text-[12px] font-medium text-[var(--text-primary)]">
                              {resolvedParent.title}
                            </span>
                          </button>
                        ) : (
                          <span className="text-[12px] text-[var(--text-tertiary)]">
                            Loading parent…
                          </span>
                        )}
                        <PopoverTrigger asChild>
                          <button
                            type="button"
                            className="shrink-0 rounded p-0.5 text-[var(--text-tertiary)] hover:bg-black/[0.05] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.08] cursor-pointer"
                            aria-label="Select parent task"
                            title="Select parent task"
                          >
                            <ChevronDown className="h-3.5 w-3.5" />
                          </button>
                        </PopoverTrigger>
                      </div>
                    ) : (
                      <PopoverTrigger asChild>
                        <button
                          type="button"
                          className="flex h-7 w-full items-center justify-between rounded-lg border border-[var(--border-hairline)] bg-[var(--bg-elevated)] px-2.5 text-[12px] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] cursor-pointer"
                        >
                          <span className="truncate">None (No Parent)</span>
                          <ChevronDown className="h-3.5 w-3.5 shrink-0 opacity-60" />
                        </button>
                      </PopoverTrigger>
                    )}

                    <PopoverContent align="start" className="w-80 p-2">
                      <div className="relative mb-2">
                        <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-tertiary)]" />
                        <Input
                          autoFocus
                          placeholder="Search tasks by ID or title…"
                          value={parentSearch}
                          onChange={(e) => setParentSearch(e.target.value)}
                          className="h-7.5 pl-8 text-[12px]"
                        />
                      </div>
                      <div className="flex max-h-56 flex-col gap-0.5 overflow-y-auto">
                        <button
                          type="button"
                          onClick={() => {
                            if (task.parent_task_id !== null) {
                              patchTask.mutate({
                                ref: task.id,
                                version: task.version,
                                input: { parent_task_id: null },
                              });
                            }
                            setParentPopoverOpen(false);
                          }}
                          className={cn(
                            'flex items-center justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-[12px] hover:bg-black/[0.05] dark:hover:bg-white/[0.07] cursor-pointer',
                            !task.parent_task_id &&
                              'bg-[var(--accent-soft)]/60 font-medium text-[var(--accent)]'
                          )}
                        >
                          <span>None (No Parent)</span>
                          {!task.parent_task_id && (
                            <Check className="h-3.5 w-3.5 shrink-0" />
                          )}
                        </button>

                        {parentCandidates.length === 0 ? (
                          <div className="px-2 py-3 text-center text-[11.5px] text-[var(--text-tertiary)]">
                            No matching tasks
                          </div>
                        ) : (
                          parentCandidates.map((candidate) => {
                            const active =
                              candidate.id === task.parent_task_id;
                            return (
                              <button
                                key={candidate.id}
                                type="button"
                                onClick={() => {
                                  if (candidate.id !== task.parent_task_id) {
                                    patchTask.mutate({
                                      ref: task.id,
                                      version: task.version,
                                      input: { parent_task_id: candidate.id },
                                    });
                                  }
                                  setParentPopoverOpen(false);
                                }}
                                className={cn(
                                  'flex items-center gap-2 rounded-lg px-2 py-1.5 text-left text-[12px] hover:bg-black/[0.05] dark:hover:bg-white/[0.07] cursor-pointer',
                                  active &&
                                    'bg-[var(--accent-soft)]/60 font-medium text-[var(--accent)]'
                                )}
                              >
                                <StatusIcon
                                  status={candidate.status}
                                  className="h-3.5 w-3.5 shrink-0"
                                />
                                <span className="font-mono-id shrink-0 text-[11px] text-[var(--text-tertiary)]">
                                  {candidate.readable_id}
                                </span>
                                <span className="min-w-0 flex-1 truncate">
                                  {candidate.title}
                                </span>
                                {active && (
                                  <Check className="h-3.5 w-3.5 shrink-0" />
                                )}
                              </button>
                            );
                          })
                        )}
                      </div>
                    </PopoverContent>
                  </Popover>
                </div>

                <div>
                  <div className="mb-1 flex items-center justify-between text-[11px] font-medium text-[var(--text-tertiary)]">
                    <span>Start / Defer Until</span>
                    {task.start_at && (
                      <button
                        type="button"
                        onClick={() => {
                          setStartDraft('');
                          patchTask.mutate({
                            ref: task.id,
                            version: task.version,
                            input: { start_at: null },
                          });
                        }}
                        className="text-[10px] text-[var(--text-tertiary)] hover:text-[var(--danger)] cursor-pointer"
                      >
                        Clear
                      </button>
                    )}
                  </div>
                  <Input
                    type="datetime-local"
                    value={startDraft}
                    onFocus={() => setEditingStart(true)}
                    onChange={(e) => setStartDraft(e.target.value)}
                    onBlur={() => {
                      setEditingStart(false);
                      commitStart();
                    }}
                    className="h-7 text-[11.5px] tabular-nums"
                  />
                </div>

                <div>
                  <div className="mb-1 flex items-center justify-between text-[11px] font-medium text-[var(--text-tertiary)]">
                    <span>Due Date</span>
                    {task.due_at && (
                      <button
                        type="button"
                        onClick={() => {
                          setDueDraft('');
                          patchTask.mutate({
                            ref: task.id,
                            version: task.version,
                            input: { due_at: null },
                          });
                        }}
                        className="text-[10px] text-[var(--text-tertiary)] hover:text-[var(--danger)] cursor-pointer"
                      >
                        Clear
                      </button>
                    )}
                  </div>
                  <Input
                    type="datetime-local"
                    value={dueDraft}
                    onFocus={() => setEditingDue(true)}
                    onChange={(e) => setDueDraft(e.target.value)}
                    onBlur={() => {
                      setEditingDue(false);
                      commitDue();
                    }}
                    className="h-7 text-[11.5px] tabular-nums"
                  />
                </div>

                {/* Labels */}
                <div className="col-span-2">
                  <div className="mb-1.5 text-[11px] font-medium text-[var(--text-tertiary)]">
                    Labels
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    {task.labels?.map((lbl) => (
                      <LabelChip
                        key={lbl.id}
                        label={lbl}
                        onRemove={() => removeLabel.mutate(lbl.name)}
                      />
                    ))}

                    <Popover>
                      <PopoverTrigger asChild>
                        <button
                          type="button"
                          className="inline-flex items-center gap-1 rounded-full border border-dashed border-[var(--border-strong)] px-2 py-0.5 text-[11px] text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer"
                        >
                          <Plus className="h-3 w-3" />
                          Add Label
                        </button>
                      </PopoverTrigger>
                      <PopoverContent align="start" className="w-60 p-2.5">
                        <form
                          onSubmit={(e) => {
                            e.preventDefault();
                            if (!newLabelName.trim()) return;
                            addLabels.mutate([newLabelName.trim()]);
                            setNewLabelName('');
                          }}
                          className="mb-2 flex gap-1"
                        >
                          <Input
                            placeholder="Label name…"
                            value={newLabelName}
                            onChange={(e) => setNewLabelName(e.target.value)}
                            className="h-7 text-[12px]"
                          />
                          <Button type="submit" size="sm" className="h-7">
                            Add
                          </Button>
                        </form>
                        <div className="flex flex-col gap-0.5 max-h-40 overflow-y-auto">
                          {allLabels
                            .filter(
                              (l) => !task.labels?.some((tl) => tl.id === l.id)
                            )
                            .map((lbl) => (
                              <button
                                key={lbl.id}
                                type="button"
                                onClick={() => addLabels.mutate([lbl.name])}
                                className="flex items-center gap-2 rounded-md px-2 py-1 text-left text-[12px] hover:bg-black/[0.05] dark:hover:bg-white/[0.07] cursor-pointer"
                              >
                                <span
                                  className="h-2 w-2 rounded-full"
                                  style={{
                                    backgroundColor: lbl.color || '#6E6E73',
                                  }}
                                />
                                <span>{lbl.name}</span>
                              </button>
                            ))}
                        </div>
                      </PopoverContent>
                    </Popover>
                  </div>
                </div>
              </div>

              {/* Subtasks */}
              <div>
                <div className="mb-2 flex items-center justify-between">
                  <div className="flex items-center gap-1.5 text-[12px] font-semibold text-[var(--text-primary)]">
                    <GitBranch className="h-3.5 w-3.5 text-[var(--text-tertiary)]" />
                    <span>Subtasks</span>
                    <span className="tabular-nums text-[var(--text-tertiary)]">
                      {subtasks.length}
                    </span>
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => setAddingSubtask((v) => !v)}
                  >
                    <Plus className="h-3.5 w-3.5" />
                    Add Subtask
                  </Button>
                </div>

                {addingSubtask && (
                  <form
                    onSubmit={handleAddSubtask}
                    className="mb-2 flex gap-1.5"
                  >
                    <Input
                      autoFocus
                      placeholder="Subtask title…"
                      value={subtaskTitle}
                      onChange={(e) => setSubtaskTitle(e.target.value)}
                      className="h-7 text-[12px]"
                    />
                    <Button
                      type="submit"
                      size="sm"
                      className="h-7"
                      disabled={!subtaskTitle.trim() || createTask.isPending}
                    >
                      Add
                    </Button>
                  </form>
                )}

                {subtasks.length > 0 ? (
                  <div className="flex flex-col divide-y divide-[var(--border-hairline)] rounded-xl border border-[var(--border-hairline)]">
                    {subtasks.map((sub) => {
                      const assignee = sub.assignee_actor;
                      const isAgent = Boolean(
                        assignee?.profile || assignee?.via
                      );
                      return (
                        <button
                          key={sub.id}
                          type="button"
                          onClick={() => onSelectTask(sub.readable_id)}
                          className="flex items-center gap-2 px-3 py-2 text-left hover:bg-black/[0.025] dark:hover:bg-white/[0.03] cursor-pointer"
                        >
                          <StatusIcon
                            status={sub.status}
                            className="h-3.5 w-3.5 shrink-0"
                          />
                          <span className="font-mono-id shrink-0 text-[11px] text-[var(--text-tertiary)]">
                            {sub.readable_id}
                          </span>
                          <span
                            className={cn(
                              'min-w-0 flex-1 truncate text-[12.5px] font-medium text-[var(--text-primary)]',
                              sub.status === 'done' &&
                                'line-through text-[var(--text-secondary)]'
                            )}
                          >
                            {sub.title}
                          </span>
                          {assignee && (
                            <span
                              title={formatActorLabel(assignee)}
                              className="ml-auto shrink-0"
                            >
                              {assignee.avatar_url ? (
                                <img
                                  src={assignee.avatar_url}
                                  alt={assignee.display_name}
                                  className="h-5 w-5 rounded-full object-cover"
                                />
                              ) : (
                                <span
                                  className={cn(
                                    'inline-flex h-5 w-5 items-center justify-center rounded-full text-[9.5px] font-semibold',
                                    isAgent
                                      ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                                      : 'bg-black/8 dark:bg-white/12 text-[var(--text-secondary)]'
                                  )}
                                >
                                  {isAgent ? (
                                    <Bot className="h-3 w-3" />
                                  ) : (
                                    getInitials(
                                      assignee.display_name || assignee.handle
                                    )
                                  )}
                                </span>
                              )}
                            </span>
                          )}
                        </button>
                      );
                    })}
                  </div>
                ) : (
                  !addingSubtask && (
                    <p className="text-[12px] text-[var(--text-tertiary)]">
                      No subtasks yet
                    </p>
                  )
                )}
              </div>

              {/* Dependencies */}
              <div>
                <div className="mb-2 flex items-center justify-between">
                  <span className="text-[12px] font-semibold text-[var(--text-primary)]">
                    Dependencies
                  </span>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => {
                      setAddingDep((v) => !v);
                      setDepError(null);
                    }}
                  >
                    <Plus className="h-3.5 w-3.5" />
                    Add Dependency
                  </Button>
                </div>

                {addingDep && (
                  <form
                    onSubmit={handleAddDependency}
                    className="mb-2 flex flex-col gap-1"
                  >
                    <div className="flex gap-1.5">
                      <Input
                        autoFocus
                        placeholder="Blocker ref (e.g. TASK-12)"
                        value={depRefInput}
                        onChange={(e) => setDepRefInput(e.target.value)}
                        className="h-7 text-[12px]"
                      />
                      <Button
                        type="submit"
                        size="sm"
                        className="h-7"
                        disabled={!depRefInput.trim() || addDep.isPending}
                      >
                        Link
                      </Button>
                    </div>
                    {depError && (
                      <p className="text-[11px] text-[var(--danger)]">
                        {depError}
                      </p>
                    )}
                  </form>
                )}

                <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                  <DependencyList
                    label="Blocked By"
                    items={task.dependencies ?? []}
                    onSelect={onSelectTask}
                    onRemove={(other) => removeDep.mutate(other.id)}
                  />
                  <DependencyList
                    label="Blocking"
                    items={task.dependents ?? []}
                    onSelect={onSelectTask}
                  />
                </div>
              </div>

              {/* External Refs */}
              <div>
                <div className="mb-2 flex items-center justify-between">
                  <div className="flex items-center gap-1.5 text-[12px] font-semibold text-[var(--text-primary)]">
                    <Link2 className="h-3.5 w-3.5 text-[var(--text-tertiary)]" />
                    <span>External Refs</span>
                  </div>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={() => setAddingExtRef((v) => !v)}
                  >
                    <Plus className="h-3.5 w-3.5" />
                    Add Link
                  </Button>
                </div>

                {addingExtRef && (
                  <form
                    onSubmit={handleAddExternalRef}
                    className="mb-2 grid grid-cols-2 gap-1.5 rounded-xl border border-[var(--border-hairline)] p-2.5"
                  >
                    <Input
                      placeholder="Provider (e.g. github)"
                      value={extProvider}
                      onChange={(e) => setExtProvider(e.target.value)}
                      className="h-7 text-[12px]"
                    />
                    <Input
                      placeholder="External ID (e.g. PR-42)"
                      value={extId}
                      onChange={(e) => setExtId(e.target.value)}
                      className="h-7 text-[12px]"
                    />
                    <Input
                      placeholder="URL (optional)"
                      value={extUrl}
                      onChange={(e) => setExtUrl(e.target.value)}
                      className="col-span-2 h-7 text-[12px]"
                    />
                    <div className="col-span-2 flex justify-end gap-1">
                      <Button
                        type="button"
                        size="sm"
                        variant="ghost"
                        onClick={() => setAddingExtRef(false)}
                      >
                        Cancel
                      </Button>
                      <Button
                        type="submit"
                        size="sm"
                        disabled={!extProvider.trim() || !extId.trim()}
                      >
                        Save Link
                      </Button>
                    </div>
                  </form>
                )}

                {task.external_refs && task.external_refs.length > 0 && (
                  <div className="flex flex-col gap-1">
                    {task.external_refs.map((ref) => (
                      <div
                        key={`${ref.provider}:${ref.external_id}`}
                        className="flex items-center justify-between rounded-lg border border-[var(--border-hairline)] px-2.5 py-1.5 text-[12px]"
                      >
                        <div className="flex items-center gap-2 min-w-0">
                          <span className="rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-semibold uppercase text-[var(--text-secondary)]">
                            {ref.provider}
                          </span>
                          {ref.external_url ? (
                            <a
                              href={ref.external_url}
                              target="_blank"
                              rel="noreferrer"
                              className="inline-flex items-center gap-1 truncate font-medium text-[var(--accent)] hover:underline"
                            >
                              {ref.external_id}
                              <ExternalLink className="h-3 w-3 shrink-0" />
                            </a>
                          ) : (
                            <span className="truncate font-mono-id text-[var(--text-primary)]">
                              {ref.external_id}
                            </span>
                          )}
                        </div>
                        <button
                          type="button"
                          onClick={() =>
                            deleteRef.mutate({
                              entity_type: 'task',
                              entity_id: task.id,
                              provider: ref.provider,
                              external_id: ref.external_id,
                            })
                          }
                          className="text-[var(--text-tertiary)] hover:text-[var(--danger)] cursor-pointer"
                          aria-label="Delete external ref"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <Separator />

              {/* Unified Activity & Comments Timeline */}
              <div>
                <div className="mb-3 flex items-center justify-between">
                  <div className="flex items-center gap-1.5 text-[12px] font-semibold text-[var(--text-primary)]">
                    <MessageSquare className="h-3.5 w-3.5 text-[var(--text-tertiary)]" />
                    <span>Timeline</span>
                  </div>
                  <div className="inline-flex rounded-lg bg-[var(--bg-subtle)] p-0.5 text-[11px]">
                    {(['all', 'comments', 'activity'] as const).map((tab) => (
                      <button
                        key={tab}
                        type="button"
                        onClick={() => setTimelineFilter(tab)}
                        className={cn(
                          'rounded-md px-2 py-0.5 font-medium capitalize transition-colors cursor-pointer',
                          timelineFilter === tab
                            ? 'bg-[var(--bg-elevated)] text-[var(--text-primary)] shadow-xs'
                            : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                        )}
                      >
                        {tab}
                      </button>
                    ))}
                  </div>
                </div>

                <div className="flex flex-col gap-2.5">
                  {filteredEvents.map((ev) => {
                    if (ev.category !== 'comment') {
                      return (
                        <div
                          key={ev.id}
                          className="flex items-baseline justify-between gap-2 px-1 text-[11.5px] text-[var(--text-secondary)]"
                        >
                          <div className="flex flex-wrap items-center gap-1.5 min-w-0">
                            <ActorChip actor={ev.actor} size="xs" showVia />
                            <span>{describeActivityEvent(ev)}</span>
                          </div>
                          <span className="shrink-0 tabular-nums text-[10.5px] text-[var(--text-tertiary)]">
                            {formatRelativeTime(ev.created_at)}
                          </span>
                        </div>
                      );
                    }

                    const payload = parseEventPayload(ev);
                    const body =
                      typeof payload.body === 'string' ? payload.body : '';
                    const isDeleted = Boolean(ev.deleted_at);
                    const parentComment = ev.parent_event_id
                      ? eventMap.get(ev.parent_event_id)
                      : undefined;
                    const isEditing = editingEventId === ev.id;

                    return (
                      <div
                        key={ev.id}
                        className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-elevated)] p-3 shadow-xs"
                      >
                        <div className="mb-1.5 flex items-center justify-between gap-2">
                          <ActorChip actor={ev.actor} size="sm" showVia />
                          <div className="flex items-center gap-1.5">
                            <span className="tabular-nums text-[11px] text-[var(--text-tertiary)]">
                              {formatRelativeTime(ev.created_at)}
                              {ev.edited_at && !isDeleted && ' · edited'}
                            </span>
                            {!isDeleted && (
                              <>
                                <button
                                  type="button"
                                  onClick={() => setReplyToEvent(ev)}
                                  className="rounded p-0.5 text-[var(--text-tertiary)] hover:text-[var(--text-primary)] cursor-pointer"
                                  title="Reply"
                                >
                                  <CornerDownRight className="h-3 w-3" />
                                </button>
                                <button
                                  type="button"
                                  onClick={() => {
                                    setEditingEventId(ev.id);
                                    setEditingCommentBody(body);
                                  }}
                                  className="rounded p-0.5 text-[var(--text-tertiary)] hover:text-[var(--text-primary)] cursor-pointer"
                                  title="Edit comment"
                                >
                                  <Pencil className="h-3 w-3" />
                                </button>
                                <button
                                  type="button"
                                  onClick={() => {
                                    deleteComment.mutate(ev.id, {
                                      onSuccess: () =>
                                        toast.success('Comment deleted'),
                                    });
                                  }}
                                  className="rounded p-0.5 text-[var(--text-tertiary)] hover:text-[var(--danger)] cursor-pointer"
                                  title="Delete comment"
                                >
                                  <Trash2 className="h-3 w-3" />
                                </button>
                              </>
                            )}
                          </div>
                        </div>

                        {parentComment && (
                          <div className="mb-1.5 flex items-center gap-1 rounded-md bg-[var(--bg-subtle)]/60 px-2 py-1 text-[11px] text-[var(--text-secondary)]">
                            <CornerDownRight className="h-3 w-3 shrink-0" />
                            <span className="truncate">
                              Replying to{' '}
                              {parentComment.actor?.display_name || 'comment'}
                            </span>
                          </div>
                        )}

                        {isDeleted ? (
                          <p className="italic text-[12px] text-[var(--text-tertiary)]">
                            Comment deleted
                          </p>
                        ) : isEditing ? (
                          <div className="flex flex-col gap-1.5">
                            <Textarea
                              autoFocus
                              value={editingCommentBody}
                              onChange={(e) =>
                                setEditingCommentBody(e.target.value)
                              }
                              rows={2}
                            />
                            <div className="flex justify-end gap-1">
                              <Button
                                size="sm"
                                variant="ghost"
                                onClick={() => setEditingEventId(null)}
                              >
                                Cancel
                              </Button>
                              <Button
                                size="sm"
                                onClick={async () => {
                                  if (!editingCommentBody.trim()) return;
                                  await patchComment.mutateAsync({
                                    eventId: ev.id,
                                    body: editingCommentBody.trim(),
                                  });
                                  setEditingEventId(null);
                                }}
                              >
                                Save
                              </Button>
                            </div>
                          </div>
                        ) : (
                          <p className="whitespace-pre-wrap text-[13px] leading-relaxed text-[var(--text-primary)]">
                            {body}
                          </p>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>
            </div>

            {/* Sticky Comment Composer */}
            <div className="sticky bottom-0 mt-auto border-t border-[var(--border-hairline)] bg-[var(--bg-glass)] p-3.5 backdrop-blur-xl">
              {replyToEvent && (
                <div className="mb-1.5 flex items-center justify-between rounded-lg bg-[var(--accent-soft)] px-2.5 py-1 text-[11.5px] text-[var(--accent)]">
                  <span>
                    Replying to{' '}
                    {replyToEvent.actor?.display_name || `comment #${replyToEvent.id}`}
                  </span>
                  <button
                    type="button"
                    onClick={() => setReplyToEvent(null)}
                    className="cursor-pointer"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                </div>
              )}
              <div className="flex items-end gap-2">
                <Textarea
                  value={commentDraft}
                  onChange={(e) => setCommentDraft(e.target.value)}
                  onKeyDown={(e) => {
                    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                      e.preventDefault();
                      void handleSendComment();
                    }
                  }}
                  placeholder="Write a comment… (⌘↵ to send)"
                  rows={2}
                  className="min-h-[54px] resize-none bg-[var(--bg-elevated)]"
                />
                <Button
                  type="button"
                  size="icon"
                  className="h-9 w-9 shrink-0 rounded-xl"
                  disabled={!commentDraft.trim() || addComment.isPending}
                  onClick={() => void handleSendComment()}
                  aria-label="Send comment"
                >
                  <Send className="h-4 w-4" />
                </Button>
              </div>
            </div>
          </div>
        )}
        {/* Expandable Description Modal */}
        {task && (
          <Dialog
            open={descModalOpen}
            onOpenChange={(open) => {
              if (!open) {
                saveDescription();
              }
              setDescModalOpen(open);
            }}
          >
            <DialogContent className="flex max-h-[85vh] max-w-3xl flex-col gap-3">
              <DialogHeader className="pr-8">
                <div className="flex items-center justify-between gap-3">
                  <div className="flex min-w-0 items-center gap-2">
                    <span className="font-mono-id shrink-0 rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[11px] font-semibold text-[var(--text-secondary)]">
                      {task.readable_id}
                    </span>
                    <DialogTitle className="truncate">
                      {task.title}
                    </DialogTitle>
                  </div>
                  <div className="inline-flex shrink-0 rounded-lg bg-[var(--bg-subtle)] p-0.5 text-[11px]">
                    {(['preview', 'edit'] as const).map((m) => (
                      <button
                        key={m}
                        type="button"
                        onClick={() => setDescModalMode(m)}
                        className={cn(
                          'rounded-md px-2.5 py-1 font-medium capitalize transition-colors cursor-pointer',
                          descModalMode === m
                            ? 'bg-[var(--bg-elevated)] text-[var(--text-primary)] shadow-xs'
                            : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                        )}
                      >
                        {m}
                      </button>
                    ))}
                  </div>
                </div>
                <DialogDescription className="sr-only">
                  Expanded Markdown description viewer and editor for{' '}
                  {task.readable_id}
                </DialogDescription>
              </DialogHeader>

              <div className="min-h-0 flex-1 overflow-y-auto rounded-xl border border-[var(--border-hairline)] bg-black/[0.015] p-4 dark:bg-white/[0.02]">
                {descModalMode === 'edit' ? (
                  <Textarea
                    autoFocus
                    value={descDraft}
                    onChange={(e) => setDescDraft(e.target.value)}
                    onKeyDown={(e) => {
                      if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') {
                        e.preventDefault();
                        saveDescription();
                        setDescModalMode('preview');
                      }
                    }}
                    placeholder="Write description in Markdown…"
                    rows={14}
                    className="min-h-[320px] border-transparent bg-[var(--bg-elevated)] font-mono-id text-[12.5px] leading-relaxed"
                  />
                ) : descDraft.trim() ? (
                  <MarkdownRenderer content={descDraft} />
                ) : (
                  <p className="text-[13px] text-[var(--text-tertiary)]">
                    No description yet. Switch to Edit to add Markdown content.
                  </p>
                )}
              </div>

              <DialogFooter className="mt-1">
                {descDraft !== task.description && (
                  <Button
                    type="button"
                    variant="ghost"
                    onClick={() => {
                      setDescDraft(task.description);
                      setDescModalOpen(false);
                    }}
                  >
                    Discard
                  </Button>
                )}
                {descModalMode === 'edit' || descDraft !== task.description ? (
                  <Button
                    type="button"
                    onClick={() => {
                      saveDescription();
                      setDescModalOpen(false);
                    }}
                  >
                    Save & Close
                  </Button>
                ) : (
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => setDescModalOpen(false)}
                  >
                    Close
                  </Button>
                )}
              </DialogFooter>
            </DialogContent>
          </Dialog>
        )}
      </SheetContent>
    </Sheet>
  );
}

function DependencyList({
  label,
  items,
  onSelect,
  onRemove,
}: {
  label: string;
  items: TaskView[];
  onSelect: (ref: string) => void;
  onRemove?: (task: TaskView) => void;
}) {
  return (
    <div className="rounded-xl border border-[var(--border-hairline)] p-2.5">
      <div className="mb-1.5 text-[11px] font-medium text-[var(--text-tertiary)]">
        {label} ({items.length})
      </div>
      {items.length === 0 ? (
        <div className="text-[11.5px] text-[var(--text-tertiary)]">None</div>
      ) : (
        <div className="flex flex-col gap-1">
          {items.map((dep) => (
            <div
              key={dep.id}
              className="flex items-center justify-between gap-1 text-[12px]"
            >
              <button
                type="button"
                onClick={() => onSelect(dep.readable_id)}
                className="flex min-w-0 items-center gap-1.5 text-left hover:text-[var(--accent)] cursor-pointer"
              >
                <StatusIcon status={dep.status} className="h-3.5 w-3.5" />
                <span className="font-mono-id shrink-0 text-[11px] text-[var(--text-tertiary)]">
                  {dep.readable_id}
                </span>
                <span className="truncate">{dep.title}</span>
              </button>
              {onRemove && (
                <button
                  type="button"
                  onClick={() => onRemove(dep)}
                  className="shrink-0 text-[var(--text-tertiary)] hover:text-[var(--danger)] cursor-pointer"
                  aria-label={`Remove dependency ${dep.readable_id}`}
                >
                  <X className="h-3 w-3" />
                </button>
              )}
            </div>
          ))}
        </div>
      )}
    </div>
  );
}
