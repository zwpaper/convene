import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from 'react';
import {
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  useNavigate,
  useParams,
  useSearch,
} from '@tanstack/react-router';
import { CommandPalette } from '@/components/CommandPalette';
import { CreateTaskDialog, ProjectDialog } from '@/components/Dialogs';
import { Sidebar } from '@/components/Sidebar';
import { Toaster } from '@/components/ui/toast';
import { TooltipProvider } from '@/components/ui/tooltip';
import { TasksWorkspace } from '@/routes/TasksWorkspace';

export interface WorkspaceSearch {
  task?: string;
  view?: 'board' | 'list';
  label?: string;
}

function validateWorkspaceSearch(
  search: Record<string, unknown>
): WorkspaceSearch {
  return {
    task: typeof search.task === 'string' && search.task ? search.task : undefined,
    view:
      search.view === 'board' || search.view === 'list'
        ? search.view
        : undefined,
    label:
      typeof search.label === 'string' && search.label
        ? search.label
        : undefined,
  };
}

function getInitialTheme(): 'light' | 'dark' {
  try {
    const saved = localStorage.getItem('convene.theme');
    if (saved === 'dark' || saved === 'light') return saved;
  } catch {
    // ignore
  }
  return 'light';
}

interface WorkspaceShellValue {
  sidebarCollapsed: boolean;
  toggleSidebar: () => void;
  expandSidebar: () => void;
}

const WorkspaceShellContext = createContext<WorkspaceShellValue | null>(null);

function useWorkspaceShell(): WorkspaceShellValue {
  const ctx = useContext(WorkspaceShellContext);
  if (!ctx) {
    throw new Error(
      'useWorkspaceShell must be used within a WorkspaceShellContext provider'
    );
  }
  return ctx;
}

function RootShellWithSync() {
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as WorkspaceSearch;

  const [theme, setTheme] = useState<'light' | 'dark'>(getInitialTheme);
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [cmdOpen, setCmdOpen] = useState(false);
  const [quickTaskOpen, setQuickTaskOpen] = useState(false);
  const [quickProjectOpen, setQuickProjectOpen] = useState(false);

  const toggleSidebar = useCallback(
    () => setSidebarCollapsed((v) => !v),
    []
  );
  const expandSidebar = useCallback(() => setSidebarCollapsed(false), []);
  const shellValue = useMemo<WorkspaceShellValue>(
    () => ({ sidebarCollapsed, toggleSidebar, expandSidebar }),
    [sidebarCollapsed, toggleSidebar, expandSidebar]
  );

  useEffect(() => {
    const root = document.documentElement;
    if (theme === 'dark') root.classList.add('dark');
    else root.classList.remove('dark');
    try {
      localStorage.setItem('convene.theme', theme);
    } catch {
      // ignore
    }
  }, [theme]);

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        setCmdOpen((v) => !v);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const toggleTheme = () =>
    setTheme((t) => (t === 'dark' ? 'light' : 'dark'));

  const toggleLabelFilter = (labelName: string) => {
    void navigate({
      search: (prev: WorkspaceSearch) => ({
        ...prev,
        label: prev.label === labelName ? undefined : labelName,
      }),
    } as never);
  };

  return (
    <WorkspaceShellContext.Provider value={shellValue}>
      <TooltipProvider delayDuration={300}>
        <div className="flex h-screen w-screen overflow-hidden bg-[var(--bg-canvas)] text-[var(--text-primary)]">
          <Sidebar
            collapsed={sidebarCollapsed}
            onToggleCollapse={toggleSidebar}
            onOpenCommandPalette={() => setCmdOpen(true)}
            theme={theme}
            onToggleTheme={toggleTheme}
            activeLabelFilter={search.label}
            onToggleLabelFilter={toggleLabelFilter}
          />

          <main className="flex min-w-0 flex-1 flex-col overflow-hidden">
            <Outlet />
          </main>
        </div>

        <CommandPalette
          open={cmdOpen}
          onOpenChange={setCmdOpen}
          theme={theme}
          onToggleTheme={toggleTheme}
          onNewTask={() => setQuickTaskOpen(true)}
          onNewProject={() => setQuickProjectOpen(true)}
          onOpenTask={(ref) =>
            void navigate({
              search: (prev: WorkspaceSearch) => ({ ...prev, task: ref }),
            } as never)
          }
        />

        <CreateTaskDialog
          open={quickTaskOpen}
          onOpenChange={setQuickTaskOpen}
        />
        <ProjectDialog
          open={quickProjectOpen}
          onOpenChange={setQuickProjectOpen}
        />
        <Toaster theme={theme} />
      </TooltipProvider>
    </WorkspaceShellContext.Provider>
  );
}

