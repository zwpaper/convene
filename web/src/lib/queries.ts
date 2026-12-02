import { useEffect, useRef } from 'react';
import {
  useMutation,
  useQuery,
  useQueryClient,
  type QueryClient,
} from '@tanstack/react-query';
import { toast } from 'sonner';
import { ApiError, api } from './api';
import type {
  BulkCompleteItem,
  BulkPatchItem,
  CreateLabelInput,
  CreateProjectInput,
  CreateTaskInput,
  DeleteExternalRefInput,
  EventView,
  MoveTaskInput,
  PatchTaskInput,
  TaskInclude,
  TaskQueryInput,
  TaskQueryResult,
  TaskStatus,
  TaskView,
  UpdateLabelInput,
  UpdateProjectInput,
  UpsertExternalRefInput,
} from './types';

export const queryKeys = {
  health: ['healthz'] as const,
  me: ['me'] as const,
  actors: ['actors'] as const,
  projects: (includeArchived = false) =>
    ['projects', { includeArchived }] as const,
  labels: ['labels'] as const,
  tasksList: (query: TaskQueryInput) => ['tasks', 'list', query] as const,
  tasksAllLists: ['tasks', 'list'] as const,
  tasksAllDetails: ['tasks', 'detail'] as const,
  taskDetail: (ref: string) => ['tasks', 'detail', ref] as const,
  taskEvents: (ref: string) => ['tasks', 'events', ref] as const,
};

function syncTaskIntoQueries(qc: QueryClient, updated: TaskView) {
  // Update any matching detail query (by id or readable_id)
  const detailKeys = [updated.id, updated.readable_id];
  for (const key of detailKeys) {
    qc.setQueryData<TaskView>(queryKeys.taskDetail(key), (prev) => {
      if (!prev) return undefined;
      return {
        ...prev,
        ...updated,
        labels: updated.labels ?? prev.labels,
        dependencies: updated.dependencies ?? prev.dependencies,
        dependents: updated.dependents ?? prev.dependents,
        external_refs: updated.external_refs ?? prev.external_refs,
        subtasks: updated.subtasks ?? prev.subtasks,
      };
    });
  }

  // Update cached task lists in place so versions/titles stay fresh
  qc.setQueriesData<TaskQueryResult>(
    { queryKey: queryKeys.tasksAllLists },
    (prev) => {
      if (!prev) return prev;
      let changed = false;
      const nextTasks = prev.tasks.map((t) => {
        if (t.id === updated.id) {
          changed = true;
          return {
            ...t,
            ...updated,
            labels: updated.labels ?? t.labels,
            subtasks: updated.subtasks ?? t.subtasks,
          };
        }
        return t;
      });
      return changed ? { ...prev, tasks: nextTasks } : prev;
    }
  );
}

export function handleMutationError(qc: QueryClient, err: unknown) {
  if (err instanceof ApiError) {
    if (err.status === 412 && err.code === 'version_conflict' && err.current) {
      syncTaskIntoQueries(qc, err.current);
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      toast.warning('Task was updated elsewhere — refreshed to latest version', {
        description: err.hint,
      });
      return;
    }
    toast.error(err.title || 'Request failed', {
      description: err.detail,
    });
    return;
  }
  toast.error(err instanceof Error ? err.message : 'Unexpected error');
}

export function useHealthz() {
  return useQuery({
    queryKey: queryKeys.health,
    queryFn: ({ signal }) => api.healthz(signal),
    refetchInterval: 20_000,
    retry: false,
  });
}

export function useMe() {
  return useQuery({
    queryKey: queryKeys.me,
    queryFn: ({ signal }) => api.me(signal),
    staleTime: 60_000,
  });
}

export function useActors() {
  return useQuery({
    queryKey: queryKeys.actors,
    queryFn: ({ signal }) => api.listActors(signal),
    staleTime: 30_000,
  });
}

export function useProjects(includeArchived = false) {
  return useQuery({
    queryKey: queryKeys.projects(includeArchived),
    queryFn: ({ signal }) => api.queryProjects(includeArchived, signal),
    staleTime: 30_000,
  });
}

