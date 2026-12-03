package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

type boardColumn struct {
	Status string             `json:"status"`
	Label  string             `json:"label"`
	Tasks  []service.TaskView `json:"tasks"`
}

func runBoard(ctx context.Context, opts *cliOptions, args []string, stdout, stderr io.Writer) int {
	fs := newSubFlagSet("board", opts, stderr)
	var (
		project         string
		includeClosed   bool
		includeDeferred bool
	)
	fs.StringVar(&project, "project", "", "Filter by project ID or key")
	fs.BoolVar(&includeClosed, "include-closed", false, "Include done and cancelled tasks")
	fs.BoolVar(&includeDeferred, "include-deferred", false, "Include future-deferred tasks (start_at > now)")
	pos, code := parseMixed(fs, args, opts, stderr)
	if code != 0 {
		return code
	}
	if project == "" && len(pos) > 0 {
		project = pos[0]
	}

	app, err := openApp(ctx, opts)
	if err != nil {
		return writeError(err, opts, stderr)
	}
	defer app.close()

	var allTasks []service.TaskView
	cursor := ""
	for {
		res, err := app.svc.QueryTasks(ctx, app.caller, service.TaskQueryInput{
			TaskQuery: store.TaskQuery{
				ProjectID:       project,
				IncludeClosed:   includeClosed,
				IncludeDeferred: includeDeferred,
				Sort:            "position:asc",
				Limit:           200,
				Cursor:          cursor,
			},
		})
		if err != nil {
			return writeError(err, opts, stderr)
		}
		allTasks = append(allTasks, res.Tasks...)
		if !res.HasMore || res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}

	grouped := map[string][]service.TaskView{
		"backlog":     {},
		"todo":        {},
		"in_progress": {},
		"done":        {},
		"cancelled":   {},
	}
	for _, t := range allTasks {
		grouped[t.Status] = append(grouped[t.Status], t)
	}

	columns := []boardColumn{
		{Status: "backlog", Label: "Backlog", Tasks: grouped["backlog"]},
		{Status: "todo", Label: "Todo", Tasks: grouped["todo"]},
		{Status: "in_progress", Label: "In Progress", Tasks: grouped["in_progress"]},
		{Status: "done", Label: "Done", Tasks: grouped["done"]},
	}
	if includeClosed && len(grouped["cancelled"]) > 0 {
		columns = append(columns, boardColumn{
			Status: "cancelled",
			Label:  "Cancelled",
			Tasks:  grouped["cancelled"],
		})
	}

	if opts.output == "json" {
		return writeJSONValue(map[string]any{
			"columns": columns,
		}, stdout)
	}

	nowMs := time.Now().UnixMilli()
	for i, col := range columns {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintf(stdout, "== %s (%d) ==\n", col.Label, len(col.Tasks))
		if len(col.Tasks) == 0 {
			fmt.Fprintln(stdout, "  (empty)")
			continue
		}
		for _, item := range orderTasksHierarchy(col.Tasks) {
			t := item.Task
			prefix := "  "
			if item.Depth > 0 {
				prefix = "  " + strings.Repeat("  ", item.Depth) + "└─ "
			}
			var tags []string
			tags = append(tags, fmt.Sprintf("p%d", t.Priority))
			if item.ParentOutsideSet {
				if pRef := formatTaskParentRef(t); pRef != "" {
					tags = append(tags, "parent:"+pRef)
				}
			}
			if t.AssigneeActor != nil && t.AssigneeActor.Handle != "" {
				tags = append(tags, "@"+t.AssigneeActor.Handle)
			} else if t.AssigneeID != nil && *t.AssigneeID != "" {
				tags = append(tags, "assignee="+*t.AssigneeID)
			}
			if t.IsBlocked {
				tags = append(tags, "BLOCKED")
			}
			if t.StartAt != nil && *t.StartAt > nowMs {
				tags = append(tags, "DEFERRED")
			}
			fmt.Fprintf(stdout, "%s%-8s [%s] %s\n", prefix, t.ReadableID, strings.Join(tags, " "), t.Title)
		}
	}
	return 0
}