const rootRoute = createRootRoute({
  component: RootShellWithSync,
  validateSearch: validateWorkspaceSearch,
});

function AllTasksPage() {
  const search = useSearch({ from: '/' });
  const { sidebarCollapsed, expandSidebar } = useWorkspaceShell();
  return (
    <TasksWorkspace
      mode="all"
      sidebarCollapsed={sidebarCollapsed}
      onExpandSidebar={expandSidebar}
      activeLabelFilter={search.label}
    />
  );
}

function ReadyTasksPage() {
  const search = useSearch({ from: '/ready' });
  const { sidebarCollapsed, expandSidebar } = useWorkspaceShell();
  return (
    <TasksWorkspace
      mode="ready"
      sidebarCollapsed={sidebarCollapsed}
      onExpandSidebar={expandSidebar}
      activeLabelFilter={search.label}
    />
  );
}

function BlockedTasksPage() {
  const search = useSearch({ from: '/blocked' });
  const { sidebarCollapsed, expandSidebar } = useWorkspaceShell();
  return (
    <TasksWorkspace
      mode="blocked"
      sidebarCollapsed={sidebarCollapsed}
      onExpandSidebar={expandSidebar}
      activeLabelFilter={search.label}
    />
  );
}

function DeferredTasksPage() {
  const search = useSearch({ from: '/deferred' });
  const { sidebarCollapsed, expandSidebar } = useWorkspaceShell();
  return (
    <TasksWorkspace
      mode="deferred"
      sidebarCollapsed={sidebarCollapsed}
      onExpandSidebar={expandSidebar}
      activeLabelFilter={search.label}
    />
  );
}

function TrashTasksPage() {
  const search = useSearch({ from: '/trash' });
  const { sidebarCollapsed, expandSidebar } = useWorkspaceShell();
  return (
    <TasksWorkspace
      mode="trash"
      sidebarCollapsed={sidebarCollapsed}
      onExpandSidebar={expandSidebar}
      activeLabelFilter={search.label}
    />
  );
}

function ProjectWorkspacePage() {
  const { projectId } = useParams({ from: '/projects/$projectId' });
  const search = useSearch({ from: '/projects/$projectId' });
  const { sidebarCollapsed, expandSidebar } = useWorkspaceShell();
  return (
    <TasksWorkspace
      mode="project"
      projectId={projectId}
      sidebarCollapsed={sidebarCollapsed}
      onExpandSidebar={expandSidebar}
      activeLabelFilter={search.label}
    />
  );
}

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/',
  validateSearch: validateWorkspaceSearch,
  component: AllTasksPage,
});

const readyRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/ready',
  validateSearch: validateWorkspaceSearch,
  component: ReadyTasksPage,
});

const blockedRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/blocked',
  validateSearch: validateWorkspaceSearch,
  component: BlockedTasksPage,
});

const deferredRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/deferred',
  validateSearch: validateWorkspaceSearch,
  component: DeferredTasksPage,
});

const trashRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/trash',
  validateSearch: validateWorkspaceSearch,
  component: TrashTasksPage,
});

const projectRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: '/projects/$projectId',
  validateSearch: validateWorkspaceSearch,
  component: ProjectWorkspacePage,
});

const routeTree = rootRoute.addChildren([
  indexRoute,
  readyRoute,
  blockedRoute,
  deferredRoute,
  trashRoute,
  projectRoute,
]);

export const router = createRouter({
  routeTree,
  defaultPreload: 'intent',
});

declare module '@tanstack/react-router' {
  interface Register {
    router: typeof router;
  }
}
