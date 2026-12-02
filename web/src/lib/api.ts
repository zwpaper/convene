import type {
  Actor,
  BulkCompleteItem,
  BulkPatchItem,
  BulkTaskResponse,
  CreateLabelInput,
  CreateProjectInput,
  CreateTaskInput,
  DeleteExternalRefInput,
  DependenciesView,
  EventCategory,
  EventView,
  ExternalRef,
  Label,
  MeResponse,
  MoveTaskInput,
  PatchTaskInput,
  ProblemDetail,
  Project,
  TaskInclude,
  TaskQueryInput,
  TaskQueryResult,
  TaskStatus,
  TaskView,
  UpdateLabelInput,
  UpdateProjectInput,
  UpsertExternalRefInput,
  WaitResult,
} from './types';

const ACTOR_PROFILE_STORAGE_KEY = 'convene.actor_profile';

export function getStoredActorProfile(): string {
  try {
    return localStorage.getItem(ACTOR_PROFILE_STORAGE_KEY) || '';
  } catch {
    return '';
  }
}

export function setStoredActorProfile(profile: string): void {
  const trimmed = profile.trim();
  try {
    if (!trimmed) {
      localStorage.removeItem(ACTOR_PROFILE_STORAGE_KEY);
    } else {
      localStorage.setItem(ACTOR_PROFILE_STORAGE_KEY, trimmed);
    }
  } catch {
    // ignore storage failures
  }
}

export function validateActorProfile(profile: string): string | null {
  if (!profile) return null;
  if (profile.length > 64) return 'Profile must be at most 64 characters';
  if (/\s/.test(profile)) return 'Profile must not contain whitespace';
  if (/[\u0000-\u001F\u007F]/.test(profile)) {
    return 'Profile must not contain control characters';
  }
  if (profile.includes('+') || profile.includes(']')) {
    return 'Profile must not contain "+" or "]"';
  }
  return null;
}

