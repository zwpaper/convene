package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
	"github.com/zwpaper/convene/internal/store/sqlcgen"
)

var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	opts := defaultCLIOptions()
	if hasJSONFlag(args) {
		opts.jsonHint = true
	}
	rootFS := flag.NewFlagSet("convene", flag.ContinueOnError)
	if opts.jsonHint {
		rootFS.SetOutput(io.Discard)
		rootFS.Usage = func() {}
	} else {
		rootFS.SetOutput(stderr)
	}
	registerGlobalFlags(rootFS, &opts)
	var showVersion bool
	rootFS.BoolVar(&showVersion, "version", false, "Print convene version")

	if err := rootFS.Parse(args); err != nil {
		if opts.jsonHint {
			return writeFlagError(err.Error(), &opts, stderr)
		}
		return 2
	}
	if showVersion {
		fmt.Fprintln(stdout, version)
		return 0
	}
	if !validateOutputFlag(&opts, stderr) {
		return 2
	}
	rest := rootFS.Args()
	if len(rest) == 0 {
		if isJSONErrorMode(&opts) {
			return writeUsageError("command is required", &opts, stderr)
		}
		printRootUsage(stderr)
		return 2
	}

	ctx := context.Background()
	cmd := rest[0]
	subArgs := rest[1:]

	switch cmd {
	case "version", "-v", "--version":
		fmt.Fprintln(stdout, version)
		return 0
	case "help", "-h", "--help":
		printRootUsage(stdout)
		return 0
	case "init":
		return runInit(ctx, &opts, subArgs, stdout, stderr)
	case "serve":
		return runServe(&opts, subArgs, stdout, stderr)
	case "board":
		return runBoard(ctx, &opts, subArgs, stdout, stderr)
	case "db":
		return runDB(ctx, &opts, subArgs, stdout, stderr)
	case "me":
		return runMe(ctx, &opts, subArgs, stdout, stderr)
	case "actors":
		return runActors(ctx, &opts, subArgs, stdout, stderr)
	case "project":
		return runProject(ctx, &opts, subArgs, stdout, stderr)
	case "label":
		return runLabel(ctx, &opts, subArgs, stdout, stderr)
	case "task":
		return runTask(ctx, &opts, subArgs, stdout, stderr)
	case "ref":
		return runRef(ctx, &opts, subArgs, stdout, stderr)
	default:
		if isJSONErrorMode(&opts) {
			return writeUsageError(fmt.Sprintf("unknown command %q", cmd), &opts, stderr)
		}
		fmt.Fprintf(stderr, "error: unknown command %q\n", cmd)
		printRootUsage(stderr)
		return 2
	}
}

func printRootUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: convene [global flags] <command> [args]

Global flags:
  --db               SQLite database file path (env CONVENE_DB)
  --cwd              Working directory for .convene/convene.db lookup (env CONVENE_CWD)
  --json             Shorthand for --output json
  --output           Output format: text | json (default text)