export function useLabels() {
  return useQuery({
    queryKey: queryKeys.labels,
    queryFn: ({ signal }) => api.queryLabels(signal),
    staleTime: 30_000,
  });
}

export function useTasksQuery(
  query: TaskQueryInput,
  options?: { enabled?: boolean }
) {
  return useQuery({
    queryKey: queryKeys.tasksList(query),
    queryFn: ({ signal }) => api.queryTasks(query, signal),
    placeholderData: (prev) => prev,
    enabled: options?.enabled ?? true,
  });
}

export function useTaskDetail(
  ref: string | null | undefined,
  include: TaskInclude[] = [
    'labels',
    'dependencies',
    'external_refs',
    'subtasks',
  ]
) {
  return useQuery({
    queryKey: queryKeys.taskDetail(ref ?? ''),
    queryFn: ({ signal }) => api.getTask(ref!, include, signal),
    placeholderData: (prev) => prev,
    enabled: Boolean(ref),
  });
}

export function useTaskEvents(ref: string | null | undefined) {
  return useQuery({
    queryKey: queryKeys.taskEvents(ref ?? ''),
    queryFn: ({ signal }) =>
      api.queryTaskEvents(ref!, { limit: 200 }, signal),
    placeholderData: (prev) => prev,
    enabled: Boolean(ref),
  });
}

function jitteredDelay(baseMs: number): number {
  return Math.min(15_000, Math.round(baseMs * (0.75 + Math.random() * 0.5)));
}

function sleep(ms: number, signal: AbortSignal): Promise<void> {
  if (signal.aborted) return Promise.resolve();
  return new Promise((resolve) => {
    const onAbort = () => {
      clearTimeout(timer);
      signal.removeEventListener('abort', onAbort);
      resolve();
    };
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    signal.addEventListener('abort', onAbort, { once: true });
  });
}

function waitUntilVisible(signal: AbortSignal): Promise<void> {
  if (
    typeof document === 'undefined' ||
    !document.hidden ||
    signal.aborted
  ) {
    return Promise.resolve();
  }
  return new Promise((resolve) => {
    const cleanup = () => {
      document.removeEventListener('visibilitychange', onVisibility);
      signal.removeEventListener('abort', onAbort);
    };
    const onVisibility = () => {
      if (!document.hidden) {
        cleanup();
        resolve();
      }
    };
    const onAbort = () => {
      cleanup();
      resolve();
    };
    document.addEventListener('visibilitychange', onVisibility);
    signal.addEventListener('abort', onAbort, { once: true });
  });
}

/**
 * Runs an abortable POST /api/v1/tasks/{ref}/wait loop starting from `lastEventId`
 * while the Task Detail Inspector is open. Updates events and invalidates the task
 * whenever new events arrive; backs off on 503 shutting_down / too_many_waiters or network errors.
 */
