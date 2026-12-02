import { useEffect, useState } from 'react';
import { useNavigate } from '@tanstack/react-router';
import {
  CheckCircle2,
  Clock,
  FolderPlus,
  Inbox,
  Lock,
  Moon,
  Plus,
  Search,
  Sun,
  Trash2,
} from 'lucide-react';
import { useProjects, useTasksQuery } from '@/lib/queries';
import { StatusIcon } from './StatusIcon';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from './ui/dialog';

interface CommandPaletteProps {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  theme: 'light' | 'dark';
  onToggleTheme: () => void;
  onNewTask: () => void;
  onNewProject: () => void;
  onOpenTask: (ref: string) => void;
}

export function CommandPalette({
  open,
  onOpenChange,
  theme,
  onToggleTheme,
  onNewTask,
  onNewProject,
  onOpenTask,
}: CommandPaletteProps) {
  const navigate = useNavigate();
  const [query, setQuery] = useState('');
  const [debounced, setDebounced] = useState('');

  useEffect(() => {
    const t = setTimeout(() => setDebounced(query.trim()), 150);
    return () => clearTimeout(t);
  }, [query]);

  useEffect(() => {
    if (open) setQuery('');
  }, [open]);

  const { data: projects = [] } = useProjects(false);
  const { data: searchResult } = useTasksQuery(
    {
      query: debounced || undefined,
      include_closed: true,
      include_deferred: true,
      limit: 8,
    },
    { enabled: open }
  );

  const matchingProjects = projects.filter(
    (p) =>
      !query.trim() ||
      p.name.toLowerCase().includes(query.toLowerCase()) ||
      p.key.toLowerCase().includes(query.toLowerCase())
  );

  const tasks = searchResult?.tasks ?? [];

  const go = (to: string) => {
    onOpenChange(false);
    void navigate({ to });
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent
        hideClose
        className="max-w-[540px] overflow-hidden p-0 top-[24%] translate-y-0"
      >
        <DialogTitle className="sr-only">Command Palette</DialogTitle>
        <DialogDescription className="sr-only">
          Search tasks, jump to projects or views, and run quick actions
        </DialogDescription>

        {/* Search Input */}
        <div className="flex items-center gap-2.5 border-b border-[var(--border-hairline)] px-4 py-3">
          <Search className="h-4 w-4 shrink-0 text-[var(--text-tertiary)]" />
          <input
            autoFocus
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search tasks, jump to projects, or run a command…"
            className="w-full bg-transparent text-[14px] text-[var(--text-primary)] placeholder:text-[var(--text-tertiary)] outline-none"
          />
          <kbd className="rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--text-tertiary)]">
            ESC
          </kbd>
        </div>

        <div className="max-h-[380px] overflow-y-auto p-2">
          {/* Quick Actions */}
          <div className="mb-2">
            <div className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)]">
              Actions
            </div>
            <PaletteRow
              icon={<Plus className="h-4 w-4 text-[var(--accent)]" />}
              label="New Task"
              shortcut="N"
              onClick={() => {
                onOpenChange(false);
                onNewTask();
              }}
            />
            <PaletteRow
              icon={<FolderPlus className="h-4 w-4 text-[var(--text-secondary)]" />}
              label="New Project"
              onClick={() => {
                onOpenChange(false);
                onNewProject();
              }}
            />
            <PaletteRow
              icon={
                theme === 'dark' ? (
                  <Sun className="h-4 w-4 text-[var(--warning)]" />
                ) : (
                  <Moon className="h-4 w-4 text-[var(--text-secondary)]" />
                )
              }
              label={`Switch to ${theme === 'dark' ? 'Light' : 'Dark'} Mode`}
              onClick={() => {
                onToggleTheme();
                onOpenChange(false);
              }}
            />
          </div>

          {/* Matching Tasks */}
          {tasks.length > 0 && (
            <div className="mb-2">
              <div className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)]">
                {debounced ? 'Matching Tasks' : 'Recent Tasks'}
              </div>
              {tasks.map((t) => (
                <PaletteRow
                  key={t.id}
                  icon={<StatusIcon status={t.status} className="h-4 w-4" />}
                  label={t.title}
                  prefix={t.readable_id}
                  onClick={() => {
                    onOpenChange(false);
                    onOpenTask(t.readable_id);
                  }}
                />
              ))}
            </div>
          )}

          {/* Projects */}
          {matchingProjects.length > 0 && (
            <div className="mb-2">
              <div className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)]">
                Projects
              </div>
              {matchingProjects.map((p) => (
                <PaletteRow
                  key={p.id}
                  icon={
                    <span className="font-mono-id rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-semibold text-[var(--text-secondary)]">
                      {p.key}
                    </span>
                  }
                  label={p.name}
                  onClick={() => {
                    onOpenChange(false);
                    void navigate({
                      to: '/projects/$projectId',
                      params: { projectId: p.key },
                    });
                  }}
                />
              ))}
            </div>
          )}

          {/* Views */}
          <div>
            <div className="px-2 py-1 text-[10.5px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)]">
              Views
            </div>
            <PaletteRow
              icon={<Inbox className="h-4 w-4" />}
              label="All Tasks"
              onClick={() => go('/')}
            />
            <PaletteRow
              icon={<CheckCircle2 className="h-4 w-4" />}
              label="Ready Tasks"
              onClick={() => go('/ready')}
            />
            <PaletteRow
              icon={<Lock className="h-4 w-4" />}
              label="Blocked Tasks"
              onClick={() => go('/blocked')}
            />
            <PaletteRow
              icon={<Clock className="h-4 w-4" />}
              label="Deferred Tasks"
              onClick={() => go('/deferred')}
            />
            <PaletteRow
              icon={<Trash2 className="h-4 w-4" />}
              label="Trash"
              onClick={() => go('/trash')}
            />
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

function PaletteRow({
  icon,
  prefix,
  label,
  shortcut,
  onClick,
}: {
  icon: React.ReactNode;
  prefix?: string;
  label: string;
  shortcut?: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] text-[var(--text-primary)] hover:bg-[var(--accent)] hover:text-white group cursor-pointer"
    >
      <div className="flex min-w-0 items-center gap-2.5">
        <span className="shrink-0">{icon}</span>
        {prefix && (
          <span className="font-mono-id shrink-0 text-[11px] opacity-65">
            {prefix}
          </span>
        )}
        <span className="truncate font-medium">{label}</span>
      </div>
      {shortcut && (
        <kbd className="rounded bg-[var(--bg-subtle)] px-1.5 py-0.5 text-[10px] font-medium text-[var(--text-tertiary)] group-hover:bg-white/20 group-hover:text-white">
          {shortcut}
        </kbd>
      )}
    </button>
  );
}
