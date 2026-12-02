import { useState } from 'react';
import { Link, useRouterState } from '@tanstack/react-router';
import { useQueryClient } from '@tanstack/react-query';
import {
  Archive,
  ArchiveRestore,
  Bot,
  CheckCircle2,
  Clock,
  Command,
  Inbox,
  Lock,
  Moon,
  MoreHorizontal,
  PanelLeftClose,
  Pencil,
  Plus,
  Sun,
  Tag,
  Trash2,
  User,
} from 'lucide-react';
import {
  getStoredActorProfile,
  setStoredActorProfile,
  validateActorProfile,
} from '@/lib/api';
import {
  useDeleteLabel,
  useDeleteProject,
  useHealthz,
  useLabels,
  useMe,
  usePatchProject,
  useProjects,
} from '@/lib/queries';
import type { Label, Project } from '@/lib/types';
import { cn, getInitials } from '@/lib/utils';
import { LabelDialog, ProjectDialog } from './Dialogs';
import { Button } from './ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from './ui/dropdown-menu';
import { Input } from './ui/input';
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover';
import { ScrollArea } from './ui/scroll-area';
import { Separator } from './ui/separator';
import { toast } from './ui/toast';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from './ui/tooltip';

interface SidebarProps {
  collapsed: boolean;
  onToggleCollapse: () => void;
  onOpenCommandPalette: () => void;
  theme: 'light' | 'dark';
  onToggleTheme: () => void;
  activeLabelFilter?: string;
  onToggleLabelFilter: (labelName: string) => void;
}

const GLOBAL_VIEWS = [
  { to: '/' as const, label: 'All Tasks', icon: Inbox },
  { to: '/ready' as const, label: 'Ready', icon: CheckCircle2 },
  { to: '/blocked' as const, label: 'Blocked', icon: Lock },
  { to: '/deferred' as const, label: 'Deferred', icon: Clock },
  { to: '/trash' as const, label: 'Trash', icon: Trash2 },
];