export function useTaskWait(
  ref: string | null | undefined,
  lastEventId: number | undefined
) {
  const qc = useQueryClient();
  const afterRef = useRef<number>(lastEventId ?? 0);
  const ready = Boolean(ref) && typeof lastEventId === 'number';

  useEffect(() => {
    if (typeof lastEventId === 'number' && lastEventId > afterRef.current) {
      afterRef.current = lastEventId;
    }
  }, [lastEventId]);

  useEffect(() => {
    if (!ready || !ref) return;
    afterRef.current = lastEventId ?? 0;

    const controller = new AbortController();
    let active = true;

    async function loop() {
      let backoffMs = 500;
      while (active && !controller.signal.aborted) {
        if (typeof document !== 'undefined' && document.hidden) {
          await waitUntilVisible(controller.signal);
          if (!active || controller.signal.aborted) break;
        }

        try {
          const res = await api.waitTaskEvents(
            ref!,
            afterRef.current,
            25_000,
            controller.signal
          );
          if (!active || controller.signal.aborted) break;

          if (res.reason === 'event') {
            const maxId =
              res.events.length > 0
                ? res.events.reduce(
                    (max, ev) => (ev.id > max ? ev.id : max),
                    0
                  )
                : 0;
            if (res.events.length === 0 || maxId <= afterRef.current) {
              const waitMs = jitteredDelay(backoffMs);
              backoffMs = Math.min(backoffMs * 2, 15_000);
              await sleep(waitMs, controller.signal);
              continue;
            }

            backoffMs = 500;
            afterRef.current = maxId;
            qc.setQueryData<EventView[]>(
              queryKeys.taskEvents(ref!),
              (prev) => {
                if (!prev) return res.events;
                const map = new Map<number, EventView>();
                for (const ev of prev) map.set(ev.id, ev);
                for (const ev of res.events) map.set(ev.id, ev);
                return Array.from(map.values()).sort((a, b) => a.id - b.id);
              }
            );
            const cached = qc.getQueryData<TaskView>(
              queryKeys.taskDetail(ref!)
            );
            if (!cached || cached.last_event_id < maxId) {
              qc.invalidateQueries({ queryKey: queryKeys.taskDetail(ref!) });
              qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
            }
          } else {
            backoffMs = 500;
          }
        } catch (err) {
          if (!active || controller.signal.aborted) break;
          if (err instanceof DOMException && err.name === 'AbortError') break;
          if (err instanceof ApiError && err.status >= 400 && err.status < 500) {
            break;
          }

          const baseWaitMs =
            err instanceof ApiError && err.status === 503
              ? Math.max(2000, backoffMs)
              : backoffMs;
          const waitMs = jitteredDelay(baseWaitMs);
          backoffMs = Math.min(backoffMs * 2, 15_000);
          await sleep(waitMs, controller.signal);
        }
      }
    }

    void loop();

    return () => {
      active = false;
      controller.abort();
    };
  }, [ref, ready, qc]);
}

// Mutations

export function useCreateProject() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateProjectInput) => api.createProject(input),
    onSuccess: (proj) => {
      qc.invalidateQueries({ queryKey: ['projects'] });
      toast.success(`Project ${proj.key} created`);
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function usePatchProject() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      id,
      input,
    }: {
      id: string;
      input: UpdateProjectInput;
    }) => api.patchProject(id, input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['projects'] });
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useDeleteProject() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.deleteProject(id),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['projects'] });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      toast.success('Project deleted');
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useCreateLabel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateLabelInput) => api.createLabel(input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.labels });
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function usePatchLabel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: UpdateLabelInput }) =>
      api.patchLabel(id, input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.labels });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useDeleteLabel() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api.deleteLabel(id),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.labels });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      toast.success('Label deleted');
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useCreateTask() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateTaskInput) => api.createTask(input),
    onSuccess: (task) => {
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.labels });
      if (task.parent_task_id) {
        qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails });
      }
      toast.success(`Created ${task.readable_id}`);
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function usePatchTask() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      ref,
      version,
      input,
    }: {
      ref: string;
      version: number;
      input: PatchTaskInput;
    }) => api.patchTask(ref, version, input),
    onSuccess: (task) => {
      syncTaskIntoQueries(qc, task);
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails });
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useCompleteTask() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ ref, version }: { ref: string; version: number }) =>
      api.completeTask(ref, version),
    onSuccess: (task) => {
      syncTaskIntoQueries(qc, task);
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails });
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useReopenTask() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      ref,
      version,
      status,
    }: {
      ref: string;
      version: number;
      status?: Extract<TaskStatus, 'backlog' | 'todo' | 'in_progress'>;
    }) => api.reopenTask(ref, version, status),
    onSuccess: (task) => {
      syncTaskIntoQueries(qc, task);
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails });
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useMoveTask() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      ref,
      version,
      input,
    }: {
      ref: string;
      version: number;
      input: MoveTaskInput;
    }) => api.moveTask(ref, version, input),
    onSuccess: (task) => {
      syncTaskIntoQueries(qc, task);
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails });
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useDeleteTask() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ ref, version }: { ref: string; version: number }) =>
      api.deleteTask(ref, version),
    onSuccess: (task) => {
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails });
      toast.success(`Moved ${task.readable_id} to Trash`);
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useRestoreTask() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ ref, version }: { ref: string; version: number }) =>
      api.restoreTask(ref, version),
    onSuccess: (task) => {
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails });
      toast.success(`Restored ${task.readable_id}`);
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useBulkPatchTasks() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (items: BulkPatchItem[]) => api.bulkPatchTasks(items),
    onSuccess: (res) => {
      const okCount = res.results.filter((r) => r.ok).length;
      const failCount = res.results.length - okCount;
      for (const r of res.results) {
        if (r.error?.current) syncTaskIntoQueries(qc, r.error.current);
      }
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      if (failCount > 0) {
        toast.warning(
          `Updated ${okCount} tasks, ${failCount} failed (version conflicts refreshed)`
        );
      } else {
        toast.success(`Updated ${okCount} tasks`);
      }
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useBulkCompleteTasks() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (items: BulkCompleteItem[]) => api.bulkCompleteTasks(items),
    onSuccess: (res) => {
      const okCount = res.results.filter((r) => r.ok).length;
      const failCount = res.results.length - okCount;
      for (const r of res.results) {
        if (r.error?.current) syncTaskIntoQueries(qc, r.error.current);
      }
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      if (failCount > 0) {
        toast.warning(
          `Completed ${okCount} tasks, ${failCount} failed (refreshed)`
        );
      } else {
        toast.success(`Completed ${okCount} tasks`);
      }
    },
    onError: (err) => handleMutationError(qc, err),
  });
}