export function newIdempotencyKey(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return crypto.randomUUID();
  }
  return `idem-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}

export function formatIfMatch(version: number): string {
  return `"v${version}"`;
}

export function getBrowserTimezone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC';
  } catch {
    return 'UTC';
  }
}

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly title: string;
  readonly detail: string;
  readonly hint?: string;
  readonly requestId?: string;
  readonly details?: Record<string, unknown>;
  readonly current?: TaskView;

  constructor(problem: Partial<ProblemDetail> & { status: number }) {
    const message = problem.detail || problem.title || `HTTP ${problem.status}`;
    super(message);
    this.name = 'ApiError';
    this.status = problem.status;
    this.code = problem.code || 'http_error';
    this.title = problem.title || 'Error';
    this.detail = problem.detail || message;
    this.hint = problem.hint;
    this.requestId = problem.request_id;
    this.details = problem.details;
    this.current = problem.current;
  }
}

interface RequestOptions {
  method?: string;
  body?: unknown;
  headers?: Record<string, string>;
  signal?: AbortSignal;
  idempotencyKey?: string;
  ifMatchVersion?: number;
}

async function request<T>(path: string, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...opts.headers,
  };

  if (opts.body !== undefined) {
    headers['Content-Type'] = 'application/json';
  }

  const profile = getStoredActorProfile();
  if (profile) {
    headers['X-Actor-Profile'] = profile;
  }

  if (opts.idempotencyKey) {
    headers['Idempotency-Key'] = opts.idempotencyKey;
  }

  if (opts.ifMatchVersion !== undefined) {
    headers['If-Match'] = formatIfMatch(opts.ifMatchVersion);
  }

  const res = await fetch(path, {
    method: opts.method ?? (opts.body !== undefined ? 'POST' : 'GET'),
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
    signal: opts.signal,
  });

  if (res.status === 204) {
    return undefined as T;
  }

  const text = await res.text();
  let parsed: unknown = undefined;
  if (text) {
    try {
      parsed = JSON.parse(text);
    } catch {
      parsed = undefined;
    }
  }

  if (!res.ok) {
    if (parsed && typeof parsed === 'object') {
      const prob = parsed as Partial<ProblemDetail>;
      throw new ApiError({
        ...prob,
        status: prob.status ?? res.status,
      });
    }
    throw new ApiError({
      status: res.status,
      code: 'http_error',
      title: res.statusText || 'Request Failed',
      detail: text || `Request failed with status ${res.status}`,
    });
  }

  return parsed as T;
}

export const api = {
  // Health & Identity
  healthz: (signal?: AbortSignal) =>
    request<{ status: string }>('/healthz', { method: 'GET', signal }),

  me: (signal?: AbortSignal) =>
    request<MeResponse>('/api/v1/me', { method: 'GET', signal }),

  listActors: async (signal?: AbortSignal): Promise<Actor[]> => {
    const res = await request<{ actors: Actor[] }>('/api/v1/actors', {
      method: 'GET',
      signal,
    });
    return res.actors ?? [];
  },

  // Projects
  queryProjects: async (
    includeArchived = false,
    signal?: AbortSignal
  ): Promise<Project[]> => {
    const res = await request<{ projects: Project[] }>(
      '/api/v1/projects/query',
      {
        method: 'POST',
        body: { include_archived: includeArchived },
        signal,
      }
    );
    return res.projects ?? [];
  },

  getProject: (idOrKey: string, signal?: AbortSignal) =>
    request<Project>(`/api/v1/projects/${encodeURIComponent(idOrKey)}`, {
      method: 'GET',
      signal,
    }),

  createProject: (input: CreateProjectInput) =>
    request<Project>('/api/v1/projects', {
      method: 'POST',
      body: input,
    }),

  patchProject: (idOrKey: string, input: UpdateProjectInput) =>
    request<Project>(`/api/v1/projects/${encodeURIComponent(idOrKey)}`, {
      method: 'PATCH',
      body: input,
    }),

  deleteProject: (idOrKey: string) =>
    request<void>(`/api/v1/projects/${encodeURIComponent(idOrKey)}`, {
      method: 'DELETE',
    }),

  // Labels
  queryLabels: async (signal?: AbortSignal): Promise<Label[]> => {
    const res = await request<{ labels: Label[] }>('/api/v1/labels/query', {
      method: 'POST',
      body: {},
      signal,
    });
    return res.labels ?? [];
  },

  createLabel: (input: CreateLabelInput) =>
    request<Label>('/api/v1/labels', {
      method: 'POST',
      body: input,
    }),

  patchLabel: (idOrName: string, input: UpdateLabelInput) =>
    request<Label>(`/api/v1/labels/${encodeURIComponent(idOrName)}`, {
      method: 'PATCH',
      body: input,
    }),

  deleteLabel: (idOrName: string) =>
    request<void>(`/api/v1/labels/${encodeURIComponent(idOrName)}`, {
      method: 'DELETE',
    }),

  // Tasks
  queryTasks: async (
    query: TaskQueryInput,
    signal?: AbortSignal
  ): Promise<TaskQueryResult> => {
    const res = await request<TaskQueryResult>('/api/v1/tasks/query', {
      method: 'POST',
      body: {
        ...query,
        tz: query.tz || getBrowserTimezone(),
      },
      signal,
    });
    return {
      tasks: res.tasks ?? [],
      next_cursor: res.next_cursor,
      has_more: res.has_more ?? false,
    };
  },

  getTask: (
    ref: string,
    include: TaskInclude[] = [
      'labels',
      'dependencies',
      'external_refs',
      'subtasks',
    ],
    signal?: AbortSignal
  ) => {
    const qs = include.length
      ? `?include=${encodeURIComponent(include.join(','))}`
      : '';
    return request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}${qs}`, {
      method: 'GET',
      signal,
    });
  },

  createTask: (input: CreateTaskInput) =>
    request<TaskView>('/api/v1/tasks', {
      method: 'POST',
      body: input,
      idempotencyKey: newIdempotencyKey(),
    }),

  patchTask: (ref: string, version: number, input: PatchTaskInput) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}`, {
      method: 'PATCH',
      body: input,
      ifMatchVersion: version,
    }),

  deleteTask: (ref: string, version: number) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}`, {
      method: 'DELETE',
      ifMatchVersion: version,
    }),

  restoreTask: (ref: string, version: number) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}/restore`, {
      method: 'POST',
      body: {},
      ifMatchVersion: version,
    }),

  completeTask: (ref: string, version: number) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}/complete`, {
      method: 'POST',
      body: {},
      ifMatchVersion: version,
    }),

  reopenTask: (
    ref: string,
    version: number,
    status: Extract<TaskStatus, 'backlog' | 'todo' | 'in_progress'> = 'todo'
  ) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}/reopen`, {
      method: 'POST',
      body: { status },
      ifMatchVersion: version,
    }),

  assignTask: (
    ref: string,
    version: number,
    payload: { assignee_id?: string; me?: boolean }
  ) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}/assign`, {
      method: 'POST',
      body: payload,
      ifMatchVersion: version,
    }),

  unassignTask: (ref: string, version: number) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}/unassign`, {
      method: 'POST',
      body: {},
      ifMatchVersion: version,
    }),

  moveTask: (ref: string, version: number, input: MoveTaskInput) =>
    request<TaskView>(`/api/v1/tasks/${encodeURIComponent(ref)}/move`, {
      method: 'POST',
      body: input,
      ifMatchVersion: version,
    }),

  // Bulk
  bulkCreateTasks: (tasks: CreateTaskInput[]) =>
    request<BulkTaskResponse>('/api/v1/tasks/bulk/create', {
      method: 'POST',
      body: { tasks },
      idempotencyKey: newIdempotencyKey(),
    }),

  bulkPatchTasks: (items: BulkPatchItem[]) =>
    request<BulkTaskResponse>('/api/v1/tasks/bulk/patch', {
      method: 'POST',
      body: { items },
    }),

  bulkCompleteTasks: (items: BulkCompleteItem[]) =>
    request<BulkTaskResponse>('/api/v1/tasks/bulk/complete', {
      method: 'POST',
      body: { items },
    }),

  // Task Labels
  addTaskLabels: async (ref: string, labels: string[]): Promise<Label[]> => {
    const res = await request<{ labels: Label[] }>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/labels`,
      {
        method: 'POST',
        body: { labels },
        idempotencyKey: newIdempotencyKey(),
      }
    );
    return res.labels ?? [];
  },

  removeTaskLabel: (ref: string, labelNameOrId: string) =>
    request<void>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/labels/${encodeURIComponent(
        labelNameOrId
      )}`,
      { method: 'DELETE' }
    ),

  // Dependencies
  listDependencies: (ref: string, signal?: AbortSignal) =>
    request<DependenciesView>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/dependencies`,
      { method: 'GET', signal }
    ),

  addDependency: (ref: string, dependsOnRef: string) =>
    request<DependenciesView>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/dependencies`,
      {
        method: 'POST',
        body: { depends_on: dependsOnRef },
        idempotencyKey: newIdempotencyKey(),
      }
    ),

  removeDependency: (ref: string, otherRef: string) =>
    request<void>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/dependencies/${encodeURIComponent(
        otherRef
      )}`,
      { method: 'DELETE' }
    ),

  // Comments & Events
  queryTaskEvents: async (
    ref: string,
    opts: { after?: number; category?: EventCategory; limit?: number } = {},
    signal?: AbortSignal
  ): Promise<EventView[]> => {
    const res = await request<{ events: EventView[] }>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/events/query`,
      {
        method: 'POST',
        body: opts,
        signal,
      }
    );
    return res.events ?? [];
  },

  addComment: (ref: string, body: string, parentEventId?: number | null) =>
    request<EventView>(`/api/v1/tasks/${encodeURIComponent(ref)}/comments`, {
      method: 'POST',
      body: {
        body,
        ...(parentEventId ? { parent_event_id: parentEventId } : {}),
      },
      idempotencyKey: newIdempotencyKey(),
    }),

  patchComment: (ref: string, eventId: number, body: string) =>
    request<EventView>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/comments/${eventId}`,
      {
        method: 'PATCH',
        body: { body },
      }
    ),

  deleteComment: (ref: string, eventId: number) =>
    request<void>(
      `/api/v1/tasks/${encodeURIComponent(ref)}/comments/${eventId}`,
      {
        method: 'DELETE',
      }
    ),

  waitTaskEvents: (
    ref: string,
    after: number,
    timeoutMs = 30000,
    signal?: AbortSignal
  ) =>
    request<WaitResult>(`/api/v1/tasks/${encodeURIComponent(ref)}/wait`, {
      method: 'POST',
      body: { after, timeout_ms: timeoutMs },
      signal,
    }),

  // External Refs
  upsertExternalRef: (input: UpsertExternalRefInput) =>
    request<ExternalRef>('/api/v1/external-refs', {
      method: 'POST',
      body: input,
    }),

  queryExternalRefs: async (
    entityType: 'task' | 'project',
    entityId: string,
    signal?: AbortSignal
  ): Promise<ExternalRef[]> => {
    const res = await request<{ external_refs: ExternalRef[] }>(
      '/api/v1/external-refs/query',
      {
        method: 'POST',
        body: { entity_type: entityType, entity_id: entityId },
        signal,
      }
    );
    return res.external_refs ?? [];
  },

  lookupExternalRef: (
    provider: string,
    externalId: string,
    entityType: 'task' | 'project' = 'task',
    signal?: AbortSignal
  ) =>
    request<ExternalRef>('/api/v1/external-refs/lookup', {
      method: 'POST',
      body: {
        provider,
        external_id: externalId,
        entity_type: entityType,
      },
      signal,
    }),

  deleteExternalRef: (input: DeleteExternalRefInput) =>
    request<void>('/api/v1/external-refs', {
      method: 'DELETE',
      body: input,
    }),
};