export function Sidebar({
  collapsed,
  onToggleCollapse,
  onOpenCommandPalette,
  theme,
  onToggleTheme,
  activeLabelFilter,
  onToggleLabelFilter,
}: SidebarProps) {
  const qc = useQueryClient();
  const pathname = useRouterState({ select: (s) => s.location.pathname });

  const [showArchived, setShowArchived] = useState(false);
  const [projectDialogOpen, setProjectDialogOpen] = useState(false);
  const [editingProject, setEditingProject] = useState<Project | null>(null);
  const [labelDialogOpen, setLabelDialogOpen] = useState(false);
  const [editingLabel, setEditingLabel] = useState<Label | null>(null);

  const [profileOpen, setProfileOpen] = useState(false);
  const [profileDraft, setProfileDraft] = useState(() =>
    getStoredActorProfile()
  );

  const { data: health, isError: healthError } = useHealthz();
  const { data: me } = useMe();
  const { data: projects = [] } = useProjects(showArchived);
  const { data: labels = [] } = useLabels();

  const patchProject = usePatchProject();
  const deleteProject = useDeleteProject();
  const deleteLabel = useDeleteLabel();

  const isHealthy = health?.status === 'ok' && !healthError;
  const activeProfile = getStoredActorProfile();
  const isAgentMode = me?.principal.kind === 'agent' || Boolean(activeProfile);

  const applyProfile = (val: string) => {
    const trimmed = val.trim();
    const err = validateActorProfile(trimmed);
    if (err) {
      toast.error('Invalid identity', { description: err });
      return;
    }
    setStoredActorProfile(trimmed);
    setProfileDraft(trimmed);
    setProfileOpen(false);
    qc.invalidateQueries();
    toast.success(
      trimmed ? `Acting as "${trimmed}"` : 'Switched to Human identity'
    );
  };

  if (collapsed) {
    return null;
  }

  return (
    <aside className="flex h-full w-[248px] shrink-0 flex-col border-r border-[var(--border-hairline)] bg-[var(--bg-sidebar)] backdrop-blur-xl select-none">
      {/* Top Header */}
      <div className="flex h-14 items-center justify-between px-3.5">
        <div className="flex items-center gap-2">
          <div className="flex h-6 w-6 items-center justify-center rounded-lg bg-[var(--accent)] text-white shadow-xs">
            <span className="text-[12px] font-bold tracking-tight">C</span>
          </div>
          <span className="text-[14px] font-semibold tracking-tight text-[var(--text-primary)]">
            Convene
          </span>
          <Tooltip>
            <TooltipTrigger asChild>
              <span
                className={cn(
                  'h-2 w-2 rounded-full transition-colors',
                  isHealthy
                    ? 'bg-[#34C759] shadow-[0_0_6px_rgba(52,199,89,0.6)]'
                    : 'bg-[#FF3B30]'
                )}
              />
            </TooltipTrigger>
            <TooltipContent>
              {isHealthy ? 'API Connected (/healthz ok)' : 'API Unavailable'}
            </TooltipContent>
          </Tooltip>
        </div>

        <div className="flex items-center gap-1">
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="sm"
                onClick={onOpenCommandPalette}
                className="h-7 px-1.5 text-[11px] text-[var(--text-secondary)]"
              >
                <Command className="h-3 w-3" />
                <span>K</span>
              </Button>
            </TooltipTrigger>
            <TooltipContent>Command Palette (⌘K)</TooltipContent>
          </Tooltip>
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon"
                onClick={onToggleCollapse}
                aria-label="Collapse sidebar"
              >
                <PanelLeftClose className="h-4 w-4" />
              </Button>
            </TooltipTrigger>
            <TooltipContent>Hide Sidebar</TooltipContent>
          </Tooltip>
        </div>
      </div>

      {/* Scrollable Nav */}
      <ScrollArea className="flex-1 px-2.5">
        <div className="flex flex-col gap-5 pb-4">
          {/* Global Views */}
          <nav className="flex flex-col gap-0.5">
            {GLOBAL_VIEWS.map((item) => {
              const Icon = item.icon;
              const active = pathname === item.to;
              return (
                <Link
                  key={item.to}
                  to={item.to}
                  className={cn(
                    'flex items-center gap-2.5 rounded-lg px-2.5 py-1.5 text-[13px] font-medium transition-colors',
                    active
                      ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                      : 'text-[var(--text-secondary)] hover:bg-black/[0.04] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.06]'
                  )}
                >
                  <Icon className="h-4 w-4 shrink-0" />
                  <span>{item.label}</span>
                </Link>
              );
            })}
          </nav>

          {/* Projects Section */}
          <div>
            <div className="mb-1 flex items-center justify-between px-2">
              <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)]">
                Projects
              </span>
              <div className="flex items-center gap-0.5">
                <button
                  type="button"
                  onClick={() => setShowArchived((v) => !v)}
                  className={cn(
                    'rounded px-1.5 py-0.5 text-[10px] font-medium transition-colors cursor-pointer',
                    showArchived
                      ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                      : 'text-[var(--text-tertiary)] hover:text-[var(--text-primary)]'
                  )}
                  title="Toggle archived projects"
                >
                  Archived
                </button>
                <button
                  type="button"
                  onClick={() => {
                    setEditingProject(null);
                    setProjectDialogOpen(true);
                  }}
                  className="rounded-md p-1 text-[var(--text-tertiary)] hover:bg-black/[0.05] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.07] cursor-pointer"
                  aria-label="New Project"
                  title="New Project"
                >
                  <Plus className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>

            {projects.length === 0 ? (
              <button
                type="button"
                onClick={() => {
                  setEditingProject(null);
                  setProjectDialogOpen(true);
                }}
                className="flex w-full items-center gap-2 rounded-lg border border-dashed border-[var(--border-strong)] px-2.5 py-2 text-[12px] text-[var(--text-tertiary)] hover:text-[var(--text-primary)] cursor-pointer"
              >
                <Plus className="h-3.5 w-3.5" />
                <span>New Project</span>
              </button>
            ) : (
              <div className="flex flex-col gap-0.5">
                {projects.map((proj) => {
                  const target = `/projects/${proj.key}`;
                  const active =
                    pathname === target ||
                    pathname === `/projects/${proj.id}`;
                  const isArchived = Boolean(proj.archived_at);

                  return (
                    <div
                      key={proj.id}
                      className={cn(
                        'group flex items-center justify-between rounded-lg pr-1 transition-colors',
                        active
                          ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                          : 'text-[var(--text-secondary)] hover:bg-black/[0.04] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.06]'
                      )}
                    >
                      <Link
                        to="/projects/$projectId"
                        params={{ projectId: proj.key }}
                        className="flex min-w-0 flex-1 items-center gap-2 px-2.5 py-1.5 text-[13px] font-medium"
                      >
                        <span
                          className={cn(
                            'font-mono-id shrink-0 rounded-md px-1.5 py-0.5 text-[10px] font-semibold',
                            active
                              ? 'bg-[var(--accent)] text-white'
                              : 'bg-black/[0.06] text-[var(--text-secondary)] dark:bg-white/[0.09]'
                          )}
                        >
                          {proj.key}
                        </span>
                        <span
                          className={cn(
                            'truncate',
                            isArchived && 'line-through opacity-60'
                          )}
                        >
                          {proj.name}
                        </span>
                      </Link>

                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <button
                            type="button"
                            className="rounded-md p-1 opacity-0 transition-opacity group-hover:opacity-100 hover:bg-black/[0.06] dark:hover:bg-white/[0.1] focus:opacity-100 cursor-pointer"
                            aria-label={`Project actions for ${proj.name}`}
                          >
                            <MoreHorizontal className="h-3.5 w-3.5" />
                          </button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end">
                          <DropdownMenuItem
                            onClick={() => {
                              setEditingProject(proj);
                              setProjectDialogOpen(true);
                            }}
                          >
                            <Pencil className="h-3.5 w-3.5" />
                            Edit Project
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            onClick={() =>
                              patchProject.mutate({
                                id: proj.id,
                                input: { archived: !isArchived },
                              })
                            }
                          >
                            {isArchived ? (
                              <>
                                <ArchiveRestore className="h-3.5 w-3.5" />
                                Unarchive
                              </>
                            ) : (
                              <>
                                <Archive className="h-3.5 w-3.5" />
                                Archive
                              </>
                            )}
                          </DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            destructive
                            onClick={() => {
                              if (
                                window.confirm(
                                  `Delete project "${proj.name}" (${proj.key}) and all of its tasks?`
                                )
                              ) {
                                deleteProject.mutate(proj.id);
                              }
                            }}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                            Delete Project
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  );
                })}
              </div>
            )}
          </div>

          {/* Labels Section */}
          <div>
            <div className="mb-1 flex items-center justify-between px-2">
              <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)]">
                Labels
              </span>
              <button
                type="button"
                onClick={() => {
                  setEditingLabel(null);
                  setLabelDialogOpen(true);
                }}
                className="rounded-md p-1 text-[var(--text-tertiary)] hover:bg-black/[0.05] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.07] cursor-pointer"
                aria-label="New Label"
                title="New Label"
              >
                <Plus className="h-3.5 w-3.5" />
              </button>
            </div>

            {labels.length === 0 ? (
              <div className="px-2.5 py-1 text-[12px] text-[var(--text-tertiary)]">
                No labels yet
              </div>
            ) : (
              <div className="flex flex-col gap-0.5">
                {labels.map((lbl) => {
                  const active = activeLabelFilter === lbl.name;
                  return (
                    <div
                      key={lbl.id}
                      className={cn(
                        'group flex items-center justify-between rounded-lg pr-1 transition-colors',
                        active
                          ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                          : 'text-[var(--text-secondary)] hover:bg-black/[0.04] hover:text-[var(--text-primary)] dark:hover:bg-white/[0.06]'
                      )}
                    >
                      <button
                        type="button"
                        onClick={() => onToggleLabelFilter(lbl.name)}
                        className="flex min-w-0 flex-1 items-center gap-2 px-2.5 py-1.5 text-left text-[13px] font-medium cursor-pointer"
                      >
                        <span
                          className="h-2 w-2 rounded-full shrink-0"
                          style={{ backgroundColor: lbl.color || '#6E6E73' }}
                        />
                        <span className="truncate">{lbl.name}</span>
                      </button>

                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <button
                            type="button"
                            className="rounded-md p-1 opacity-0 transition-opacity group-hover:opacity-100 hover:bg-black/[0.06] dark:hover:bg-white/[0.1] focus:opacity-100 cursor-pointer"
                            aria-label={`Label actions for ${lbl.name}`}
                          >
                            <MoreHorizontal className="h-3.5 w-3.5" />
                          </button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end">
                          <DropdownMenuItem
                            onClick={() => {
                              setEditingLabel(lbl);
                              setLabelDialogOpen(true);
                            }}
                          >
                            <Tag className="h-3.5 w-3.5" />
                            Edit Label
                          </DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            destructive
                            onClick={() => deleteLabel.mutate(lbl.id)}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                            Delete Label
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      </ScrollArea>

      <Separator />

      {/* Footer: Identity Card + Profile Switcher + Theme Toggle */}
      <div className="flex items-center justify-between gap-2 p-2.5">
        <Popover open={profileOpen} onOpenChange={setProfileOpen}>
          <PopoverTrigger asChild>
            <button
              type="button"
              className="flex min-w-0 flex-1 items-center gap-2 rounded-xl px-2 py-1.5 text-left transition-colors hover:bg-black/[0.05] dark:hover:bg-white/[0.07] cursor-pointer"
              title="Switch Actor Identity (X-Actor-Profile)"
            >
              {me?.actor.avatar_url ? (
                <img
                  src={me.actor.avatar_url}
                  alt={me.actor.display_name}
                  className="h-7 w-7 rounded-full object-cover shrink-0"
                />
              ) : (
                <div
                  className={cn(
                    'flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-[11px] font-semibold',
                    isAgentMode
                      ? 'bg-[var(--accent-soft)] text-[var(--accent)]'
                      : 'bg-black/8 dark:bg-white/12 text-[var(--text-primary)]'
                  )}
                >
                  {isAgentMode ? (
                    <Bot className="h-3.5 w-3.5" />
                  ) : me ? (
                    getInitials(me.actor.display_name || me.actor.handle)
                  ) : (
                    <User className="h-3.5 w-3.5" />
                  )}
                </div>
              )}
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1">
                  <span className="truncate text-[12px] font-semibold text-[var(--text-primary)]">
                    {me?.actor.display_name || 'Not signed in'}
                  </span>
                  {isAgentMode && (
                    <span className="shrink-0 rounded bg-[var(--accent-soft)] px-1 text-[9px] font-semibold uppercase text-[var(--accent)]">
                      Agent
                    </span>
                  )}
                </div>
                <div className="truncate text-[11px] text-[var(--text-tertiary)]">
                  {me ? `@${me.actor.handle}` : 'Disconnected'}
                </div>
              </div>
            </button>
          </PopoverTrigger>
          <PopoverContent align="start" side="top" className="w-72">
            <div className="flex flex-col gap-2.5">
              <div>
                <div className="text-[13px] font-semibold text-[var(--text-primary)]">
                  Actor Identity Switcher
                </div>
                <p className="text-[11px] text-[var(--text-secondary)]">
                  Sets the <code className="font-mono-id">X-Actor-Profile</code>{' '}
                  header so you can act directly as an agent identity or return
                  to your default Human identity.
                </p>
              </div>
              <div className="flex gap-1.5">
                <Button
                  type="button"
                  size="sm"
                  variant={!activeProfile ? 'default' : 'outline'}
                  className="flex-1"
                  onClick={() => applyProfile('')}
                >
                  <User className="h-3 w-3" />
                  Human
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={activeProfile === 'claude' ? 'default' : 'outline'}
                  className="flex-1"
                  onClick={() => applyProfile('claude')}
                >
                  <Bot className="h-3 w-3" />
                  claude
                </Button>
              </div>
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  applyProfile(profileDraft);
                }}
                className="flex gap-1.5"
              >
                <Input
                  placeholder="Custom actor (e.g. codex)"
                  value={profileDraft}
                  onChange={(e) => setProfileDraft(e.target.value)}
                  className="h-7 text-[12px]"
                />
                <Button type="submit" size="sm">
                  Apply
                </Button>
              </form>
            </div>
          </PopoverContent>
        </Popover>

        <Tooltip>
          <TooltipTrigger asChild>
            <Button
              variant="ghost"
              size="icon"
              onClick={onToggleTheme}
              aria-label="Toggle Light/Dark mode"
            >
              {theme === 'dark' ? (
                <Sun className="h-4 w-4" />
              ) : (
                <Moon className="h-4 w-4" />
              )}
            </Button>
          </TooltipTrigger>
          <TooltipContent>
            {theme === 'dark' ? 'Switch to Light Mode' : 'Switch to Dark Mode'}
          </TooltipContent>
        </Tooltip>
      </div>

      {/* Dialogs */}
      <ProjectDialog
        open={projectDialogOpen}
        onOpenChange={setProjectDialogOpen}
        project={editingProject}
      />
      <LabelDialog
        open={labelDialogOpen}
        onOpenChange={setLabelDialogOpen}
        label={editingLabel}
      />
    </aside>
  );
}