export function useTaskLabelsMutation(ref: string) {
  const qc = useQueryClient();
  const addLabels = useMutation({
    mutationFn: (labels: string[]) => api.addTaskLabels(ref, labels),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskDetail(ref) });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
      qc.invalidateQueries({ queryKey: queryKeys.labels });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  const removeLabel = useMutation({
    mutationFn: (labelName: string) => api.removeTaskLabel(ref, labelName),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskDetail(ref) });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  return { addLabels, removeLabel };
}

export function useTaskDependenciesMutation(ref: string) {
  const qc = useQueryClient();
  const addDep = useMutation({
    mutationFn: (dependsOnRef: string) => api.addDependency(ref, dependsOnRef),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskDetail(ref) });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  const removeDep = useMutation({
    mutationFn: (otherRef: string) => api.removeDependency(ref, otherRef),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskDetail(ref) });
      qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  return { addDep, removeDep };
}

export function useExternalRefsMutation(taskRef: string) {
  const qc = useQueryClient();
  const upsertRef = useMutation({
    mutationFn: (input: UpsertExternalRefInput) =>
      api.upsertExternalRef(input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskDetail(taskRef) });
      qc.invalidateQueries({ queryKey: queryKeys.taskEvents(taskRef) });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  const deleteRef = useMutation({
    mutationFn: (input: DeleteExternalRefInput) =>
      api.deleteExternalRef(input),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskDetail(taskRef) });
      qc.invalidateQueries({ queryKey: queryKeys.taskEvents(taskRef) });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  return { upsertRef, deleteRef };
}

export function useCommentMutations(ref: string) {
  const qc = useQueryClient();
  const addComment = useMutation({
    mutationFn: ({
      body,
      parentEventId,
    }: {
      body: string;
      parentEventId?: number | null;
    }) => api.addComment(ref, body, parentEventId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskEvents(ref) });
      qc.invalidateQueries({ queryKey: queryKeys.taskDetail(ref) });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  const patchComment = useMutation({
    mutationFn: ({ eventId, body }: { eventId: number; body: string }) =>
      api.patchComment(ref, eventId, body),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskEvents(ref) });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  const deleteComment = useMutation({
    mutationFn: (eventId: number) => api.deleteComment(ref, eventId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: queryKeys.taskEvents(ref) });
    },
    onError: (err) => handleMutationError(qc, err),
  });
  return { addComment, patchComment, deleteComment };
}