Commands:
  init               Initialize .convene/convene.db in cwd (or --cwd)
  serve              Start HTTP API + embedded Web UI server
  board              Render terminal Kanban board
  db backup          Write a consistent SQLite snapshot (VACUUM INTO)
  me                 Show active local actor & principal
  actors             List registered actors
  project            create | list | get | update | delete
  label              create | list | update | delete
  task               <ref> | create | list | query | get | patch | edit | complete |
                     reopen | assign | unassign | move | delete | restore |
                     bulk-complete | comment | comment-edit | comment-delete |
                     events | wait | label-add | label-rm | dep-add | dep-rm
  ref                upsert | lookup | list | delete`)
}

func runInit(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("init", opts, stderr)
	var projectKey, projectName string
	fs.StringVar(&projectKey, "project", "", "Optional initial project key")
	fs.StringVar(&projectName, "name", "", "Optional initial project name (defaults to project key)")
	if _, code := parseMixed(fs, args, opts, stderr); code != 0 {
		return code
	}

	dbPath, err := resolveInitDBPath(opts.db, opts.cwd)
	if err != nil {
		return writeError(err, opts, stderr)
	}

	st, err := openStoreAndMigrate(ctx, dbPath)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	defer func() { _ = st.Close() }()

	caller, err := identity.ResolveLocalUser(ctx, st, "", "")
	if err != nil {
		return writeError(err, opts, stderr)
	}

	var proj *sqlcgen.Project
	if strings.TrimSpace(projectKey) != "" {
		svc := service.New(st, nil)
		existing, getErr := svc.GetProject(ctx, projectKey)
		if getErr == nil {
			proj = &existing
		} else if errors.Is(getErr, service.ErrNotFound) {
			name := strings.TrimSpace(projectName)
			if name == "" {
				name = strings.TrimSpace(projectKey)
			}
			created, createErr := svc.CreateProject(ctx, caller, service.CreateProjectInput{
				Key:  projectKey,
				Name: name,
			})
			if createErr != nil {
				return writeError(createErr, opts, stderr)
			}
			proj = &created
		} else {
			return writeError(getErr, opts, stderr)
		}
	}

	if opts.output == "json" {
		out := map[string]any{
			"db_path": dbPath,
		}
		if proj != nil {
			out["project"] = proj
		}
		return writeJSONValue(out, stdout)
	}

	fmt.Fprintln(stdout, dbPath)
	return 0
}

func runDB(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "backup" {
		return writeUsageError("usage: convene db backup --out <dest> [--db <path>]", opts, stderr)
	}

	fs := newSubFlagSet("db backup", opts, stderr)
	var outPath string
	fs.StringVar(&outPath, "out", "", "Destination backup SQLite file path (required)")
	if _, code := parseMixed(fs, args[1:], opts, stderr); code != 0 {
		return code
	}
	if strings.TrimSpace(outPath) == "" {
		return writeUsageError("--out is required", opts, stderr)
	}

	dbPath, err := resolveDBPath(opts.db, opts.cwd)
	if err != nil {
		return writeError(err, opts, stderr)
	}

	info, err := os.Stat(dbPath)
	if err != nil {
		return writeError(fmt.Errorf("source database unavailable (%s): %w", dbPath, err), opts, stderr)
	}
	if info.IsDir() {
		return writeError(fmt.Errorf("source database path %q is a directory", dbPath), opts, stderr)
	}

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	defer func() { _ = st.Close() }()

	if err := st.BackupTo(ctx, outPath); err != nil {
		return writeError(err, opts, stderr)
	}

	if opts.output == "json" {
		return writeJSONValue(map[string]any{
			"db":  dbPath,
			"out": outPath,
		}, stdout)
	}
	fmt.Fprintf(stdout, "backed up %s -> %s\n", dbPath, outPath)
	return 0
}

func runMe(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("me", opts, stderr)
	if _, code := parseMixed(fs, args, opts, stderr); code != 0 {
		return code
	}

	app, err := openApp(ctx, opts)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	defer app.close()

	if opts.output == "json" {
		return writeJSONValue(map[string]any{
			"actor":     app.caller.Actor,
			"principal": app.caller.Principal,
		}, stdout)
	}

	fmt.Fprintf(stdout, "actor=%s (%s) email=%s id=%s\n",
		app.caller.Actor.Handle, app.caller.Actor.DisplayName, app.caller.Principal.ExternalID, app.caller.Actor.ID)
	return 0
}

func runActors(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("actors", opts, stderr)
	if _, code := parseMixed(fs, args, opts, stderr); code != 0 {
		return code
	}

	app, err := openApp(ctx, opts)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	defer app.close()

	actors, err := app.svc.ListActors(ctx)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	if actors == nil {
		actors = []sqlcgen.Actor{}
	}

	if opts.output == "json" {
		return writeJSONValue(map[string]any{
			"actors": actors,
		}, stdout)
	}
	for _, a := range actors {
		fmt.Fprintf(stdout, "%s\t%s\t%s\n", a.ID, a.Handle, a.DisplayName)
	}
	return 0
}

func runProject(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return writeUsageError("usage: convene project <create|list|get|update|delete> [flags]", opts, stderr)
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "create":
		fs := newSubFlagSet("project create", opts, stderr)
		var key, name, desc string
		fs.StringVar(&key, "key", "", "Project key (required)")
		fs.StringVar(&name, "name", "", "Project name (required)")
		fs.StringVar(&desc, "description", "", "Project description")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		if strings.TrimSpace(key) == "" || strings.TrimSpace(name) == "" {
			return writeUsageError("--key and --name are required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		proj, err := app.svc.CreateProject(ctx, app.caller, service.CreateProjectInput{
			Key: key, Name: name, Description: desc,
		})
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(proj, stdout)
		}
		printProject(stdout, proj)
		return 0

	case "list":
		fs := newSubFlagSet("project list", opts, stderr)
		var includeArchived bool
		fs.BoolVar(&includeArchived, "include-archived", false, "Include archived projects")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		projs, err := app.svc.ListProjects(ctx, includeArchived)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if projs == nil {
			projs = []sqlcgen.Project{}
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"projects": projs,
			}, stdout)
		}
		for _, p := range projs {
			printProject(stdout, p)
		}
		return 0

	case "get":
		fs := newSubFlagSet("project get", opts, stderr)
		var id string
		fs.StringVar(&id, "id", "", "Project ID or key")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if id == "" && len(pos) > 0 {
			id = pos[0]
		}
		if strings.TrimSpace(id) == "" {
			return writeUsageError("project ID or key is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		proj, err := app.svc.GetProject(ctx, id)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(proj, stdout)
		}
		printProject(stdout, proj)
		return 0

	case "update":
		fs := newSubFlagSet("project update", opts, stderr)
		var id string
		var name, desc optStringFlag
		var archived optBoolFlag
		fs.StringVar(&id, "id", "", "Project ID or key")
		fs.Var(&name, "name", "Updated project name")
		fs.Var(&desc, "description", "Updated project description")
		fs.Var(&archived, "archived", "Archive status (true|false)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if id == "" && len(pos) > 0 {
			id = pos[0]
		}
		if strings.TrimSpace(id) == "" {
			return writeUsageError("project ID or key is required", opts, stderr)
		}
		in := service.UpdateProjectInput{}
		if name.set {
			in.Name = &name.val
		}
		if desc.set {
			in.Description = &desc.val
		}
		if archived.set {
			in.Archived = &archived.val
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		proj, err := app.svc.UpdateProject(ctx, app.caller, id, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(proj, stdout)
		}
		printProject(stdout, proj)
		return 0

	case "delete":
		fs := newSubFlagSet("project delete", opts, stderr)
		var id string
		fs.StringVar(&id, "id", "", "Project ID or key")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if id == "" && len(pos) > 0 {
			id = pos[0]
		}
		if strings.TrimSpace(id) == "" {
			return writeUsageError("project ID or key is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		if err := app.svc.DeleteProject(ctx, app.caller, id); err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"deleted": true,
				"id":      id,
			}, stdout)
		}
		fmt.Fprintf(stdout, "deleted project %s\n", id)
		return 0

	default:
		return writeUsageError(fmt.Sprintf("unknown project subcommand %q", sub), opts, stderr)
	}
}

func runLabel(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return writeUsageError("usage: convene label <create|list|update|delete> [flags]", opts, stderr)
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "create":
		fs := newSubFlagSet("label create", opts, stderr)
		var name string
		var color optStringFlag
		fs.StringVar(&name, "name", "", "Label name")
		fs.Var(&color, "color", "Optional label color")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if name == "" && len(pos) > 0 {
			name = pos[0]
		}
		if strings.TrimSpace(name) == "" {
			return writeUsageError("label --name is required", opts, stderr)
		}
		var colorPtr *string
		if color.set {
			colorPtr = &color.val
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		lbl, err := app.svc.CreateLabel(ctx, name, colorPtr)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(lbl, stdout)
		}
		fmt.Fprintf(stdout, "%s\t%s\n", lbl.ID, lbl.Name)
		return 0

	case "list":
		fs := newSubFlagSet("label list", opts, stderr)
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		labels, err := app.svc.ListLabels(ctx)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if labels == nil {
			labels = []sqlcgen.Label{}
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"labels": labels,
			}, stdout)
		}
		for _, l := range labels {
			c := "-"
			if l.Color != nil {
				c = *l.Color
			}
			fmt.Fprintf(stdout, "%s\t%s\tcolor=%s\n", l.ID, l.Name, c)
		}
		return 0

	case "update":
		fs := newSubFlagSet("label update", opts, stderr)
		var (
			id         string
			name       optStringFlag
			color      optStringFlag
			clearColor bool
		)
		fs.StringVar(&id, "id", "", "Label ID or name")
		fs.Var(&name, "name", "Updated label name")
		fs.Var(&color, "color", "Updated label color")
		fs.BoolVar(&clearColor, "clear-color", false, "Clear label color")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if id == "" && len(pos) > 0 {
			id = pos[0]
		}
		if strings.TrimSpace(id) == "" {
			return writeUsageError("label ID or name is required", opts, stderr)
		}

		var in service.UpdateLabelInput
		if name.set {
			in.Name = &name.val
		}
		if clearColor {
			in.Color = service.PatchField[string]{Set: true, Value: nil}
		} else if color.set {
			v := color.val
			in.Color = service.PatchField[string]{Set: true, Value: &v}
		}
		if in.Name == nil && !in.Color.Set {
			return writeUsageError("--name, --color, or --clear-color is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		lbl, err := app.svc.UpdateLabel(ctx, id, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(lbl, stdout)
		}
		fmt.Fprintf(stdout, "%s\t%s\n", lbl.ID, lbl.Name)
		return 0

	case "delete":
		fs := newSubFlagSet("label delete", opts, stderr)
		var id string
		fs.StringVar(&id, "id", "", "Label ID or name")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if id == "" && len(pos) > 0 {
			id = pos[0]
		}
		if strings.TrimSpace(id) == "" {
			return writeUsageError("label ID or name is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		if err := app.svc.DeleteLabel(ctx, id); err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"deleted": true,
				"id":      id,
			}, stdout)
		}
		fmt.Fprintf(stdout, "deleted label %s\n", id)
		return 0

	default:
		return writeUsageError(fmt.Sprintf("unknown label subcommand %q", sub), opts, stderr)
	}
}

func isTaskSubcommand(s string) bool {
	switch s {
	case "create", "list", "query", "get", "patch", "edit",
		"complete", "reopen", "assign", "unassign", "move",
		"delete", "restore", "bulk-complete",
		"comment", "comment-edit", "comment-delete",
		"events", "wait", "label-add", "label-rm", "dep-add", "dep-rm":
		return true
	default:
		return false
	}
}

func firstNonGlobalTaskArg(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return a
		}
		trimmed := strings.TrimPrefix(a, "--")
		if trimmed == a {
			trimmed = strings.TrimPrefix(a, "-")
		}
		name, _, hasEq := strings.Cut(trimmed, "=")
		switch name {
		case "json":
			if !hasEq && i+1 < len(args) && (strings.EqualFold(args[i+1], "true") || strings.EqualFold(args[i+1], "false")) {
				i++
			}
		case "db", "cwd", "output":
			if !hasEq && i+1 < len(args) {
				i++
			}
		default:
			return ""
		}
	}
	return ""
}

func runTask(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return writeUsageError("usage: convene task <ref|create|list|query|get|patch|edit|complete|reopen|assign|unassign|move|delete|restore|bulk-complete|comment|comment-edit|comment-delete|events|wait|label-add|label-rm|dep-add|dep-rm> [flags]", opts, stderr)
	}
	if args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(stdout, "usage: convene task <ref|create|list|query|get|patch|edit|complete|reopen|assign|unassign|move|delete|restore|bulk-complete|comment|comment-edit|comment-delete|events|wait|label-add|label-rm|dep-add|dep-rm> [flags]")
		return 0
	}

	sub := args[0]
	subArgs := args[1:]

	if !isTaskSubcommand(sub) {
		cand := sub
		if strings.HasPrefix(sub, "-") {
			cand = firstNonGlobalTaskArg(args)
		}
		if cand != "" && isTaskSubcommand(cand) {
			sub = cand
			subArgs = removeFirstToken(args, cand)
		} else if cand != "" {
			if _, err := service.ParseTaskRef(cand); err == nil {
				sub = "get"
				subArgs = args
			} else {
				return writeUsageError(fmt.Sprintf("unknown task subcommand %q", sub), opts, stderr)
			}
		} else {
			return writeUsageError(fmt.Sprintf("unknown task subcommand %q", sub), opts, stderr)
		}
	}

	switch sub {
	case "create":
		fs := newSubFlagSet("task create", opts, stderr)
		var (
			project  string
			parent   optStringFlag
			title    string
			desc     string
			status   string
			priority optInt64Flag
			assignee optStringFlag
			dueAt    optTimestampFlag
			startAt  optTimestampFlag
			position optFloat64Flag
			labels   stringSliceFlag
			idemKey  string
		)
		fs.StringVar(&project, "project", "", "Project ID or key (required)")
		fs.Var(&parent, "parent", "Parent task reference (UUID, TASK-n, #n, n)")
		fs.StringVar(&title, "title", "", "Task title (required)")
		fs.StringVar(&desc, "description", "", "Task description")
		fs.StringVar(&status, "status", "", "Initial status (backlog|todo|in_progress|done|cancelled)")
		fs.Var(&priority, "priority", "Priority (0-4)")
		fs.Var(&assignee, "assignee", "Assignee actor ID")
		fs.Var(&dueAt, "due-at", "Due timestamp (epoch ms or RFC3339)")
		fs.Var(&startAt, "start-at", "Start timestamp (epoch ms or RFC3339)")
		fs.Var(&position, "position", "Initial position")
		fs.Var(&labels, "label", "Attach label (repeatable)")
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional idempotency key")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		if strings.TrimSpace(project) == "" || strings.TrimSpace(title) == "" {
			return writeUsageError("--project and --title are required", opts, stderr)
		}

		in := service.CreateTaskInput{
			ProjectID:   project,
			Title:       title,
			Description: desc,
			Status:      status,
			Labels:      labels,
		}
		if parent.set {
			in.ParentTaskID = &parent.val
		}
		if priority.set {
			in.Priority = &priority.val
		}
		if assignee.set {
			in.AssigneeID = &assignee.val
		}
		if dueAt.set {
			in.DueAt = &dueAt.val
		}
		if startAt.set {
			in.StartAt = &startAt.val
		}
		if position.set {
			in.Position = &position.val
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		res, err := app.svc.CreateTask(ctx, app.caller, in, buildCLIIdempotency(idemKey, "task.create", in))
		if err != nil {
			return writeError(err, opts, stderr)
		}
		task := res.Task
		if res.Replayed != nil {
			if err := json.Unmarshal(res.Replayed.Body, &task); err != nil {
				return writeError(err, opts, stderr)
			}
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "query", "list":
		fs := newSubFlagSet("task query", opts, stderr)
		var (
			project         string
			parent          string
			topLevelOnly    bool
			statuses        stringSliceFlag
			includeClosed   bool
			includeDeferred bool
			includeDeleted  bool
			priorities      int64SliceFlag
			tags            stringSliceFlag
			tagMode         string
			assignee        string
			assigneeMe      bool
			unassigned      bool
			due             string
			dueBefore       optTimestampFlag
			dueAfter        optTimestampFlag
			startBefore     optTimestampFlag
			startAfter      optTimestampFlag
			tz              string
			blocked         optBoolFlag
			deferred        optBoolFlag
			ready           optBoolFlag
			query           string
			sortExpr        string
			order           string
			limit           int
			cursor          string
			includes        stringSliceFlag
		)
		fs.StringVar(&project, "project", "", "Filter by project ID or key")
		fs.StringVar(&parent, "parent", "", "Filter by parent task reference")
		fs.BoolVar(&topLevelOnly, "top-level-only", false, "Only return tasks without a parent")
		fs.Var(&statuses, "status", "Filter by status (repeatable)")
		fs.BoolVar(&includeClosed, "include-closed", false, "Include done and cancelled tasks")
		fs.BoolVar(&includeDeferred, "include-deferred", false, "Include future-deferred tasks (start_at > now)")
		fs.BoolVar(&includeDeleted, "include-deleted", false, "Include soft-deleted tasks")
		fs.Var(&priorities, "priority", "Filter by priority 0-4 (repeatable)")
		fs.Var(&tags, "tag", "Filter by label name (repeatable)")
		fs.StringVar(&tagMode, "tag-mode", "", "Tag match mode: any | all")
		fs.StringVar(&assignee, "assignee", "", "Filter by assignee actor ID")
		fs.BoolVar(&assigneeMe, "assignee-me", false, "Filter tasks assigned to caller")
		fs.BoolVar(&unassigned, "unassigned", false, "Filter unassigned tasks")
		fs.StringVar(&due, "due", "", "Due filter: overdue | today | week | month")
		fs.Var(&dueBefore, "due-before", "Due before timestamp (epoch ms or RFC3339)")
		fs.Var(&dueAfter, "due-after", "Due after timestamp (epoch ms or RFC3339)")
		fs.Var(&startBefore, "start-before", "Start before timestamp (epoch ms or RFC3339)")
		fs.Var(&startAfter, "start-after", "Start after timestamp (epoch ms or RFC3339)")
		fs.StringVar(&tz, "tz", "", "IANA timezone for due windows (default UTC)")
		fs.Var(&blocked, "blocked", "Filter by blocked state (true|false)")
		fs.Var(&deferred, "deferred", "Filter by deferred state (true|false)")
		fs.Var(&ready, "ready", "Filter by ready state (true|false)")
		fs.StringVar(&query, "q", "", "Search query (text or TASK-n)")
		fs.StringVar(&query, "query", "", "Alias for --q")
		fs.StringVar(&sortExpr, "sort", "", "Sort expression (e.g. position:asc, number:asc)")
		fs.StringVar(&order, "order", "", "Sort direction (asc|desc)")
		fs.IntVar(&limit, "limit", 0, "Max results per page")
		fs.StringVar(&cursor, "cursor", "", "Pagination cursor")
		fs.Var(&includes, "include", "Include: labels, dependencies, external_refs, subtasks (repeatable or comma-separated)")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}

		in := service.TaskQueryInput{
			TaskQuery: store.TaskQuery{
				ProjectID:       project,
				ParentTaskID:    parent,
				TopLevelOnly:    topLevelOnly,
				Statuses:        statuses,
				IncludeClosed:   includeClosed,
				IncludeDeferred: includeDeferred,
				IncludeDeleted:  includeDeleted,
				Priorities:      priorities,
				Tags:            tags,
				TagMode:         tagMode,
				AssigneeID:      assignee,
				Unassigned:      unassigned,
				Due:             due,
				TZ:              tz,
				Query:           query,
				Sort:            sortExpr,
				Order:           order,
				Limit:           limit,
				Cursor:          cursor,
			},
			AssigneeMe: assigneeMe,
			Include:    includes,
		}
		if dueBefore.set {
			in.DueBefore = &dueBefore.val
		}
		if dueAfter.set {
			in.DueAfter = &dueAfter.val
		}
		if startBefore.set {
			in.StartBefore = &startBefore.val
		}
		if startAfter.set {
			in.StartAfter = &startAfter.val
		}
		if blocked.set {
			in.Blocked = &blocked.val
		}
		if deferred.set {
			in.Deferred = &deferred.val
		}
		if ready.set {
			in.Ready = &ready.val
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		res, err := app.svc.QueryTasks(ctx, app.caller, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(res, stdout)
		}
		for _, item := range orderTasksHierarchy(res.Tasks) {
			printTaskListItem(stdout, item)
		}
		if res.HasMore {
			fmt.Fprintf(stdout, "next_cursor=%s\n", res.NextCursor)
		}
		return 0

	case "get":
		fs := newSubFlagSet("task get", opts, stderr)
		var includes stringSliceFlag
		fs.Var(&includes, "include", "Include: labels, dependencies, external_refs, subtasks (repeatable or comma-separated)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		task, err := app.svc.GetTask(ctx, pos[0], includes...)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTaskDetailed(stdout, task)
		return 0

	case "patch", "edit":
		fs := newSubFlagSet("task patch", opts, stderr)
		var (
			ifMatch     string
			parent      optStringFlag
			clearParent bool
			title       optStringFlag
			desc        optStringFlag
			status      optStringFlag
			priority    optInt64Flag
			assignee    optStringFlag
			unassign    bool
			dueAt       optTimestampFlag
			clearDue    bool
			startAt     optTimestampFlag
			clearSt     bool
			position    optFloat64Flag
		)
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		fs.Var(&parent, "parent", "New parent task reference")
		fs.BoolVar(&clearParent, "clear-parent", false, "Clear parent_task_id")
		fs.Var(&title, "title", "New title")
		fs.Var(&desc, "description", "New description")
		fs.Var(&status, "status", "New status")
		fs.Var(&priority, "priority", "New priority (0-4)")
		fs.Var(&assignee, "assignee", "New assignee actor ID (empty string unassigns)")
		fs.BoolVar(&unassign, "unassign", false, "Clear assignee_id")
		fs.Var(&dueAt, "due-at", "New due timestamp (epoch ms or RFC3339)")
		fs.BoolVar(&clearDue, "clear-due", false, "Clear due_at")
		fs.Var(&startAt, "start-at", "New start timestamp (epoch ms or RFC3339)")
		fs.BoolVar(&clearSt, "clear-start", false, "Clear start_at")
		fs.Var(&position, "position", "New position")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		var in service.PatchTaskInput
		changed := false
		if clearParent || (parent.set && strings.TrimSpace(parent.val) == "") {
			in.ParentTaskID = service.PatchField[string]{Set: true, Value: nil}
			changed = true
		} else if parent.set {
			v := parent.val
			in.ParentTaskID = service.PatchField[string]{Set: true, Value: &v}
			changed = true
		}
		if title.set {
			in.Title = &title.val
			changed = true
		}
		if desc.set {
			in.Description = &desc.val
			changed = true
		}
		if status.set {
			in.Status = &status.val
			changed = true
		}
		if priority.set {
			in.Priority = &priority.val
			changed = true
		}
		if unassign || (assignee.set && strings.TrimSpace(assignee.val) == "") {
			in.AssigneeID = service.PatchField[string]{Set: true, Value: nil}
			changed = true
		} else if assignee.set {
			v := assignee.val
			in.AssigneeID = service.PatchField[string]{Set: true, Value: &v}
			changed = true
		}
		if clearDue {
			in.DueAt = service.PatchField[int64]{Set: true, Value: nil}
			changed = true
		} else if dueAt.set {
			v := dueAt.val
			in.DueAt = service.PatchField[int64]{Set: true, Value: &v}
			changed = true
		}
		if clearSt {
			in.StartAt = service.PatchField[int64]{Set: true, Value: nil}
			changed = true
		} else if startAt.set {
			v := startAt.val
			in.StartAt = service.PatchField[int64]{Set: true, Value: &v}
			changed = true
		}
		if position.set {
			in.Position = &position.val
			changed = true
		}
		if !changed {
			return writeUsageError("at least one field to patch must be provided", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ver, err := resolveTaskVersion(ctx, app.svc, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.PatchTask(ctx, app.caller, pos[0], ver, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "complete":
		fs := newSubFlagSet("task complete", opts, stderr)
		var ifMatch string
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ver, err := resolveTaskVersion(ctx, app.svc, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.CompleteTask(ctx, app.caller, pos[0], ver)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "reopen":
		fs := newSubFlagSet("task reopen", opts, stderr)
		var ifMatch, status string
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		fs.StringVar(&status, "status", "", "Target status (backlog|todo|in_progress)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ver, err := resolveTaskVersion(ctx, app.svc, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.ReopenTask(ctx, app.caller, pos[0], ver, status)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "assign":
		fs := newSubFlagSet("task assign", opts, stderr)
		var (
			ifMatch  string
			assignee string
			me       bool
		)
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		fs.StringVar(&assignee, "assignee", "", "Assignee actor ID")
		fs.BoolVar(&me, "me", false, "Assign to current actor")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if assignee == "" && len(pos) > 1 {
			assignee = pos[1]
		}
		if !me && strings.TrimSpace(assignee) == "" {
			return writeUsageError("--assignee <actor-id> or --me is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		if me {
			assignee = app.caller.Actor.ID
		}
		ver, err := resolveTaskVersion(ctx, app.svc, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.AssignTask(ctx, app.caller, pos[0], ver, assignee)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "unassign":
		fs := newSubFlagSet("task unassign", opts, stderr)
		var ifMatch string
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ver, err := resolveTaskVersion(ctx, app.svc, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.UnassignTask(ctx, app.caller, pos[0], ver)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "move":
		fs := newSubFlagSet("task move", opts, stderr)
		var (
			ifMatch  string
			status   optStringFlag
			before   optStringFlag
			after    optStringFlag
			position optFloat64Flag
		)
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		fs.Var(&status, "status", "Target status")
		fs.Var(&before, "before", "Place before task ref")
		fs.Var(&after, "after", "Place after task ref")
		fs.Var(&position, "position", "Explicit position")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		in := service.MoveTaskInput{}
		if status.set {
			in.Status = &status.val
		}
		if before.set {
			in.Before = &before.val
		}
		if after.set {
			in.After = &after.val
		}
		if position.set {
			in.Position = &position.val
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ver, err := resolveTaskVersion(ctx, app.svc, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.MoveTask(ctx, app.caller, pos[0], ver, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "delete":
		fs := newSubFlagSet("task delete", opts, stderr)
		var ifMatch string
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ver, err := resolveTaskVersion(ctx, app.svc, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.DeleteTask(ctx, app.caller, pos[0], ver)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		fmt.Fprintf(stdout, "deleted %s (v%d)\n", task.ReadableID, task.Version)
		return 0

	case "restore":
		fs := newSubFlagSet("task restore", opts, stderr)
		var ifMatch string
		fs.StringVar(&ifMatch, "if-match", "", "Expected version ETag (auto-fetched if omitted)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ver, err := resolveDeletedTaskVersion(ctx, app.store, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		task, err := app.svc.RestoreTask(ctx, app.caller, pos[0], ver)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(task, stdout)
		}
		printTask(stdout, task)
		return 0

	case "bulk-complete":
		fs := newSubFlagSet("task bulk-complete", opts, stderr)
		var itemSpecs stringSliceFlag
		fs.Var(&itemSpecs, "item", "Task spec ref[:version] (repeatable)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		itemSpecs = append(itemSpecs, pos...)
		if len(itemSpecs) == 0 {
			return writeUsageError("at least one task ref[:version] is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		items := make([]service.BulkCompleteItem, 0, len(itemSpecs))
		for _, spec := range itemSpecs {
			ref, verStr := parseBulkCompleteSpec(spec)
			if strings.TrimSpace(verStr) == "" {
				if t, getErr := app.svc.GetTask(ctx, ref); getErr == nil {
					verStr = fmt.Sprintf("v%d", t.Version)
				} else {
					// Pass a syntactically valid version so BulkCompleteTasks attempts CompleteTask
					// and records the not_found/validation item error cleanly in res.Results.
					verStr = "v1"
				}
			}
			items = append(items, service.BulkCompleteItem{
				Ref:     ref,
				IfMatch: verStr,
			})
		}

		res, err := app.svc.BulkCompleteTasks(ctx, app.caller, items)
		if err != nil {
			return writeError(err, opts, stderr)
		}

		hasFailure := false
		for _, r := range res.Results {
			if !r.OK {
				hasFailure = true
				break
			}
		}

		if opts.output == "json" {
			if code := writeJSONValue(res, stdout); code != 0 {
				return code
			}
			if hasFailure {
				return 1
			}
			return 0
		}
		for _, r := range res.Results {
			if r.OK && r.Task != nil {
				fmt.Fprintf(stdout, "[%d] ok %s -> %s (v%d)\n", r.Index, r.Task.ReadableID, r.Task.Status, r.Task.Version)
			} else if r.Error != nil {
				fmt.Fprintf(stdout, "[%d] error (%d %s): %s\n", r.Index, r.Status, r.Error.Code, r.Error.Detail)
			}
		}
		if hasFailure {
			return 1
		}
		return 0

	case "comment":
		fs := newSubFlagSet("task comment", opts, stderr)
		var (
			body          string
			parentEventID optInt64Flag
			idemKey       string
		)
		fs.StringVar(&body, "body", "", "Comment body (required)")
		fs.Var(&parentEventID, "parent-event-id", "Optional parent comment event ID for threaded reply")
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional idempotency key")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if body == "" && len(pos) > 1 {
			body = pos[1]
		}
		if strings.TrimSpace(body) == "" {
			return writeUsageError("--body is required", opts, stderr)
		}
		var parentPtr *int64
		if parentEventID.set {
			parentPtr = &parentEventID.val
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		idem := buildCLIIdempotency(idemKey, "task.comment:"+pos[0], map[string]any{
			"body":            body,
			"parent_event_id": parentPtr,
		})
		res, err := app.svc.AddComment(ctx, app.caller, pos[0], body, parentPtr, idem)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		ev := res.Event
		if res.Replayed != nil {
			if err := json.Unmarshal(res.Replayed.Body, &ev); err != nil {
				return writeError(err, opts, stderr)
			}
		}
		if opts.output == "json" {
			return writeJSONValue(ev, stdout)
		}
		printEvent(stdout, ev)
		return 0

	case "comment-edit":
		fs := newSubFlagSet("task comment-edit", opts, stderr)
		var (
			eventID optInt64Flag
			body    string
		)
		fs.Var(&eventID, "event-id", "Comment event ID")
		fs.StringVar(&body, "body", "", "Updated comment body (required)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if !eventID.set && len(pos) > 1 {
			if err := eventID.Set(pos[1]); err != nil {
				return writeUsageError(fmt.Sprintf("invalid event ID %q", pos[1]), opts, stderr)
			}
		}
		if !eventID.set || eventID.val <= 0 {
			return writeUsageError("comment event ID is required", opts, stderr)
		}
		if strings.TrimSpace(body) == "" {
			return writeUsageError("--body is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ev, err := app.svc.UpdateComment(ctx, app.caller, pos[0], eventID.val, body)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(ev, stdout)
		}
		printEvent(stdout, ev)
		return 0

	case "comment-delete":
		fs := newSubFlagSet("task comment-delete", opts, stderr)
		var eventID optInt64Flag
		fs.Var(&eventID, "event-id", "Comment event ID")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if !eventID.set && len(pos) > 1 {
			if err := eventID.Set(pos[1]); err != nil {
				return writeUsageError(fmt.Sprintf("invalid event ID %q", pos[1]), opts, stderr)
			}
		}
		if !eventID.set || eventID.val <= 0 {
			return writeUsageError("comment event ID is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		if err := app.svc.DeleteComment(ctx, app.caller, pos[0], eventID.val); err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"deleted":  true,
				"event_id": eventID.val,
			}, stdout)
		}
		fmt.Fprintf(stdout, "deleted comment %d on %s\n", eventID.val, pos[0])
		return 0

	case "events":
		fs := newSubFlagSet("task events", opts, stderr)
		var (
			after    int64
			category string
			limit    int
		)
		fs.Int64Var(&after, "after", 0, "Return events with id > after")
		fs.StringVar(&category, "category", "", "Filter category: comment | activity | system")
		fs.IntVar(&limit, "limit", 0, "Max events to return")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		events, err := app.svc.QueryTaskEvents(ctx, pos[0], after, category, limit)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if events == nil {
			events = []service.EventView{}
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"events": events,
			}, stdout)
		}
		for _, ev := range events {
			printEvent(stdout, ev)
		}
		return 0

	case "wait":
		fs := newSubFlagSet("task wait", opts, stderr)
		var (
			after     int64
			timeoutMS optInt64Flag
		)
		fs.Int64Var(&after, "after", 0, "Wait for events with id > after")
		fs.Var(&timeoutMS, "timeout-ms", "Wait timeout in ms (0=poll once, omitted=30s, max=60000)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		var tPtr *int64
		if timeoutMS.set {
			tPtr = &timeoutMS.val
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		res, err := app.svc.WaitForTaskEvents(ctx, pos[0], after, tPtr)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			if code := writeJSONValue(res, stdout); code != 0 {
				return code
			}
		} else if res.Reason == "timeout" {
			fmt.Fprintln(stdout, "timeout")
		} else {
			for _, ev := range res.Events {
				printEvent(stdout, ev)
			}
		}
		switch res.Reason {
		case "event":
			return 0
		case "timeout":
			return 2
		default:
			return 1
		}

	case "label-add":
		fs := newSubFlagSet("task label-add", opts, stderr)
		var (
			labels  stringSliceFlag
			idemKey string
		)
		fs.Var(&labels, "label", "Label name (repeatable)")
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional idempotency key")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if len(pos) > 1 {
			labels = append(labels, pos[1:]...)
		}
		if len(labels) == 0 {
			return writeUsageError("at least one label is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		res, err := app.svc.AddTaskLabels(ctx, app.caller, pos[0], labels, buildCLIIdempotency(idemKey, "task.label-add:"+pos[0], labels))
		if err != nil {
			return writeError(err, opts, stderr)
		}
		out := res.Labels
		if res.Replayed != nil {
			var wrapped struct {
				Labels []sqlcgen.Label `json:"labels"`
			}
			if err := json.Unmarshal(res.Replayed.Body, &wrapped); err != nil {
				return writeError(err, opts, stderr)
			}
			out = wrapped.Labels
		}
		if out == nil {
			out = []sqlcgen.Label{}
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"labels": out,
			}, stdout)
		}
		names := make([]string, 0, len(out))
		for _, l := range out {
			names = append(names, l.Name)
		}
		fmt.Fprintln(stdout, strings.Join(names, ", "))
		return 0

	case "label-rm":
		fs := newSubFlagSet("task label-rm", opts, stderr)
		var label string
		fs.StringVar(&label, "label", "", "Label name")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if label == "" && len(pos) > 1 {
			label = pos[1]
		}
		if strings.TrimSpace(label) == "" {
			return writeUsageError("label name is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		if err := app.svc.RemoveTaskLabel(ctx, app.caller, pos[0], label); err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"removed": true,
				"label":   label,
			}, stdout)
		}
		fmt.Fprintf(stdout, "removed label %s\n", label)
		return 0

	case "dep-add":
		fs := newSubFlagSet("task dep-add", opts, stderr)
		var (
			dependsOn string
			idemKey   string
		)
		fs.StringVar(&dependsOn, "depends-on", "", "Blocking task ref")
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional idempotency key")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if dependsOn == "" && len(pos) > 1 {
			dependsOn = pos[1]
		}
		if strings.TrimSpace(dependsOn) == "" {
			return writeUsageError("dependency task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		res, err := app.svc.AddDependency(ctx, app.caller, pos[0], dependsOn, buildCLIIdempotency(idemKey, "task.dep-add:"+pos[0], dependsOn))
		if err != nil {
			return writeError(err, opts, stderr)
		}
		deps := res.Dependencies
		if res.Replayed != nil {
			if err := json.Unmarshal(res.Replayed.Body, &deps); err != nil {
				return writeError(err, opts, stderr)
			}
		}
		if opts.output == "json" {
			return writeJSONValue(deps, stdout)
		}
		fmt.Fprintf(stdout, "%s depends on %d task(s)\n", pos[0], len(deps.Dependencies))
		return 0

	case "dep-rm":
		fs := newSubFlagSet("task dep-rm", opts, stderr)
		var dependsOn string
		fs.StringVar(&dependsOn, "depends-on", "", "Blocking task ref")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			return writeUsageError("task reference is required", opts, stderr)
		}
		if dependsOn == "" && len(pos) > 1 {
			dependsOn = pos[1]
		}
		if strings.TrimSpace(dependsOn) == "" {
			return writeUsageError("dependency task reference is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		if err := app.svc.RemoveDependency(ctx, app.caller, pos[0], dependsOn); err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"removed":    true,
				"depends_on": dependsOn,
			}, stdout)
		}
		fmt.Fprintf(stdout, "removed dependency %s -> %s\n", pos[0], dependsOn)
		return 0

	default:
		return writeUsageError(fmt.Sprintf("unknown task subcommand %q", sub), opts, stderr)
	}
}

func runRef(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return writeUsageError("usage: convene ref <upsert|lookup|list|delete> [flags]", opts, stderr)
	}
	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "upsert":
		fs := newSubFlagSet("ref upsert", opts, stderr)
		var (
			entityType  string
			entityID    string
			provider    string
			externalID  string
			externalURL optStringFlag
			metadata    string
		)
		fs.StringVar(&entityType, "entity-type", "task", "Entity type: task | project")
		fs.StringVar(&entityID, "entity-id", "", "Entity ID or ref (required)")
		fs.StringVar(&provider, "provider", "", "External provider (required)")
		fs.StringVar(&externalID, "external-id", "", "External ID (required)")
		fs.Var(&externalURL, "external-url", "Optional external URL")
		fs.StringVar(&metadata, "metadata", "", "Optional JSON metadata")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		if strings.TrimSpace(entityID) == "" || strings.TrimSpace(provider) == "" || strings.TrimSpace(externalID) == "" {
			return writeUsageError("--entity-id, --provider, and --external-id are required", opts, stderr)
		}

		in := service.UpsertExternalRefInput{
			EntityType: entityType,
			EntityID:   entityID,
			Provider:   provider,
			ExternalID: externalID,
		}
		if externalURL.set {
			in.ExternalURL = &externalURL.val
		}
		if strings.TrimSpace(metadata) != "" {
			in.Metadata = json.RawMessage(metadata)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ref, err := app.svc.UpsertExternalRef(ctx, app.caller, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(ref, stdout)
		}
		fmt.Fprintf(stdout, "%s:%s -> %s %s\n", ref.Provider, ref.ExternalID, ref.EntityType, ref.EntityID)
		return 0

	case "lookup":
		fs := newSubFlagSet("ref lookup", opts, stderr)
		var (
			provider   string
			externalID string
			entityType string
		)
		fs.StringVar(&provider, "provider", "", "External provider (required)")
		fs.StringVar(&externalID, "external-id", "", "External ID (required)")
		fs.StringVar(&entityType, "entity-type", "task", "Entity type: task | project")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		if strings.TrimSpace(provider) == "" || strings.TrimSpace(externalID) == "" {
			return writeUsageError("--provider and --external-id are required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		ref, err := app.svc.LookupExternalRef(ctx, provider, externalID, entityType)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(ref, stdout)
		}
		fmt.Fprintf(stdout, "%s:%s -> %s %s\n", ref.Provider, ref.ExternalID, ref.EntityType, ref.EntityID)
		return 0

	case "list":
		fs := newSubFlagSet("ref list", opts, stderr)
		var (
			entityType string
			entityID   string
		)
		fs.StringVar(&entityType, "entity-type", "task", "Entity type: task | project")
		fs.StringVar(&entityID, "entity-id", "", "Entity ID or ref (required)")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if entityID == "" && len(pos) > 0 {
			entityID = pos[0]
		}
		if strings.TrimSpace(entityID) == "" {
			return writeUsageError("--entity-id is required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		refs, err := app.svc.ListExternalRefs(ctx, entityType, entityID)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if refs == nil {
			refs = []sqlcgen.ExternalRef{}
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"external_refs": refs,
			}, stdout)
		}
		for _, r := range refs {
			fmt.Fprintf(stdout, "%s:%s -> %s %s\n", r.Provider, r.ExternalID, r.EntityType, r.EntityID)
		}
		return 0

	case "delete":
		fs := newSubFlagSet("ref delete", opts, stderr)
		var (
			entityType string
			entityID   string
			provider   string
			externalID string
		)
		fs.StringVar(&entityType, "entity-type", "task", "Entity type: task | project")
		fs.StringVar(&entityID, "entity-id", "", "Entity ID or ref (required)")
		fs.StringVar(&provider, "provider", "", "External provider (required)")
		fs.StringVar(&externalID, "external-id", "", "External ID (required)")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		if strings.TrimSpace(entityID) == "" || strings.TrimSpace(provider) == "" || strings.TrimSpace(externalID) == "" {
			return writeUsageError("--entity-id, --provider, and --external-id are required", opts, stderr)
		}

		app, err := openApp(ctx, opts)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		defer app.close()

		err = app.svc.DeleteExternalRef(ctx, app.caller, service.DeleteExternalRefInput{
			EntityType: entityType,
			EntityID:   entityID,
			Provider:   provider,
			ExternalID: externalID,
		})
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			return writeJSONValue(map[string]any{
				"deleted": true,
			}, stdout)
		}
		fmt.Fprintf(stdout, "deleted ref %s:%s from %s %s\n", provider, externalID, entityType, entityID)
		return 0

	default:
		return writeUsageError(fmt.Sprintf("unknown ref subcommand %q", sub), opts, stderr)
	}
}

func removeFirstToken(args []string, tok string) []string {
	out := make([]string, 0, len(args)-1)
	removed := false
	for _, a := range args {
		if !removed && a == tok {
			removed = true
			continue
		}
		out = append(out, a)
	}
	return out
}

func printProject(w io.Writer, p sqlcgen.Project) {
	archived := ""
	if p.ArchivedAt != nil {
		archived = " [archived]"
	}
	fmt.Fprintf(w, "%s\t%s\t%s%s\n", p.Key, p.ID, p.Name, archived)
}

type orderedTask struct {
	Task             service.TaskView
	Depth            int
	ParentOutsideSet bool
}

func orderTasksHierarchy(tasks []service.TaskView) []orderedTask {
	if len(tasks) == 0 {
		return nil
	}
	byID := make(map[string]int, len(tasks))
	for i, t := range tasks {
		byID[t.ID] = i
	}

	children := make(map[string][]int)
	var roots []int
	for i, t := range tasks {
		if t.ParentTaskID != nil && *t.ParentTaskID != "" && *t.ParentTaskID != t.ID {
			if _, ok := byID[*t.ParentTaskID]; ok {
				children[*t.ParentTaskID] = append(children[*t.ParentTaskID], i)
				continue
			}
		}
		roots = append(roots, i)
	}

	out := make([]orderedTask, 0, len(tasks))
	visited := make([]bool, len(tasks))
	var visit func(idx int, depth int, parentOutside bool)
	visit = func(idx int, depth int, parentOutside bool) {
		if visited[idx] {
			return
		}
		visited[idx] = true
		t := tasks[idx]
		out = append(out, orderedTask{
			Task:             t,
			Depth:            depth,
			ParentOutsideSet: parentOutside,
		})
		for _, childIdx := range children[t.ID] {
			visit(childIdx, depth+1, false)
		}
	}

	for _, rIdx := range roots {
		t := tasks[rIdx]
		visit(rIdx, 0, t.ParentTaskID != nil && *t.ParentTaskID != "")
	}
	for i := range tasks {
		if !visited[i] {
			visit(i, 0, false)
		}
	}
	return out
}

func formatTaskAssignee(t service.TaskView) string {
	if t.AssigneeActor != nil && t.AssigneeActor.Handle != "" {
		return "@" + t.AssigneeActor.Handle
	}
	if t.AssigneeID != nil && *t.AssigneeID != "" {
		return *t.AssigneeID
	}
	return "-"
}

func formatTaskParentRef(t service.TaskView) string {
	if t.ParentReadableID != nil && *t.ParentReadableID != "" {
		return *t.ParentReadableID
	}
	if t.ParentTaskID != nil && *t.ParentTaskID != "" {
		return *t.ParentTaskID
	}
	return ""
}

func printTask(w io.Writer, t service.TaskView) {
	blocked := ""
	if t.IsBlocked {
		blocked = " [BLOCKED]"
	}
	fmt.Fprintf(w, "%s\t[%s]\tp%d\tv%d\tassignee=%s\t%s%s\n",
		t.ReadableID, t.Status, t.Priority, t.Version, formatTaskAssignee(t), t.Title, blocked)
}

func printTaskListItem(w io.Writer, item orderedTask) {
	t := item.Task
	prefix := ""
	if item.Depth > 0 {
		prefix = strings.Repeat("  ", item.Depth) + "└─ "
	}
	parentTag := ""
	if item.ParentOutsideSet {
		if pRef := formatTaskParentRef(t); pRef != "" {
			parentTag = fmt.Sprintf(" (parent=%s)", pRef)
		}
	}
	blocked := ""
	if t.IsBlocked {
		blocked = " [BLOCKED]"
	}
	fmt.Fprintf(w, "%s%s\t[%s]\tp%d\tv%d\tassignee=%s\t%s%s%s\n",
		prefix, t.ReadableID, t.Status, t.Priority, t.Version, formatTaskAssignee(t), t.Title, parentTag, blocked)
}

func parseBulkCompleteSpec(spec string) (ref string, ifMatch string) {
	idx := strings.LastIndex(spec, ":")
	if idx > 0 && idx < len(spec)-1 {
		suffix := strings.TrimSpace(spec[idx+1:])
		if strings.HasPrefix(suffix, "v") || strings.HasPrefix(suffix, "V") {
			if _, err := strconv.ParseInt(suffix[1:], 10, 64); err == nil {
				return spec[:idx], suffix
			}
		}
		if _, err := strconv.ParseInt(suffix, 10, 64); err == nil {
			return spec[:idx], suffix
		}
	}
	return spec, ""
}

func printTaskDetailed(w io.Writer, t service.TaskView) {
	printTask(w, t)
	fmt.Fprintf(w, "id=%s project=%s pos=%.2f\n", t.ID, t.ProjectID, t.Position)
	if pRef := formatTaskParentRef(t); pRef != "" {
		fmt.Fprintf(w, "parent=%s\n", pRef)
	}
	if t.Description != "" {
		fmt.Fprintf(w, "description: %s\n", t.Description)
	}
	if len(t.Labels) > 0 {
		names := make([]string, 0, len(t.Labels))
		for _, l := range t.Labels {
			names = append(names, l.Name)
		}
		fmt.Fprintf(w, "labels: %s\n", strings.Join(names, ", "))
	}
	if len(t.Dependencies) > 0 {
		deps := make([]string, 0, len(t.Dependencies))
		for _, d := range t.Dependencies {
			deps = append(deps, fmt.Sprintf("%s(%s)", d.ReadableID, d.Status))
		}
		fmt.Fprintf(w, "dependencies: %s\n", strings.Join(deps, ", "))
	}
	if len(t.Dependents) > 0 {
		deps := make([]string, 0, len(t.Dependents))
		for _, d := range t.Dependents {
			deps = append(deps, fmt.Sprintf("%s(%s)", d.ReadableID, d.Status))
		}
		fmt.Fprintf(w, "dependents: %s\n", strings.Join(deps, ", "))
	}
	if len(t.Subtasks) > 0 {
		subs := make([]string, 0, len(t.Subtasks))
		for _, sub := range t.Subtasks {
			subs = append(subs, fmt.Sprintf("%s(%s)", sub.ReadableID, sub.Status))
		}
		fmt.Fprintf(w, "subtasks: %s\n", strings.Join(subs, ", "))
	}
	if len(t.ExternalRefs) > 0 {
		for _, r := range t.ExternalRefs {
			fmt.Fprintf(w, "external_ref: %s:%s\n", r.Provider, r.ExternalID)
		}
	}
}

func printEvent(w io.Writer, ev service.EventView) {
	actor := ev.ActorID
	if ev.Actor != nil && ev.Actor.Handle != "" {
		actor = "@" + ev.Actor.Handle
	}
	fmt.Fprintf(w, "#%d\t[%s]\t%s\tactor=%s\t%s\n",
		ev.ID, ev.Category, ev.Type, actor, ev.Payload)
}
