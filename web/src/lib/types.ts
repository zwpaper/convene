export type TaskStatus =
  | 'backlog'
  | 'todo'
  | 'in_progress'
  | 'done'
  | 'cancelled';

export type TaskPriority = 0 | 1 | 2 | 3 | 4;

export type TaskInclude =
  | 'labels'
  | 'dependencies'
  | 'external_refs'
  | 'subtasks';

export type EventCategory = 'comment' | 'activity' | 'system';

export type EntityType = 'task' | 'project';

export interface Principal {
  id: string;
  kind: string;
  source: string;
  external_id: string;
  handle: string;
  display_name: string;
  avatar_url: string | null;
  created_at: number;
  updated_at: number;
}

export interface Actor {
  id: string;
  principal_id: string;
  profile: string | null;
  handle: string;
  display_name: string;
  avatar_url: string | null;
  created_at: number;
  updated_at: number;
}

export interface ActorSummary {
  id: string;
  principal_id: string;
  kind: string;
  handle: string;
  display_name: string;
  profile: string | null;
  via: string | null;
  avatar_url: string | null;
}

export interface MeResponse {
  actor: Actor;
  principal: Principal;
}

export interface Project {
  id: string;
  key: string;
  name: string;
  description: string;
  created_by: string;
  created_at: number;
  updated_at: number;
  archived_at: number | null;
}

export interface Label {
  id: string;
  name: string;
  color: string | null;
  created_at: number;
}

export interface ExternalRef {
  entity_type: EntityType;
  entity_id: string;
  provider: string;
  external_id: string;
  external_url: string | null;
  metadata: string;
  created_at: number;
  updated_at: number;
}

export interface TaskView {
  id: string;
  number: number;
  readable_id: string;
  project_id: string;
  parent_task_id: string | null;
  parent_readable_id?: string | null;
  title: string;
  description: string;
  status: TaskStatus;
  priority: number;
  assignee_id: string | null;
  due_at: number | null;
  start_at: number | null;
  position: number;
  version: number;
  created_by: string;
  updated_by: string;
  created_at: number;
  updated_at: number;
  completed_at: number | null;
  deleted_at?: number | null;
  is_blocked: boolean;
  last_event_id: number;
  created_by_actor?: ActorSummary;
  updated_by_actor?: ActorSummary;
  assignee_actor: ActorSummary | null;
  labels?: Label[];
  dependencies?: TaskView[];
  dependents?: TaskView[];
  external_refs?: ExternalRef[];
  subtasks?: TaskView[];
}

export interface EventView {
  id: number;
  type: string;
  entity_type: string;
  entity_id: string;
  task_id: string | null;
  actor_id: string;
  actor?: ActorSummary;
  category: EventCategory;
  payload: string;
  created_at: number;
  parent_event_id: number | null;
  edited_at: number | null;
  deleted_at: number | null;
}

export interface CreateProjectInput {
  key: string;
  name: string;
  description?: string;
}

export interface UpdateProjectInput {
  name?: string;
  description?: string;
  archived?: boolean;
}

export interface CreateLabelInput {
  name: string;
  color?: string | null;
}

export interface UpdateLabelInput {
  name?: string;
  color?: string | null;
}

export interface CreateTaskInput {
  project_id: string;
  parent_task_id?: string | null;
  title: string;
  description?: string;
  status?: TaskStatus;
  priority?: number;
  assignee_id?: string | null;
  due_at?: number | null;
  start_at?: number | null;
  position?: number;
  labels?: string[];
}

export interface PatchTaskInput {
  parent_task_id?: string | null;
  title?: string;
  description?: string;
  status?: TaskStatus;
  priority?: number;
  assignee_id?: string | null;
  due_at?: number | null;
  start_at?: number | null;
  position?: number;
}

export interface MoveTaskInput {
  status?: TaskStatus;
  before?: string;
  after?: string;
  position?: number;
}

export type DueFilter = 'overdue' | 'today' | 'week' | 'month';

export interface TaskQueryInput {
  project_id?: string;
  parent_task_id?: string;
  top_level_only?: boolean;
  statuses?: TaskStatus[];
  include_closed?: boolean;
  include_deferred?: boolean;
  include_deleted?: boolean;
  priorities?: number[];
  tags?: string[];
  tag_mode?: 'all' | 'any';
  assignee_id?: string;
  assignee_me?: boolean;
  unassigned?: boolean;
  due?: DueFilter;
  due_before?: number;
  due_after?: number;
  start_before?: number;
  start_after?: number;
  tz?: string;
  blocked?: boolean;
  deferred?: boolean;
  ready?: boolean;
  query?: string;
  sort?: string;
  order?: 'asc' | 'desc';
  limit?: number;
  cursor?: string;
  include?: TaskInclude[];
}

export interface TaskQueryResult {
  tasks: TaskView[];
  next_cursor?: string;
  has_more: boolean;
}

export interface BulkPatchItem extends PatchTaskInput {
  ref: string;
  if_match: string;
}

export interface BulkCompleteItem {
  ref: string;
  if_match: string;
}

export interface BulkItemError {
  status: number;
  code: string;
  title: string;
  detail: string;
  hint?: string;
  details?: Record<string, unknown>;
  current?: TaskView;
}

export interface BulkItemResult {
  index: number;
  ok: boolean;
  status: number;
  task?: TaskView;
  error?: BulkItemError;
}

export interface BulkTaskResponse {
  results: BulkItemResult[];
}

export interface DependenciesView {
  dependencies: TaskView[];
  dependents: TaskView[];
}

export interface WaitResult {
  reason: 'event' | 'timeout';
  events: EventView[];
}

export interface UpsertExternalRefInput {
  entity_type: EntityType;
  entity_id: string;
  provider: string;
  external_id: string;
  external_url?: string | null;
  metadata?: Record<string, unknown>;
}

export interface DeleteExternalRefInput {
  entity_type: EntityType;
  entity_id: string;
  provider: string;
  external_id: string;
}

export interface ProblemDetail {
  type: string;
  title: string;
  status: number;
  detail?: string;
  instance?: string;
  code: string;
  hint?: string;
  request_id?: string;
  details?: Record<string, unknown>;
  current?: TaskView;
}
