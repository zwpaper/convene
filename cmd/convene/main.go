package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/client"
)

type cliOptions struct {
	url            string
	profile        string
	tailscaleLogin string
	tailscaleName  string
	request        bool
	output         string
}

func defaultCLIOptions() cliOptions {
	u := strings.TrimSpace(os.Getenv("CONVENE_URL"))
	if u == "" {
		u = "http://127.0.0.1:8080"
	}
	return cliOptions{
		url:            u,
		profile:        strings.TrimSpace(os.Getenv("CONVENE_PROFILE")),
		tailscaleLogin: strings.TrimSpace(os.Getenv("CONVENE_TAILSCALE_LOGIN")),
		tailscaleName:  strings.TrimSpace(os.Getenv("CONVENE_TAILSCALE_NAME")),
		output:         "text",
	}
}

func registerGlobalFlags(fs *flag.FlagSet, opts *cliOptions) {
	fs.StringVar(&opts.url, "url", opts.url, "Convene server URL (env CONVENE_URL)")
	fs.StringVar(&opts.profile, "profile", opts.profile, "Actor profile sent as X-Actor-Profile (env CONVENE_PROFILE)")
	fs.StringVar(&opts.profile, "as", opts.profile, "Alias for --profile")
	fs.StringVar(&opts.tailscaleLogin, "tailscale-login", opts.tailscaleLogin, "Tailscale-User-Login header (env CONVENE_TAILSCALE_LOGIN)")
	fs.StringVar(&opts.tailscaleName, "tailscale-name", opts.tailscaleName, "Tailscale-User-Name header (env CONVENE_TAILSCALE_NAME)")
	fs.BoolVar(&opts.request, "request", opts.request, "Print outgoing HTTP request to stderr")
	fs.StringVar(&opts.output, "output", opts.output, "Output format: text or json")
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	opts := defaultCLIOptions()
	rootFS := flag.NewFlagSet("convene", flag.ContinueOnError)
	rootFS.SetOutput(stderr)
	registerGlobalFlags(rootFS, &opts)

	if err := rootFS.Parse(args); err != nil {
		return 2
	}
	rest := rootFS.Args()
	if len(rest) == 0 {
		printRootUsage(stderr)
		return 2
	}

	if opts.output != "text" && opts.output != "json" {
		fmt.Fprintf(stderr, "error: invalid --output %q (expected text or json)\n", opts.output)
		return 2
	}

	newClient := func() *client.Client {
		return client.New(client.Config{
			BaseURL:        opts.url,
			Profile:        opts.profile,
			TailscaleLogin: opts.tailscaleLogin,
			TailscaleName:  opts.tailscaleName,
			DebugRequest:   opts.request,
			DebugWriter:    stderr,
		})
	}

	ctx := context.Background()
	cmd := rest[0]
	subArgs := rest[1:]

	switch cmd {
	case "help", "-h", "--help":
		printRootUsage(stdout)
		return 0
	case "health":
		return runHealth(ctx, &opts, newClient, subArgs, stdout, stderr)
	case "me":
		return runMe(ctx, &opts, newClient, subArgs, stdout, stderr)
	case "actors":
		return runActors(ctx, &opts, newClient, subArgs, stdout, stderr)
	case "project":
		return runProject(ctx, &opts, newClient, subArgs, stdout, stderr)
	case "label":
		return runLabel(ctx, &opts, newClient, subArgs, stdout, stderr)
	case "task":
		return runTask(ctx, &opts, newClient, subArgs, stdout, stderr)
	case "ref":
		return runRef(ctx, &opts, newClient, subArgs, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", cmd)
		printRootUsage(stderr)
		return 2
	}
}

func printRootUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: convene [global flags] <command> [args]

Global flags:
  --url              Server base URL (env CONVENE_URL, default http://127.0.0.1:8080)
  --profile, --as    Actor profile X-Actor-Profile (env CONVENE_PROFILE)
  --tailscale-login  Tailscale-User-Login header (env CONVENE_TAILSCALE_LOGIN)
  --tailscale-name   Tailscale-User-Name header (env CONVENE_TAILSCALE_NAME)
  --request          Pretty-print outgoing HTTP request to stderr
  --output           Output format: text | json (default text)

Commands:
  health             Check server /healthz
  me                 Show authenticated actor & principal
  actors             List registered actors
  project            create | list | get | update | delete
  label              create | list | update | delete
  task               create | query | get | patch | complete | reopen | assign |
                     unassign | move | delete | restore | bulk-complete |
                     comment | comment-edit | comment-delete | events | wait |
                     label-add | label-rm | dep-add | dep-rm
  ref                upsert | lookup | list | delete`)
}

func newSubFlagSet(name string, opts *cliOptions, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	registerGlobalFlags(fs, opts)
	return fs
}

func validateOutputFlag(opts *cliOptions, stderr io.Writer) bool {
	if opts.output != "text" && opts.output != "json" {
		fmt.Fprintf(stderr, "error: invalid --output %q (expected text or json)\n", opts.output)
		return false
	}
	return true
}

func parseMixed(fs *flag.FlagSet, args []string, opts *cliOptions, stderr io.Writer) ([]string, int) {
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		return nil, 2
	}
	if !validateOutputFlag(opts, stderr) {
		return nil, 2
	}
	return pos, 0
}

func parseInterspersedFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var (
		flagArgs []string
		posArgs  []string
	)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			posArgs = append(posArgs, a)
			continue
		}
		trimmed := strings.TrimPrefix(a, "--")
		if trimmed == a {
			trimmed = strings.TrimPrefix(a, "-")
		}
		name, _, hasEq := strings.Cut(trimmed, "=")
		f := fs.Lookup(name)
		if f == nil {
			// Let flag.FlagSet report standard error (including -h/--help).
			if err := fs.Parse([]string{a}); err != nil {
				return nil, err
			}
			continue
		}
		isBool := false
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			isBool = true
		}
		if hasEq {
			flagArgs = append(flagArgs, a)
		} else if isBool {
			if i+1 < len(args) && (strings.EqualFold(args[i+1], "true") || strings.EqualFold(args[i+1], "false")) {
				flagArgs = append(flagArgs, a+"="+strings.ToLower(args[i+1]))
				i++
			} else {
				flagArgs = append(flagArgs, a)
			}
		} else {
			flagArgs = append(flagArgs, a)
			if i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
		}
	}
	if err := fs.Parse(flagArgs); err != nil {
		return nil, err
	}
	return posArgs, nil
}

func writeError(err error, opts *cliOptions, stderr io.Writer) int {
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		if opts.output == "json" && len(bytes.TrimSpace(apiErr.RawBody)) > 0 {
			var pretty bytes.Buffer
			if json.Indent(&pretty, bytes.TrimSpace(apiErr.RawBody), "", "  ") == nil {
				fmt.Fprintln(stderr, pretty.String())
			} else {
				fmt.Fprintln(stderr, string(apiErr.RawBody))
			}
			return 1
		}
		if apiErr.StatusCode == 412 && apiErr.Problem != nil && apiErr.Problem.Current != nil {
			cur := apiErr.Problem.Current
			fmt.Fprintf(stderr, "conflict (412): %s (current version=v%d status=%s title=%q)\n",
				apiErr.Problem.Detail, cur.Version, cur.Status, cur.Title)
			if apiErr.Problem.Hint != "" {
				fmt.Fprintf(stderr, "hint: %s\n", apiErr.Problem.Hint)
			}
			return 1
		}
		fmt.Fprintf(stderr, "error: %s\n", apiErr.Error())
		return 1
	}
	fmt.Fprintf(stderr, "error: %v\n", err)
	return 1
}

func writeJSONOutput(raw client.RawResponse, stdout io.Writer) {
	trimmed := bytes.TrimSpace(raw.Body)
	if len(trimmed) == 0 {
		fmt.Fprintln(stdout, "{}")
		return
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, trimmed, "", "  ") == nil {
		fmt.Fprintln(stdout, pretty.String())
		return
	}
	fmt.Fprintln(stdout, string(trimmed))
}

func runHealth(ctx context.Context, opts *cliOptions, newClient func() *client.Client, args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("health", opts, stderr)
	if _, code := parseMixed(fs, args, opts, stderr); code != 0 {
		return code
	}
	res, raw, err := newClient().Health(ctx)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	if opts.output == "json" {
		writeJSONOutput(raw, stdout)
		return 0
	}
	fmt.Fprintln(stdout, res.Status)
	return 0
}

func runMe(ctx context.Context, opts *cliOptions, newClient func() *client.Client, args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("me", opts, stderr)
	if _, code := parseMixed(fs, args, opts, stderr); code != 0 {
		return code
	}
	res, raw, err := newClient().Me(ctx)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	if opts.output == "json" {
		writeJSONOutput(raw, stdout)
		return 0
	}
	profile := "<default>"
	if res.Actor.Profile != nil {
		profile = *res.Actor.Profile
	}
	fmt.Fprintf(stdout, "actor=%s (%s, profile=%s) principal=%s (%s)\n",
		res.Actor.Handle, res.Actor.ID, profile, res.Principal.ExternalID, res.Principal.ID)
	return 0
}

func runActors(ctx context.Context, opts *cliOptions, newClient func() *client.Client, args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("actors", opts, stderr)
	if _, code := parseMixed(fs, args, opts, stderr); code != 0 {
		return code
	}
	actors, raw, err := newClient().Actors(ctx)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	if opts.output == "json" {
		writeJSONOutput(raw, stdout)
		return 0
	}
	for _, a := range actors {
		prof := "-"
		if a.Profile != nil {
			prof = *a.Profile
		}
		fmt.Fprintf(stdout, "%s\t%s\tprofile=%s\t%s\n", a.ID, a.Handle, prof, a.DisplayName)
	}
	return 0
}

func runProject(ctx context.Context, opts *cliOptions, newClient func() *client.Client, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: convene project <create|list|get|update|delete> [flags]")
		return 2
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
			fmt.Fprintln(stderr, "error: --key and --name are required")
			return 2
		}
		proj, raw, err := newClient().CreateProject(ctx, client.CreateProjectInput{
			Key: key, Name: name, Description: desc,
		})
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
		projs, raw, err := newClient().ListProjects(ctx, includeArchived)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: project ID or key is required")
			return 2
		}
		proj, raw, err := newClient().GetProject(ctx, id)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: project ID or key is required")
			return 2
		}
		in := client.UpdateProjectInput{}
		if name.set {
			in.Name = &name.val
		}
		if desc.set {
			in.Description = &desc.val
		}
		if archived.set {
			in.Archived = &archived.val
		}
		proj, raw, err := newClient().UpdateProject(ctx, id, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: project ID or key is required")
			return 2
		}
		raw, err := newClient().DeleteProject(ctx, id)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		fmt.Fprintf(stdout, "deleted project %s\n", id)
		return 0

	default:
		fmt.Fprintf(stderr, "error: unknown project subcommand %q\n", sub)
		return 2
	}
}

func runLabel(ctx context.Context, opts *cliOptions, newClient func() *client.Client, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: convene label <create|list|update|delete> [flags]")
		return 2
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
			fmt.Fprintln(stderr, "error: label --name is required")
			return 2
		}
		var colorPtr *string
		if color.set {
			colorPtr = &color.val
		}
		lbl, raw, err := newClient().CreateLabel(ctx, name, colorPtr)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		fmt.Fprintf(stdout, "%s\t%s\n", lbl.ID, lbl.Name)
		return 0

	case "list":
		fs := newSubFlagSet("label list", opts, stderr)
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		labels, raw, err := newClient().ListLabels(ctx)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: label ID or name is required")
			return 2
		}
		patch := map[string]any{}
		if name.set {
			patch["name"] = name.val
		}
		if clearColor {
			patch["color"] = nil
		} else if color.set {
			patch["color"] = color.val
		}
		if len(patch) == 0 {
			fmt.Fprintln(stderr, "error: --name, --color, or --clear-color is required")
			return 2
		}
		lbl, raw, err := newClient().UpdateLabel(ctx, id, patch)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: label ID or name is required")
			return 2
		}
		raw, err := newClient().DeleteLabel(ctx, id)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		fmt.Fprintf(stdout, "deleted label %s\n", id)
		return 0

	default:
		fmt.Fprintf(stderr, "error: unknown label subcommand %q\n", sub)
		return 2
	}
}

func runTask(ctx context.Context, opts *cliOptions, newClient func() *client.Client, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: convene task <create|query|get|patch|complete|reopen|assign|unassign|move|delete|restore|bulk-complete|comment|comment-edit|comment-delete|events|wait|label-add|label-rm|dep-add|dep-rm> [flags]")
		return 2
	}
	sub := args[0]
	subArgs := args[1:]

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
		fs.Var(&parent, "parent", "Parent task reference (UUID, TASK-n, #n)")
		fs.StringVar(&title, "title", "", "Task title (required)")
		fs.StringVar(&desc, "description", "", "Task description")
		fs.StringVar(&status, "status", "", "Initial status (backlog|todo|in_progress|done|cancelled)")
		fs.Var(&priority, "priority", "Priority (0-4)")
		fs.Var(&assignee, "assignee", "Assignee actor ID")
		fs.Var(&dueAt, "due-at", "Due timestamp (epoch ms or RFC3339)")
		fs.Var(&startAt, "start-at", "Start timestamp (epoch ms or RFC3339)")
		fs.Var(&position, "position", "Initial position")
		fs.Var(&labels, "label", "Attach label (repeatable)")
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional Idempotency-Key header")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		if strings.TrimSpace(project) == "" || strings.TrimSpace(title) == "" {
			fmt.Fprintln(stderr, "error: --project and --title are required")
			return 2
		}
		in := client.CreateTaskInput{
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
		task, raw, err := newClient().CreateTask(ctx, in, idemKey)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		printTask(stdout, task)
		return 0

	case "query":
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
		fs.StringVar(&query, "q", "", "FTS5 search query")
		fs.StringVar(&query, "query", "", "Alias for --q")
		fs.StringVar(&sortExpr, "sort", "", "Sort expression (e.g. position:asc, number:asc)")
		fs.StringVar(&order, "order", "", "Sort direction (asc|desc)")
		fs.IntVar(&limit, "limit", 0, "Max results per page")
		fs.StringVar(&cursor, "cursor", "", "Pagination cursor")
		fs.Var(&includes, "include", "Include: labels, dependencies, external_refs, subtasks (repeatable or comma-separated)")
		if _, code := parseMixed(fs, subArgs, opts, stderr); code != 0 {
			return code
		}
		in := client.TaskQueryInput{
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
			AssigneeMe:      assigneeMe,
			Unassigned:      unassigned,
			Due:             due,
			TZ:              tz,
			Query:           query,
			Sort:            sortExpr,
			Order:           order,
			Limit:           limit,
			Cursor:          cursor,
			Include:         includes,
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
		res, raw, err := newClient().QueryTasks(ctx, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		for _, t := range res.Tasks {
			printTask(stdout, t)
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		task, raw, err := newClient().GetTask(ctx, pos[0], includes)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		printTaskDetailed(stdout, task)
		return 0

	case "patch":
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		patch := map[string]any{}
		if clearParent || (parent.set && strings.TrimSpace(parent.val) == "") {
			patch["parent_task_id"] = nil
		} else if parent.set {
			patch["parent_task_id"] = parent.val
		}
		if title.set {
			patch["title"] = title.val
		}
		if desc.set {
			patch["description"] = desc.val
		}
		if status.set {
			patch["status"] = status.val
		}
		if priority.set {
			patch["priority"] = priority.val
		}
		if unassign || (assignee.set && strings.TrimSpace(assignee.val) == "") {
			patch["assignee_id"] = nil
		} else if assignee.set {
			patch["assignee_id"] = assignee.val
		}
		if clearDue {
			patch["due_at"] = nil
		} else if dueAt.set {
			patch["due_at"] = dueAt.val
		}
		if clearSt {
			patch["start_at"] = nil
		} else if startAt.set {
			patch["start_at"] = startAt.val
		}
		if position.set {
			patch["position"] = position.val
		}
		if len(patch) == 0 {
			fmt.Fprintln(stderr, "error: at least one field to patch must be provided")
			return 2
		}
		task, raw, err := newClient().PatchTask(ctx, pos[0], ifMatch, patch)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		task, raw, err := newClient().CompleteTask(ctx, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		task, raw, err := newClient().ReopenTask(ctx, pos[0], ifMatch, status)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if assignee == "" && len(pos) > 1 {
			assignee = pos[1]
		}
		if !me && strings.TrimSpace(assignee) == "" {
			fmt.Fprintln(stderr, "error: --assignee <actor-id> or --me is required")
			return 2
		}
		task, raw, err := newClient().AssignTask(ctx, pos[0], ifMatch, assignee, me)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		task, raw, err := newClient().UnassignTask(ctx, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		in := client.MoveTaskInput{}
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
		task, raw, err := newClient().MoveTask(ctx, pos[0], ifMatch, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		task, raw, err := newClient().DeleteTask(ctx, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		task, raw, err := newClient().RestoreTask(ctx, pos[0], ifMatch)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: at least one task ref[:version] is required")
			return 2
		}
		items := make([]client.BulkCompleteItem, 0, len(itemSpecs))
		for _, spec := range itemSpecs {
			ref, ver := parseBulkCompleteSpec(spec)
			items = append(items, client.BulkCompleteItem{
				Ref:     ref,
				IfMatch: ver,
			})
		}
		res, raw, err := newClient().BulkCompleteTasks(ctx, items)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		for _, r := range res.Results {
			if r.OK && r.Task != nil {
				fmt.Fprintf(stdout, "[%d] ok %s -> %s (v%d)\n", r.Index, r.Task.ReadableID, r.Task.Status, r.Task.Version)
			} else if r.Error != nil {
				fmt.Fprintf(stdout, "[%d] error (%d %s): %s\n", r.Index, r.Status, r.Error.Code, r.Error.Detail)
			}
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
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional Idempotency-Key header")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if body == "" && len(pos) > 1 {
			body = pos[1]
		}
		if strings.TrimSpace(body) == "" {
			fmt.Fprintln(stderr, "error: --body is required")
			return 2
		}
		var parentPtr *int64
		if parentEventID.set {
			parentPtr = &parentEventID.val
		}
		ev, raw, err := newClient().AddCommentReply(ctx, pos[0], body, parentPtr, idemKey)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if !eventID.set && len(pos) > 1 {
			if err := eventID.Set(pos[1]); err != nil {
				fmt.Fprintf(stderr, "error: invalid event ID %q\n", pos[1])
				return 2
			}
		}
		if !eventID.set || eventID.val <= 0 {
			fmt.Fprintln(stderr, "error: comment event ID is required")
			return 2
		}
		if strings.TrimSpace(body) == "" {
			fmt.Fprintln(stderr, "error: --body is required")
			return 2
		}
		ev, raw, err := newClient().UpdateComment(ctx, pos[0], eventID.val, body)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if !eventID.set && len(pos) > 1 {
			if err := eventID.Set(pos[1]); err != nil {
				fmt.Fprintf(stderr, "error: invalid event ID %q\n", pos[1])
				return 2
			}
		}
		if !eventID.set || eventID.val <= 0 {
			fmt.Fprintln(stderr, "error: comment event ID is required")
			return 2
		}
		raw, err := newClient().DeleteComment(ctx, pos[0], eventID.val)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		events, raw, err := newClient().QueryTaskEvents(ctx, pos[0], after, category, limit)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		var tPtr *int64
		if timeoutMS.set {
			tPtr = &timeoutMS.val
		}
		res, raw, err := newClient().WaitTaskEvents(ctx, pos[0], after, tPtr)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
		} else if res.Reason == "timeout" {
			fmt.Fprintln(stdout, "timeout")
		} else {
			for _, ev := range res.Events {
				printEvent(stdout, ev)
			}
		}
		return client.WaitExitCode(res, nil)

	case "label-add":
		fs := newSubFlagSet("task label-add", opts, stderr)
		var (
			labels  stringSliceFlag
			idemKey string
		)
		fs.Var(&labels, "label", "Label name (repeatable)")
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional Idempotency-Key header")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if len(pos) > 1 {
			labels = append(labels, pos[1:]...)
		}
		if len(labels) == 0 {
			fmt.Fprintln(stderr, "error: at least one label is required")
			return 2
		}
		out, raw, err := newClient().AddTaskLabels(ctx, pos[0], labels, idemKey)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if label == "" && len(pos) > 1 {
			label = pos[1]
		}
		if strings.TrimSpace(label) == "" {
			fmt.Fprintln(stderr, "error: label name is required")
			return 2
		}
		raw, err := newClient().RemoveTaskLabel(ctx, pos[0], label)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
		fs.StringVar(&idemKey, "idempotency-key", "", "Optional Idempotency-Key header")
		pos, code := parseMixed(fs, subArgs, opts, stderr)
		if code != 0 {
			return code
		}
		if len(pos) == 0 {
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if dependsOn == "" && len(pos) > 1 {
			dependsOn = pos[1]
		}
		if strings.TrimSpace(dependsOn) == "" {
			fmt.Fprintln(stderr, "error: dependency task reference is required")
			return 2
		}
		deps, raw, err := newClient().AddDependency(ctx, pos[0], dependsOn, idemKey)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: task reference is required")
			return 2
		}
		if dependsOn == "" && len(pos) > 1 {
			dependsOn = pos[1]
		}
		if strings.TrimSpace(dependsOn) == "" {
			fmt.Fprintln(stderr, "error: dependency task reference is required")
			return 2
		}
		raw, err := newClient().RemoveDependency(ctx, pos[0], dependsOn)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		fmt.Fprintf(stdout, "removed dependency %s -> %s\n", pos[0], dependsOn)
		return 0

	default:
		fmt.Fprintf(stderr, "error: unknown task subcommand %q\n", sub)
		return 2
	}
}

func runRef(ctx context.Context, opts *cliOptions, newClient func() *client.Client, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: convene ref <upsert|lookup|list|delete> [flags]")
		return 2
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
			fmt.Fprintln(stderr, "error: --entity-id, --provider, and --external-id are required")
			return 2
		}
		in := client.UpsertExternalRefInput{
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
		ref, raw, err := newClient().UpsertExternalRef(ctx, in)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: --provider and --external-id are required")
			return 2
		}
		ref, raw, err := newClient().LookupExternalRef(ctx, provider, externalID, entityType)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: --entity-id is required")
			return 2
		}
		refs, raw, err := newClient().ListExternalRefs(ctx, entityType, entityID)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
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
			fmt.Fprintln(stderr, "error: --entity-id, --provider, and --external-id are required")
			return 2
		}
		raw, err := newClient().DeleteExternalRef(ctx, entityType, entityID, provider, externalID)
		if err != nil {
			return writeError(err, opts, stderr)
		}
		if opts.output == "json" {
			writeJSONOutput(raw, stdout)
			return 0
		}
		fmt.Fprintf(stdout, "deleted ref %s:%s from %s %s\n", provider, externalID, entityType, entityID)
		return 0

	default:
		fmt.Fprintf(stderr, "error: unknown ref subcommand %q\n", sub)
		return 2
	}
}

func printProject(w io.Writer, p client.Project) {
	archived := ""
	if p.ArchivedAt != nil {
		archived = " [archived]"
	}
	fmt.Fprintf(w, "%s\t%s\t%s%s\n", p.Key, p.ID, p.Name, archived)
}

func printTask(w io.Writer, t client.Task) {
	blocked := ""
	if t.IsBlocked {
		blocked = " [BLOCKED]"
	}
	assignee := "-"
	if t.AssigneeID != nil {
		assignee = *t.AssigneeID
	}
	fmt.Fprintf(w, "%s\t[%s]\tp%d\tv%d\tassignee=%s\t%s%s\n",
		t.ReadableID, t.Status, t.Priority, t.Version, assignee, t.Title, blocked)
}

func parseBulkCompleteSpec(spec string) (ref string, ifMatch string) {
	idx := strings.LastIndex(spec, ":")
	if idx > 0 && idx < len(spec)-1 {
		suffix := strings.TrimSpace(spec[idx+1:])
		if client.NormalizeIfMatch(suffix) != suffix || strings.HasPrefix(suffix, "v") || strings.HasPrefix(suffix, "V") {
			return spec[:idx], suffix
		}
		if _, err := strconv.ParseInt(suffix, 10, 64); err == nil {
			return spec[:idx], suffix
		}
	}
	return spec, ""
}

func printTaskDetailed(w io.Writer, t client.Task) {
	printTask(w, t)
	fmt.Fprintf(w, "id=%s project=%s pos=%.2f\n", t.ID, t.ProjectID, t.Position)
	if t.ParentTaskID != nil {
		fmt.Fprintf(w, "parent_task_id=%s\n", *t.ParentTaskID)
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

func printEvent(w io.Writer, ev client.Event) {
	fmt.Fprintf(w, "#%d\t[%s]\t%s\tactor=%s\t%s\n",
		ev.ID, ev.Category, ev.Type, ev.ActorID, ev.Payload)
}

// Custom flag value types.

type optStringFlag struct {
	set bool
	val string
}

func (f *optStringFlag) String() string { return f.val }
func (f *optStringFlag) Set(s string) error {
	f.set = true
	f.val = s
	return nil
}

type optInt64Flag struct {
	set bool
	val int64
}

func (f *optInt64Flag) String() string { return strconv.FormatInt(f.val, 10) }
func (f *optInt64Flag) Set(s string) error {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return err
	}
	f.set = true
	f.val = v
	return nil
}

type optFloat64Flag struct {
	set bool
	val float64
}

func (f *optFloat64Flag) String() string { return strconv.FormatFloat(f.val, 'g', -1, 64) }
func (f *optFloat64Flag) Set(s string) error {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return err
	}
	f.set = true
	f.val = v
	return nil
}

type optBoolFlag struct {
	set bool
	val bool
}

func (f *optBoolFlag) String() string   { return strconv.FormatBool(f.val) }
func (f *optBoolFlag) IsBoolFlag() bool { return true }
func (f *optBoolFlag) Set(s string) error {
	v, err := strconv.ParseBool(strings.TrimSpace(s))
	if err != nil {
		return err
	}
	f.set = true
	f.val = v
	return nil
}

type optTimestampFlag struct {
	set bool
	val int64
}

func (f *optTimestampFlag) String() string { return strconv.FormatInt(f.val, 10) }
func (f *optTimestampFlag) Set(s string) error {
	trimmed := strings.TrimSpace(s)
	if ms, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		f.set = true
		f.val = ms
		return nil
	}
	t, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return fmt.Errorf("invalid timestamp %q (expected epoch ms or RFC3339)", s)
	}
	f.set = true
	f.val = t.UnixMilli()
	return nil
}

type stringSliceFlag []string

func (f *stringSliceFlag) String() string { return strings.Join(*f, ",") }
func (f *stringSliceFlag) Set(s string) error {
	for _, part := range strings.Split(s, ",") {
		if p := strings.TrimSpace(part); p != "" {
			*f = append(*f, p)
		}
	}
	return nil
}

type int64SliceFlag []int64

func (f *int64SliceFlag) String() string { return "" }
func (f *int64SliceFlag) Set(s string) error {
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		v, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return err
		}
		*f = append(*f, v)
	}
	return nil
}
