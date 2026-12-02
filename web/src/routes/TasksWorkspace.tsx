import { useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useSearch } from '@tanstack/react-router';
import { Loader2 } from 'lucide-react';
import { BoardView } from '@/components/BoardView';
import { CreateTaskDialog, ProjectDialog } from '@/components/Dialogs';
import { ListView } from '@/components/ListView';
import { TaskInspector } from '@/components/TaskInspector';
import {
  DEFAULT_FILTERS,
  type FilterState,
  TaskToolbar,
} from '@/components/TaskToolbar';
import { useProjects, useTasksQuery } from '@/lib/queries';
import type { TaskQueryInput, TaskStatus } from '@/lib/types';

export type WorkspaceMode =
  | 'all'
  | 'ready'
  | 'blocked'
  | 'deferred'
  | 'trash'
  | 'project';

interface TasksWorkspaceProps {
  mode: WorkspaceMode;
  projectId?: string;
  sidebarCollapsed: boolean;
  onExpandSidebar: () => void;
  activeLabelFilter?: string;
}

export function TasksWorkspace({
  mode,
  projectId,
  sidebarCollapsed,
  onExpandSidebar,
  activeLabelFilter,
}: TasksWorkspaceProps) {
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as {
    task?: string;
    view?: 'board' | 'list';
  };

  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const [searchQuery, setSearchQuery] = useState('');
  const [debouncedQuery, setDebouncedQuery] = useState('');
  const [filters, setFilters] = useState<FilterState>(DEFAULT_FILTERS);
  const [viewMode, setViewMode] = useState<'board' | 'list'>(
    search.view ?? (mode === 'trash' ? 'list' : 'board')
  );

  const [createTaskOpen, setCreateTaskOpen] = useState(false);
  const [createTaskDefaultStatus, setCreateTaskDefaultStatus] =
    useState<TaskStatus>('todo');
  const [createProjectOpen, setCreateProjectOpen] = useState(false);

  const { data: projects = [] } = useProjects(true);
  const activeProject = useMemo(
    () =>
      projectId
        ? projects.find((p) => p.id === projectId || p.key === projectId)
        : undefined,
    [projects, projectId]
  );

  useEffect(() => {
    const t = setTimeout(() => setDebouncedQuery(searchQuery.trim()), 180);
    return () => clearTimeout(t);
  }, [searchQuery]);

  // Global keyboard shortcuts: / for search, N for New Task
  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      const target = e.target as HTMLElement | null;
      const isInput =
        target &&
        (target.tagName === 'INPUT' ||
          target.tagName === 'TEXTAREA' ||
          target.tagName === 'SELECT' ||
          target.isContentEditable);

      if (isInput) return;

      if (e.key === '/' && !e.metaKey && !e.ctrlKey) {
        e.preventDefault();
        searchInputRef.current?.focus();
      } else if (
        (e.key === 'n' || e.key === 'N') &&
        !e.metaKey &&
        !e.ctrlKey &&
        !e.altKey
      ) {
        e.preventDefault();
        setCreateTaskDefaultStatus('todo');
        setCreateTaskOpen(true);
      }
    };
    window.addEventListener('keydown', handler);
    return () => window.removeEventListener('keydown', handler);
  }, []);

  const mergedTags = useMemo(() => {
    const set = new Set(filters.tags);
    if (activeLabelFilter) set.add(activeLabelFilter);
    return Array.from(set);
  }, [filters.tags, activeLabelFilter]);

  const queryInput = useMemo<TaskQueryInput>(() => {
    const q: TaskQueryInput = {
      include: ['labels', 'subtasks'],
      limit: 200,
      sort: viewMode === 'board' ? 'position' : 'created_at',
      order: viewMode === 'board' ? 'asc' : 'desc',
    };

    if (mode === 'project' && projectId) {
      q.project_id = activeProject?.id || projectId;
    }
    if (mode === 'ready') {
      q.ready = true;
    }
    if (mode === 'blocked') {
      q.blocked = true;
    }
    if (mode === 'deferred') {
      q.deferred = true;
    }
    if (mode === 'trash') {
      q.include_deleted = true;
      q.include_closed = true;
      q.include_deferred = true;
    } else {
      q.include_closed =
        filters.includeClosed || viewMode === 'board';
      q.include_deferred =
        filters.includeDeferred || mode === 'deferred';
    }

    if (filters.statuses.length > 0) q.statuses = filters.statuses;
    if (filters.priorities.length > 0) q.priorities = filters.priorities;
    if (filters.assigneeMode === 'me') q.assignee_me = true;
    if (filters.assigneeMode === 'unassigned') q.unassigned = true;
    if (filters.assigneeMode === 'actor' && filters.assigneeId) {
      q.assignee_id = filters.assigneeId;
    }
    if (mergedTags.length > 0) q.tags = mergedTags;
    if (filters.due) q.due = filters.due;
    if (filters.topLevelOnly) q.top_level_only = true;
    if (debouncedQuery) q.query = debouncedQuery;

    return q;
  }, [mode, projectId, activeProject?.id, filters, mergedTags, debouncedQuery, viewMode]);

  const { data, isLoading } = useTasksQuery(queryInput);

  const tasks = useMemo(() => {
    const list = data?.tasks ?? [];
    if (mode === 'trash') {
      return list.filter((t) => Boolean(t.deleted_at));
    }
    return list;
  }, [data?.tasks, mode]);

  const openTaskInspector = (ref: string) => {
    void navigate({
      search: (prev: Record<string, unknown>) => ({ ...prev, task: ref }),
    } as never);
  };

  const closeTaskInspector = () => {
    void navigate({
      search: (prev: Record<string, unknown>) => {
        const next = { ...prev };
        delete next.task;
        return next;
      },
    } as never);
  };

  const viewTitle = useMemo(() => {
    switch (mode) {
      case 'all':
        return 'All Tasks';
      case 'ready':
        return 'Ready';
      case 'blocked':
        return 'Blocked';
      case 'deferred':
        return 'Deferred';
      case 'trash':
        return 'Trash';
      case 'project':
        return activeProject?.name || projectId || 'Project';
    }
  }, [mode, activeProject?.name, projectId]);

  const effectiveViewMode = mode === 'trash' ? 'list' : viewMode;

  // The board hides the `cancelled` column unless closed tasks are included, so
  // the header count must drop cancelled tasks to match the rendered columns.
  const toolbarCount = useMemo(() => {
    if (effectiveViewMode === 'board' && !filters.includeClosed) {
      return tasks.filter((t) => t.status !== 'cancelled').length;
    }
    return tasks.length;
  }, [tasks, effectiveViewMode, filters.includeClosed]);

  return (
    <div className="flex min-w-0 flex-1 flex-col overflow-hidden">
      <TaskToolbar
        title={viewTitle}
        subtitle={mode === 'project' ? activeProject?.key : undefined}
        count={toolbarCount}
        viewMode={effectiveViewMode}
        onViewModeChange={setViewMode}
        hideViewSwitcher={mode === 'trash'}
        searchQuery={searchQuery}
        onSearchChange={setSearchQuery}
        searchInputRef={searchInputRef}
        filters={filters}
        onFiltersChange={setFilters}
        onNewTask={() => {
          setCreateTaskDefaultStatus('todo');
          setCreateTaskOpen(true);
        }}
        sidebarCollapsed={sidebarCollapsed}
        onExpandSidebar={onExpandSidebar}
      />

      {isLoading && tasks.length === 0 ? (
        <div className="flex flex-1 items-center justify-center text-[13px] text-[var(--text-secondary)]">
          <Loader2 className="mr-2 h-4 w-4 animate-spin" />
          Loading tasks…
        </div>
      ) : effectiveViewMode === 'board' ? (
        <BoardView
          tasks={tasks}
          includeClosed={filters.includeClosed}
          defaultProjectId={activeProject?.id || projects[0]?.id}
          selectedTaskRef={search.task}
          onSelectTask={openTaskInspector}
          onQuickCreateWithDialog={(status) => {
            setCreateTaskDefaultStatus(status);
            setCreateTaskOpen(true);
          }}
        />
      ) : (
        <ListView
          tasks={tasks}
          isTrash={mode === 'trash'}
          selectedTaskRef={search.task}
          onSelectTask={openTaskInspector}
        />
      )}

      <TaskInspector
        taskRef={search.task ?? null}
        onClose={closeTaskInspector}
        onSelectTask={openTaskInspector}
      />

      <CreateTaskDialog
        open={createTaskOpen}
        onOpenChange={setCreateTaskOpen}
        defaultProjectId={activeProject?.id}
        defaultStatus={createTaskDefaultStatus}
      />

      <ProjectDialog
        open={createProjectOpen}
        onOpenChange={setCreateProjectOpen}
      />
    </div>
  );
}
