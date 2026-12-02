import { useEffect, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { Check, Plus } from 'lucide-react';
import { api } from '@/lib/api';
import {
  handleMutationError,
  queryKeys,
  useActors,
  useCreateLabel,
  useCreateProject,
  useCreateTask,
  useLabels,
  usePatchLabel,
  usePatchProject,
  useProjects,
} from '@/lib/queries';
import type { Label, Project, TaskStatus } from '@/lib/types';
import {
  cn,
  datetimeLocalToMs,
  LABEL_PALETTE,
  PRIORITY_META,
  STATUS_META,
  TASK_STATUSES,
} from '@/lib/utils';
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
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from './ui/select';
import { Textarea } from './ui/textarea';

export function CreateTaskDialog({
  open,
  onOpenChange,
  defaultProjectId,
  defaultStatus = 'todo',
  parentTaskId,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  defaultProjectId?: string;
  defaultStatus?: TaskStatus;
  parentTaskId?: string;
}) {
  const qc = useQueryClient();
  const { data: projects = [] } = useProjects(false);
  const { data: actors = [] } = useActors();
  const { data: allLabels = [] } = useLabels();
  const createTask = useCreateTask();

  const [projectId, setProjectId] = useState(defaultProjectId || '');
  const [title, setTitle] = useState('');
  const [description, setDescription] = useState('');
  const [status, setStatus] = useState<TaskStatus>(defaultStatus);
  const [priority, setPriority] = useState<number>(2);
  const [assigneeId, setAssigneeId] = useState<string>('unassigned');
  const [dueLocal, setDueLocal] = useState('');
  const [startLocal, setStartLocal] = useState('');
  const [selectedLabels, setSelectedLabels] = useState<string[]>([]);
  const [newLabelInput, setNewLabelInput] = useState('');
  const [submittingLabels, setSubmittingLabels] = useState(false);

  useEffect(() => {
    if (open) {
      setProjectId(defaultProjectId || projects[0]?.id || '');
      setStatus(defaultStatus);
      setTitle('');
      setDescription('');
      setPriority(2);
      setAssigneeId('unassigned');
      setDueLocal('');
      setStartLocal('');
      setSelectedLabels([]);
      setNewLabelInput('');
    } else {
      setSelectedLabels([]);
      setNewLabelInput('');
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, defaultProjectId, defaultStatus]);

  useEffect(() => {
    if (open && !projectId && projects[0]?.id) {
      setProjectId(projects[0].id);
    }
  }, [open, projectId, projects]);

  const toggleLabel = (name: string) => {
    setSelectedLabels((prev) =>
      prev.includes(name) ? prev.filter((x) => x !== name) : [...prev, name]
    );
  };

  const handleAddInlineLabel = () => {
    const trimmed = newLabelInput.trim();
    if (!trimmed) return;
    const existing = allLabels.find(
      (l) => l.name.toLowerCase() === trimmed.toLowerCase()
    );
    const canonical = existing ? existing.name : trimmed;
    setSelectedLabels((prev) =>
      prev.some((x) => x.toLowerCase() === canonical.toLowerCase())
        ? prev
        : [...prev, canonical]
    );
    setNewLabelInput('');
  };

  const customSelectedLabels = selectedLabels.filter(
    (name) => !allLabels.some((l) => l.name.toLowerCase() === name.toLowerCase())
  );

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!title.trim() || !projectId) return;
    const created = await createTask.mutateAsync({
      project_id: projectId,
      parent_task_id: parentTaskId || undefined,
      title: title.trim(),
      description: description.trim(),
      status,
      priority,
      assignee_id: assigneeId === 'unassigned' ? null : assigneeId,
      due_at: datetimeLocalToMs(dueLocal),
      start_at: datetimeLocalToMs(startLocal),
    });
    if (selectedLabels.length > 0) {
      setSubmittingLabels(true);
      try {
        await api.addTaskLabels(created.id, selectedLabels);
        await Promise.all([
          qc.invalidateQueries({ queryKey: queryKeys.tasksAllLists }),
          qc.invalidateQueries({ queryKey: queryKeys.labels }),
          qc.invalidateQueries({ queryKey: queryKeys.tasksAllDetails }),
        ]);
      } catch (err) {
        handleMutationError(qc, err);
      } finally {
        setSubmittingLabels(false);
      }
    }
    setSelectedLabels([]);
    setNewLabelInput('');
    onOpenChange(false);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-[520px]">
        <DialogHeader>
          <DialogTitle>
            {parentTaskId ? 'New Subtask' : 'New Task'}
          </DialogTitle>
          <DialogDescription>
            Create a task with optional priority, schedule, assignee, and
            labels.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="mt-3 flex flex-col gap-3">
          {projects.length === 0 ? (
            <div className="rounded-xl border border-[var(--border-hairline)] bg-[var(--bg-subtle)]/50 p-3 text-[12px] text-[var(--text-secondary)]">
              Create a project first in the sidebar before adding tasks.
            </div>
          ) : (
            <div className="grid grid-cols-2 gap-2.5">
              <div>
                <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
                  Project
                </label>
                <Select value={projectId} onValueChange={setProjectId}>
                  <SelectTrigger>
                    <SelectValue placeholder="Select project" />
                  </SelectTrigger>
                  <SelectContent>
                    {projects.map((p) => (
                      <SelectItem key={p.id} value={p.id}>
                        <span className="font-mono-id mr-1.5 text-[11px] text-[var(--text-secondary)]">
                          {p.key}
                        </span>
                        {p.name}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </div>

              <div>
                <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
                  Status
                </label>
                <Select
                  value={status}
                  onValueChange={(v) => setStatus(v as TaskStatus)}
                >
                  <SelectTrigger>
                    <SelectValue />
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
            </div>
          )}

          <div>
            <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
              Title
            </label>
            <Input
              autoFocus
              required
              placeholder="What needs to be done?"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
            />
          </div>

          <div>
            <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
              Description
            </label>
            <Textarea
              placeholder="Add context, acceptance criteria, or notes..."
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={3}
            />
          </div>

          <div className="grid grid-cols-2 gap-2.5">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
                Priority
              </label>
              <Select
                value={String(priority)}
                onValueChange={(v) => setPriority(Number(v))}
              >
                <SelectTrigger>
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
              <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
                Assignee
              </label>
              <Select value={assigneeId} onValueChange={setAssigneeId}>
                <SelectTrigger>
                  <SelectValue />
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
          </div>

          <div className="grid grid-cols-2 gap-2.5">
            <div>
              <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
                Start / Defer Until
              </label>
              <Input
                type="datetime-local"
                value={startLocal}
                onChange={(e) => setStartLocal(e.target.value)}
              />
            </div>
            <div>
              <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
                Due Date
              </label>
              <Input
                type="datetime-local"
                value={dueLocal}
                onChange={(e) => setDueLocal(e.target.value)}
              />
            </div>
          </div>

          <div>
            <label className="mb-1.5 block text-[11px] font-medium text-[var(--text-secondary)]">
              Labels
            </label>
            {(allLabels.length > 0 || customSelectedLabels.length > 0) && (
              <div className="mb-2 flex flex-wrap gap-1.5">
                {allLabels.map((lbl) => {
                  const active = selectedLabels.includes(lbl.name);
                  return (
                    <button
                      key={lbl.id}
                      type="button"
                      onClick={() => toggleLabel(lbl.name)}
                      className={cn(
                        'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-[11px] font-medium transition-colors cursor-pointer',
                        active
                          ? 'border-[var(--accent)] bg-[var(--accent-soft)] text-[var(--accent)] ring-1 ring-[var(--accent)]/25'
                          : 'border-[var(--border-hairline)] bg-[var(--bg-subtle)]/60 text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                      )}
                    >
                      <span
                        className="h-1.5 w-1.5 rounded-full shrink-0"
                        style={{ backgroundColor: lbl.color || '#6E6E73' }}
                      />
                      <span>{lbl.name}</span>
                      {active && <Check className="h-2.5 w-2.5 shrink-0" />}
                    </button>
                  );
                })}
                {customSelectedLabels.map((name) => (
                  <button
                    key={name}
                    type="button"
                    onClick={() => toggleLabel(name)}
                    className="inline-flex items-center gap-1.5 rounded-full border border-[var(--accent)] bg-[var(--accent-soft)] px-2.5 py-0.5 text-[11px] font-medium text-[var(--accent)] ring-1 ring-[var(--accent)]/25 transition-colors cursor-pointer"
                  >
                    <span
                      className="h-1.5 w-1.5 rounded-full shrink-0"
                      style={{ backgroundColor: LABEL_PALETTE[0] }}
                    />
                    <span>{name}</span>
                    <Check className="h-2.5 w-2.5 shrink-0" />
                  </button>
                ))}
              </div>
            )}
            <div className="flex gap-1.5">
              <Input
                placeholder="Type a new label name…"
                value={newLabelInput}
                onChange={(e) => setNewLabelInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    e.stopPropagation();
                    handleAddInlineLabel();
                  }
                }}
                className="h-8 text-[12px]"
              />
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={handleAddInlineLabel}
                disabled={!newLabelInput.trim()}
                className="h-8 shrink-0"
              >
                <Plus className="h-3.5 w-3.5" />
                Add
              </Button>
            </div>
          </div>

          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => onOpenChange(false)}
            >
              Cancel
            </Button>
            <Button
              type="submit"
              disabled={
                !title.trim() ||
                !projectId ||
                createTask.isPending ||
                submittingLabels
              }
            >
              {createTask.isPending || submittingLabels
                ? 'Creating…'
                : 'Create Task'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function ProjectDialog({
  open,
  onOpenChange,
  project,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  project?: Project | null;
}) {
  const createProject = useCreateProject();
  const patchProject = usePatchProject();

  const isEdit = Boolean(project);
  const [key, setKey] = useState('');
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');

  useEffect(() => {
    if (open) {
      setKey(project?.key ?? '');
      setName(project?.name ?? '');
      setDescription(project?.description ?? '');
    }
  }, [open, project]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    if (isEdit && project) {
      await patchProject.mutateAsync({
        id: project.id,
        input: { name: name.trim(), description: description.trim() },
      });
    } else {
      if (!key.trim()) return;
      await createProject.mutateAsync({
        key: key.trim().toUpperCase(),
        name: name.trim(),
        description: description.trim(),
      });
    }
    onOpenChange(false);
  };

  const pending = createProject.isPending || patchProject.isPending;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{isEdit ? 'Edit Project' : 'New Project'}</DialogTitle>
          <DialogDescription>
            {isEdit
              ? 'Update project details.'
              : 'Organize tasks under a short monospace key (e.g. ENG, OPS).'}
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="mt-3 flex flex-col gap-3">
          {!isEdit && (
            <div>
              <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
                Key
              </label>
              <Input
                autoFocus
                required
                maxLength={32}
                placeholder="ENG"
                className="font-mono-id uppercase"
                value={key}
                onChange={(e) => setKey(e.target.value.replace(/\s+/g, ''))}
              />
            </div>
          )}
          <div>
            <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
              Name
            </label>
            <Input
              autoFocus={isEdit}
              required
              placeholder="Core Platform"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div>
            <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
              Description
            </label>
            <Textarea
              placeholder="Optional project overview…"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={3}
            />
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => onOpenChange(false)}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={pending}>
              {pending ? 'Saving…' : isEdit ? 'Save Changes' : 'Create Project'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function LabelDialog({
  open,
  onOpenChange,
  label,
}: {
  open: boolean;
  onOpenChange: (v: boolean) => void;
  label?: Label | null;
}) {
  const createLabel = useCreateLabel();
  const patchLabel = usePatchLabel();

  const isEdit = Boolean(label);
  const [name, setName] = useState('');
  const [color, setColor] = useState(LABEL_PALETTE[0]);

  useEffect(() => {
    if (open) {
      setName(label?.name ?? '');
      setColor(label?.color || LABEL_PALETTE[0]);
    }
  }, [open, label]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    if (isEdit && label) {
      await patchLabel.mutateAsync({
        id: label.id,
        input: { name: name.trim(), color },
      });
    } else {
      await createLabel.mutateAsync({ name: name.trim(), color });
    }
    onOpenChange(false);
  };

  const pending = createLabel.isPending || patchLabel.isPending;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-w-[380px]">
        <DialogHeader>
          <DialogTitle>{isEdit ? 'Edit Label' : 'New Label'}</DialogTitle>
          <DialogDescription>
            Choose a name and accent dot color.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="mt-3 flex flex-col gap-3">
          <div>
            <label className="mb-1 block text-[11px] font-medium text-[var(--text-secondary)]">
              Name
            </label>
            <Input
              autoFocus
              required
              placeholder="bug, backend, urgent…"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div>
            <label className="mb-1.5 block text-[11px] font-medium text-[var(--text-secondary)]">
              Color
            </label>
            <div className="flex flex-wrap gap-2">
              {LABEL_PALETTE.map((c) => (
                <button
                  key={c}
                  type="button"
                  onClick={() => setColor(c)}
                  className={cn(
                    'h-6 w-6 rounded-full transition-transform cursor-pointer',
                    color === c &&
                      'ring-2 ring-offset-2 ring-[var(--accent)] scale-110'
                  )}
                  style={{ backgroundColor: c }}
                  aria-label={`Select color ${c}`}
                />
              ))}
            </div>
          </div>
          <DialogFooter>
            <Button
              type="button"
              variant="ghost"
              onClick={() => onOpenChange(false)}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={pending || !name.trim()}>
              {pending ? 'Saving…' : isEdit ? 'Save' : 'Create'}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
