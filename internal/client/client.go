package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultRequestTimeout = 30 * time.Second
	defaultWaitTimeout    = 30 * time.Second
	maxWaitTimeout        = 60 * time.Second
	waitTimeoutGrace      = 15 * time.Second
	maxRestoreScanPages   = 100
)

// Config configures a Convene HTTP API client.
type Config struct {
	BaseURL        string
	Profile        string
	TailscaleLogin string
	TailscaleName  string
	DebugRequest   bool
	DebugWriter    io.Writer
	HTTPClient     *http.Client
}

// Client is a thin pure-stdlib HTTP client for the Convene API.
type Client struct {
	baseURL        string
	profile        string
	tailscaleLogin string
	tailscaleName  string
	debugRequest   bool
	debugWriter    io.Writer
	httpClient     *http.Client
}

// New constructs a Client from Config.
func New(cfg Config) *Client {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{}
	}
	dw := cfg.DebugWriter
	if dw == nil {
		dw = os.Stderr
	}
	return &Client{
		baseURL:        base,
		profile:        strings.TrimSpace(cfg.Profile),
		tailscaleLogin: strings.TrimSpace(cfg.TailscaleLogin),
		tailscaleName:  strings.TrimSpace(cfg.TailscaleName),
		debugRequest:   cfg.DebugRequest,
		debugWriter:    dw,
		httpClient:     hc,
	}
}

// RawResponse holds the raw HTTP response status, headers, and body.
type RawResponse struct {
	StatusCode          int
	Header              http.Header
	Body                []byte
	ETag                string
	IdempotencyReplayed bool
}

// Problem represents an RFC 9457 error response from Convene.
type Problem struct {
	Type      string         `json:"type"`
	Title     string         `json:"title"`
	Status    int            `json:"status"`
	Detail    string         `json:"detail,omitempty"`
	Instance  string         `json:"instance,omitempty"`
	Code      string         `json:"code"`
	Hint      string         `json:"hint,omitempty"`
	RequestID string         `json:"request_id,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
	Current   *Task          `json:"current,omitempty"`
}

// APIError is returned when the Convene API responds with HTTP status >= 400.
type APIError struct {
	StatusCode int
	Problem    *Problem
	RawBody    []byte
}

func (e *APIError) Error() string {
	if e.Problem != nil {
		msg := fmt.Sprintf("HTTP %d (%s): %s", e.StatusCode, e.Problem.Code, e.Problem.Detail)
		if e.Problem.Detail == "" {
			msg = fmt.Sprintf("HTTP %d (%s): %s", e.StatusCode, e.Problem.Code, e.Problem.Title)
		}
		if e.Problem.Hint != "" {
			msg += " — " + e.Problem.Hint
		}
		return msg
	}
	body := strings.TrimSpace(string(e.RawBody))
	if body == "" {
		return fmt.Sprintf("HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("HTTP %d: %s", e.StatusCode, body)
}

// Domain DTOs matching Convene JSON responses.

type Principal struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	Source      string  `json:"source"`
	ExternalID  string  `json:"external_id"`
	Handle      string  `json:"handle"`
	DisplayName string  `json:"display_name"`
	AvatarURL   *string `json:"avatar_url"`
	CreatedAt   int64   `json:"created_at"`
	UpdatedAt   int64   `json:"updated_at"`
}

type Actor struct {
	ID          string  `json:"id"`
	PrincipalID string  `json:"principal_id"`
	Profile     *string `json:"profile"`
	Handle      string  `json:"handle"`
	DisplayName string  `json:"display_name"`
	AvatarURL   *string `json:"avatar_url"`
	CreatedAt   int64   `json:"created_at"`
	UpdatedAt   int64   `json:"updated_at"`
}

type ActorSummary struct {
	ID          string  `json:"id"`
	PrincipalID string  `json:"principal_id"`
	Kind        string  `json:"kind"`
	Handle      string  `json:"handle"`
	DisplayName string  `json:"display_name"`
	Profile     *string `json:"profile"`
	Via         *string `json:"via"`
	AvatarURL   *string `json:"avatar_url"`
}

type HealthResponse struct {
	Status string `json:"status"`
}

type MeResponse struct {
	Actor     Actor     `json:"actor"`
	Principal Principal `json:"principal"`
}

type Project struct {
	ID          string `json:"id"`
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	CreatedBy   string `json:"created_by"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	ArchivedAt  *int64 `json:"archived_at"`
}

type Label struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Color     *string `json:"color"`
	CreatedAt int64   `json:"created_at"`
}

type ExternalRef struct {
	EntityType  string  `json:"entity_type"`
	EntityID    string  `json:"entity_id"`
	Provider    string  `json:"provider"`
	ExternalID  string  `json:"external_id"`
	ExternalURL *string `json:"external_url"`
	Metadata    string  `json:"metadata"`
	CreatedAt   int64   `json:"created_at"`
	UpdatedAt   int64   `json:"updated_at"`
}

type Task struct {
	ID             string        `json:"id"`
	Number         int64         `json:"number"`
	ReadableID     string        `json:"readable_id"`
	ProjectID      string        `json:"project_id"`
	ParentTaskID   *string       `json:"parent_task_id"`
	Title          string        `json:"title"`
	Description    string        `json:"description"`
	Status         string        `json:"status"`
	Priority       int64         `json:"priority"`
	AssigneeID     *string       `json:"assignee_id"`
	DueAt          *int64        `json:"due_at"`
	StartAt        *int64        `json:"start_at"`
	Position       float64       `json:"position"`
	Version        int64         `json:"version"`
	CreatedBy      string        `json:"created_by"`
	UpdatedBy      string        `json:"updated_by"`
	CreatedAt      int64         `json:"created_at"`
	UpdatedAt      int64         `json:"updated_at"`
	CompletedAt    *int64        `json:"completed_at"`
	DeletedAt      *int64        `json:"deleted_at,omitempty"`
	IsBlocked      bool          `json:"is_blocked"`
	LastEventID    int64         `json:"last_event_id"`
	CreatedByActor *ActorSummary `json:"created_by_actor,omitempty"`
	UpdatedByActor *ActorSummary `json:"updated_by_actor,omitempty"`
	AssigneeActor  *ActorSummary `json:"assignee_actor"`
	Labels         []Label       `json:"labels,omitempty"`
	Dependencies   []Task        `json:"dependencies,omitempty"`
	Dependents     []Task        `json:"dependents,omitempty"`
	ExternalRefs   []ExternalRef `json:"external_refs,omitempty"`
	Subtasks       []Task        `json:"subtasks,omitempty"`
}

type TaskQueryResult struct {
	Tasks      []Task `json:"tasks"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

type DependenciesView struct {
	Dependencies []Task `json:"dependencies"`
	Dependents   []Task `json:"dependents"`
}

type Event struct {
	ID            int64         `json:"id"`
	Type          string        `json:"type"`
	EntityType    string        `json:"entity_type"`
	EntityID      string        `json:"entity_id"`
	TaskID        *string       `json:"task_id"`
	ActorID       string        `json:"actor_id"`
	Actor         *ActorSummary `json:"actor,omitempty"`
	Category      string        `json:"category"`
	Payload       string        `json:"payload"`
	CreatedAt     int64         `json:"created_at"`
	ParentEventID *int64        `json:"parent_event_id"`
	EditedAt      *int64        `json:"edited_at"`
	DeletedAt     *int64        `json:"deleted_at"`
}

type WaitResult struct {
	Reason string  `json:"reason"`
	Events []Event `json:"events"`
}

type BulkItemError struct {
	Status  int            `json:"status"`
	Code    string         `json:"code"`
	Title   string         `json:"title"`
	Detail  string         `json:"detail"`
	Hint    string         `json:"hint,omitempty"`
	Details map[string]any `json:"details,omitempty"`
	Current *Task          `json:"current,omitempty"`
}

type BulkItemResult struct {
	Index  int            `json:"index"`
	OK     bool           `json:"ok"`
	Status int            `json:"status"`
	Task   *Task          `json:"task,omitempty"`
	Error  *BulkItemError `json:"error,omitempty"`
}

type BulkTaskResponse struct {
	Results []BulkItemResult `json:"results"`
}

type BulkCompleteItem struct {
	Ref     string `json:"ref"`
	IfMatch string `json:"if_match"`
}

type CreateProjectInput struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type UpdateProjectInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Archived    *bool   `json:"archived,omitempty"`
}

type CreateTaskInput struct {
	ProjectID    string   `json:"project_id"`
	ParentTaskID *string  `json:"parent_task_id,omitempty"`
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	Status       string   `json:"status,omitempty"`
	Priority     *int64   `json:"priority,omitempty"`
	AssigneeID   *string  `json:"assignee_id,omitempty"`
	DueAt        *int64   `json:"due_at,omitempty"`
	StartAt      *int64   `json:"start_at,omitempty"`
	Position     *float64 `json:"position,omitempty"`
	Labels       []string `json:"labels,omitempty"`
}

type TaskQueryInput struct {
	ProjectID       string   `json:"project_id,omitempty"`
	ParentTaskID    string   `json:"parent_task_id,omitempty"`
	TopLevelOnly    bool     `json:"top_level_only,omitempty"`
	Statuses        []string `json:"statuses,omitempty"`
	IncludeClosed   bool     `json:"include_closed,omitempty"`
	IncludeDeferred bool     `json:"include_deferred,omitempty"`
	IncludeDeleted  bool     `json:"include_deleted,omitempty"`
	Priorities      []int64  `json:"priorities,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	TagMode         string   `json:"tag_mode,omitempty"`
	AssigneeID      string   `json:"assignee_id,omitempty"`
	AssigneeMe      bool     `json:"assignee_me,omitempty"`
	Unassigned      bool     `json:"unassigned,omitempty"`
	Due             string   `json:"due,omitempty"`
	DueBefore       *int64   `json:"due_before,omitempty"`
	DueAfter        *int64   `json:"due_after,omitempty"`
	StartBefore     *int64   `json:"start_before,omitempty"`
	StartAfter      *int64   `json:"start_after,omitempty"`
	TZ              string   `json:"tz,omitempty"`
	Blocked         *bool    `json:"blocked,omitempty"`
	Deferred        *bool    `json:"deferred,omitempty"`
	Ready           *bool    `json:"ready,omitempty"`
	Query           string   `json:"query,omitempty"`
	Sort            string   `json:"sort,omitempty"`
	Order           string   `json:"order,omitempty"`
	Limit           int      `json:"limit,omitempty"`
	Cursor          string   `json:"cursor,omitempty"`
	Include         []string `json:"include,omitempty"`
}

type MoveTaskInput struct {
	Status   *string  `json:"status,omitempty"`
	Before   *string  `json:"before,omitempty"`
	After    *string  `json:"after,omitempty"`
	Position *float64 `json:"position,omitempty"`
}

type UpsertExternalRefInput struct {
	EntityType  string          `json:"entity_type"`
	EntityID    string          `json:"entity_id"`
	Provider    string          `json:"provider"`
	ExternalID  string          `json:"external_id"`
	ExternalURL *string         `json:"external_url,omitempty"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
}

func (c *Client) DoJSON(ctx context.Context, method, path string, body any, headers map[string]string) (RawResponse, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRequestTimeout)
		defer cancel()
	}

	var bodyBytes []byte
	if body != nil {
		switch v := body.(type) {
		case []byte:
			bodyBytes = v
		case string:
			bodyBytes = []byte(v)
		default:
			var err error
			bodyBytes, err = json.Marshal(body)
			if err != nil {
				return RawResponse{}, fmt.Errorf("marshal request body: %w", err)
			}
		}
	}

	fullURL := c.baseURL + path
	var reader io.Reader
	if bodyBytes != nil {
		reader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, reader)
	if err != nil {
		return RawResponse{}, fmt.Errorf("build request: %w", err)
	}

	if bodyBytes != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.profile != "" {
		req.Header.Set("X-Actor-Profile", c.profile)
	}
	if c.tailscaleLogin != "" {
		req.Header.Set("Tailscale-User-Login", c.tailscaleLogin)
	}
	if c.tailscaleName != "" {
		req.Header.Set("Tailscale-User-Name", c.tailscaleName)
	}
	for k, v := range headers {
		if strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}

	if c.debugRequest && c.debugWriter != nil {
		c.writeDebugRequest(req, bodyBytes)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return RawResponse{}, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return RawResponse{}, fmt.Errorf("read response: %w", err)
	}

	raw := RawResponse{
		StatusCode:          resp.StatusCode,
		Header:              resp.Header,
		Body:                respBytes,
		ETag:                resp.Header.Get("ETag"),
		IdempotencyReplayed: strings.EqualFold(resp.Header.Get("Idempotency-Replayed"), "true"),
	}

	if resp.StatusCode >= 400 {
		apiErr := &APIError{
			StatusCode: resp.StatusCode,
			RawBody:    respBytes,
		}
		var prob Problem
		if len(bytes.TrimSpace(respBytes)) > 0 && json.Unmarshal(respBytes, &prob) == nil && (prob.Code != "" || prob.Title != "") {
			apiErr.Problem = &prob
		}
		return raw, apiErr
	}

	return raw, nil
}

func (c *Client) writeDebugRequest(req *http.Request, body []byte) {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "> %s %s\n", req.Method, req.URL.String())

	keys := make([]string, 0, len(req.Header))
	for k := range req.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range req.Header[k] {
			fmt.Fprintf(&buf, "> %s: %s\n", k, v)
		}
	}

	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 {
		var pretty bytes.Buffer
		if json.Indent(&pretty, trimmed, "", "  ") == nil {
			buf.Write(pretty.Bytes())
			buf.WriteByte('\n')
		} else {
			buf.Write(trimmed)
			buf.WriteByte('\n')
		}
	}
	_, _ = c.debugWriter.Write(buf.Bytes())
}

func decodeInto(raw RawResponse, dst any) error {
	if dst == nil || len(bytes.TrimSpace(raw.Body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw.Body, dst); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

// NormalizeIfMatch converts versions like "3" or "v3" or `"v3"` to `"v3"`.
func NormalizeIfMatch(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) && len(s) >= 2 {
		inner := s[1 : len(s)-1]
		if _, err := strconv.ParseInt(inner, 10, 64); err == nil {
			return fmt.Sprintf(`"v%s"`, inner)
		}
		return s
	}
	if strings.HasPrefix(s, "W/") {
		return s
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return fmt.Sprintf(`"v%s"`, s)
	}
	if (strings.HasPrefix(s, "v") || strings.HasPrefix(s, "V")) && len(s) > 1 {
		return fmt.Sprintf(`"v%s"`, s[1:])
	}
	return s
}

func (c *Client) resolveIfMatch(ctx context.Context, ref, explicitIfMatch string) (string, error) {
	if normalized := NormalizeIfMatch(explicitIfMatch); normalized != "" {
		return normalized, nil
	}
	task, raw, err := c.GetTask(ctx, ref, nil)
	if err != nil {
		return "", err
	}
	if etag := strings.TrimSpace(raw.ETag); etag != "" {
		return etag, nil
	}
	return fmt.Sprintf(`"v%d"`, task.Version), nil
}

func (c *Client) Health(ctx context.Context) (HealthResponse, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodGet, "/healthz", nil, nil)
	if err != nil {
		return HealthResponse{}, raw, err
	}
	var out HealthResponse
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) Me(ctx context.Context) (MeResponse, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodGet, "/api/v1/me", nil, nil)
	if err != nil {
		return MeResponse{}, raw, err
	}
	var out MeResponse
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) Actors(ctx context.Context) ([]Actor, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodGet, "/api/v1/actors", nil, nil)
	if err != nil {
		return nil, raw, err
	}
	var out struct {
		Actors []Actor `json:"actors"`
	}
	if err := decodeInto(raw, &out); err != nil {
		return nil, raw, err
	}
	return out.Actors, raw, nil
}

func (c *Client) CreateProject(ctx context.Context, in CreateProjectInput) (Project, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/projects", in, nil)
	if err != nil {
		return Project{}, raw, err
	}
	var out Project
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) ListProjects(ctx context.Context, includeArchived bool) ([]Project, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/projects/query", map[string]any{
		"include_archived": includeArchived,
	}, nil)
	if err != nil {
		return nil, raw, err
	}
	var out struct {
		Projects []Project `json:"projects"`
	}
	if err := decodeInto(raw, &out); err != nil {
		return nil, raw, err
	}
	return out.Projects, raw, nil
}

func (c *Client) GetProject(ctx context.Context, idOrKey string) (Project, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(idOrKey), nil, nil)
	if err != nil {
		return Project{}, raw, err
	}
	var out Project
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) UpdateProject(ctx context.Context, idOrKey string, in UpdateProjectInput) (Project, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPatch, "/api/v1/projects/"+url.PathEscape(idOrKey), in, nil)
	if err != nil {
		return Project{}, raw, err
	}
	var out Project
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) DeleteProject(ctx context.Context, idOrKey string) (RawResponse, error) {
	return c.DoJSON(ctx, http.MethodDelete, "/api/v1/projects/"+url.PathEscape(idOrKey), nil, nil)
}

func (c *Client) CreateLabel(ctx context.Context, name string, color *string) (Label, RawResponse, error) {
	body := map[string]any{"name": name}
	if color != nil {
		body["color"] = *color
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/labels", body, nil)
	if err != nil {
		return Label{}, raw, err
	}
	var out Label
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) ListLabels(ctx context.Context) ([]Label, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/labels/query", map[string]any{}, nil)
	if err != nil {
		return nil, raw, err
	}
	var out struct {
		Labels []Label `json:"labels"`
	}
	if err := decodeInto(raw, &out); err != nil {
		return nil, raw, err
	}
	return out.Labels, raw, nil
}

func (c *Client) UpdateLabel(ctx context.Context, idOrName string, patch map[string]any) (Label, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPatch, "/api/v1/labels/"+url.PathEscape(idOrName), patch, nil)
	if err != nil {
		return Label{}, raw, err
	}
	var out Label
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) DeleteLabel(ctx context.Context, idOrName string) (RawResponse, error) {
	return c.DoJSON(ctx, http.MethodDelete, "/api/v1/labels/"+url.PathEscape(idOrName), nil, nil)
}

func (c *Client) CreateTask(ctx context.Context, in CreateTaskInput, idempotencyKey string) (Task, RawResponse, error) {
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks", in, headers)
	if err != nil {
		return Task{}, raw, err
	}
	var out Task
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) QueryTasks(ctx context.Context, in TaskQueryInput) (TaskQueryResult, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/query", in, nil)
	if err != nil {
		return TaskQueryResult{}, raw, err
	}
	var out TaskQueryResult
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) GetTask(ctx context.Context, ref string, includes []string) (Task, RawResponse, error) {
	path := "/api/v1/tasks/" + url.PathEscape(ref)
	if len(includes) > 0 {
		q := url.Values{}
		q.Set("include", strings.Join(includes, ","))
		path += "?" + q.Encode()
	}
	raw, err := c.DoJSON(ctx, http.MethodGet, path, nil, nil)
	if err != nil {
		return Task{}, raw, err
	}
	var out Task
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) mutateTaskWithOCC(ctx context.Context, method, path, ref, explicitIfMatch string, body any) (Task, RawResponse, error) {
	ifMatch, err := c.resolveIfMatch(ctx, ref, explicitIfMatch)
	if err != nil {
		return Task{}, RawResponse{}, err
	}
	raw, err := c.DoJSON(ctx, method, path, body, map[string]string{
		"If-Match": ifMatch,
	})
	if err != nil {
		return Task{}, raw, err
	}
	var out Task
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) PatchTask(ctx context.Context, ref, ifMatch string, patch map[string]any) (Task, RawResponse, error) {
	return c.mutateTaskWithOCC(ctx, http.MethodPatch, "/api/v1/tasks/"+url.PathEscape(ref), ref, ifMatch, patch)
}

func (c *Client) CompleteTask(ctx context.Context, ref, ifMatch string) (Task, RawResponse, error) {
	return c.mutateTaskWithOCC(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/complete", ref, ifMatch, map[string]any{})
}

func (c *Client) ReopenTask(ctx context.Context, ref, ifMatch, status string) (Task, RawResponse, error) {
	body := map[string]any{}
	if status != "" {
		body["status"] = status
	}
	return c.mutateTaskWithOCC(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/reopen", ref, ifMatch, body)
}

func (c *Client) AssignTask(ctx context.Context, ref, ifMatch, assigneeID string, me bool) (Task, RawResponse, error) {
	body := map[string]any{}
	if assigneeID != "" {
		body["assignee_id"] = assigneeID
	}
	if me {
		body["me"] = true
	}
	return c.mutateTaskWithOCC(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/assign", ref, ifMatch, body)
}

func (c *Client) UnassignTask(ctx context.Context, ref, ifMatch string) (Task, RawResponse, error) {
	return c.mutateTaskWithOCC(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/unassign", ref, ifMatch, map[string]any{})
}

func (c *Client) MoveTask(ctx context.Context, ref, ifMatch string, in MoveTaskInput) (Task, RawResponse, error) {
	return c.mutateTaskWithOCC(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/move", ref, ifMatch, in)
}

func (c *Client) DeleteTask(ctx context.Context, ref, ifMatch string) (Task, RawResponse, error) {
	return c.mutateTaskWithOCC(ctx, http.MethodDelete, "/api/v1/tasks/"+url.PathEscape(ref), ref, ifMatch, nil)
}

func (c *Client) RestoreTask(ctx context.Context, ref, explicitIfMatch string) (Task, RawResponse, error) {
	ifMatch := NormalizeIfMatch(explicitIfMatch)
	if ifMatch == "" {
		trimmed := strings.TrimSpace(ref)
		cursor := ""
		seenCursors := map[string]struct{}{}
		for page := 0; ; page++ {
			if page >= maxRestoreScanPages {
				return Task{}, RawResponse{}, fmt.Errorf("restore task %q: exceeded max scan pages (%d) resolving version", ref, maxRestoreScanPages)
			}
			res, raw, err := c.QueryTasks(ctx, TaskQueryInput{
				IncludeDeleted:  true,
				IncludeClosed:   true,
				IncludeDeferred: true,
				Limit:           200,
				Cursor:          cursor,
			})
			if err != nil {
				return Task{}, raw, err
			}
			for _, t := range res.Tasks {
				if t.ID == trimmed || strings.EqualFold(t.ReadableID, trimmed) || "#"+strconv.FormatInt(t.Number, 10) == trimmed {
					ifMatch = fmt.Sprintf(`"v%d"`, t.Version)
					break
				}
			}
			if ifMatch != "" || !res.HasMore || res.NextCursor == "" {
				break
			}
			if _, seen := seenCursors[res.NextCursor]; seen {
				return Task{}, RawResponse{}, fmt.Errorf("restore task %q: repeated pagination cursor %q", ref, res.NextCursor)
			}
			seenCursors[res.NextCursor] = struct{}{}
			cursor = res.NextCursor
		}
	}
	headers := map[string]string{}
	if ifMatch != "" {
		headers["If-Match"] = ifMatch
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/restore", map[string]any{}, headers)
	if err != nil {
		return Task{}, raw, err
	}
	var out Task
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) BulkCreateTasks(ctx context.Context, tasks []CreateTaskInput, idempotencyKey string) (BulkTaskResponse, RawResponse, error) {
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/bulk/create", map[string]any{
		"tasks": tasks,
	}, headers)
	if err != nil {
		return BulkTaskResponse{}, raw, err
	}
	var out BulkTaskResponse
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) BulkPatchTasks(ctx context.Context, items []map[string]any) (BulkTaskResponse, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/bulk/patch", map[string]any{
		"items": items,
	}, nil)
	if err != nil {
		return BulkTaskResponse{}, raw, err
	}
	var out BulkTaskResponse
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) BulkCompleteTasks(ctx context.Context, items []BulkCompleteItem) (BulkTaskResponse, RawResponse, error) {
	resolved := make([]BulkCompleteItem, len(items))
	var needResolve []int
	for i, it := range items {
		if normalized := NormalizeIfMatch(it.IfMatch); normalized != "" {
			resolved[i] = BulkCompleteItem{
				Ref:     it.Ref,
				IfMatch: normalized,
			}
		} else {
			needResolve = append(needResolve, i)
		}
	}

	if len(needResolve) == 1 {
		idx := needResolve[0]
		ifMatch, err := c.resolveIfMatch(ctx, items[idx].Ref, "")
		if err != nil {
			return BulkTaskResponse{}, RawResponse{}, err
		}
		resolved[idx] = BulkCompleteItem{
			Ref:     items[idx].Ref,
			IfMatch: ifMatch,
		}
	} else if len(needResolve) > 1 {
		const maxWorkers = 8
		workers := len(needResolve)
		if workers > maxWorkers {
			workers = maxWorkers
		}

		poolCtx, cancel := context.WithCancel(ctx)
		defer cancel()

		jobs := make(chan int, len(needResolve))
		for _, idx := range needResolve {
			jobs <- idx
		}
		close(jobs)

		var (
			wg       sync.WaitGroup
			errOnce  sync.Once
			firstErr error
		)
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					if poolCtx.Err() != nil {
						return
					}
					ifMatch, err := c.resolveIfMatch(poolCtx, items[idx].Ref, "")
					if err != nil {
						errOnce.Do(func() {
							firstErr = err
							cancel()
						})
						return
					}
					resolved[idx] = BulkCompleteItem{
						Ref:     items[idx].Ref,
						IfMatch: ifMatch,
					}
				}
			}()
		}
		wg.Wait()
		if firstErr != nil {
			return BulkTaskResponse{}, RawResponse{}, firstErr
		}
	}

	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/bulk/complete", map[string]any{
		"items": resolved,
	}, nil)
	if err != nil {
		return BulkTaskResponse{}, raw, err
	}
	var out BulkTaskResponse
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) AddComment(ctx context.Context, ref, body, idempotencyKey string) (Event, RawResponse, error) {
	return c.AddCommentReply(ctx, ref, body, nil, idempotencyKey)
}

func (c *Client) AddCommentReply(ctx context.Context, ref, body string, parentEventID *int64, idempotencyKey string) (Event, RawResponse, error) {
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	req := map[string]any{"body": body}
	if parentEventID != nil {
		req["parent_event_id"] = *parentEventID
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/comments", req, headers)
	if err != nil {
		return Event{}, raw, err
	}
	var out Event
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) UpdateComment(ctx context.Context, ref string, eventID int64, body string) (Event, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPatch, "/api/v1/tasks/"+url.PathEscape(ref)+"/comments/"+strconv.FormatInt(eventID, 10), map[string]any{
		"body": body,
	}, nil)
	if err != nil {
		return Event{}, raw, err
	}
	var out Event
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) DeleteComment(ctx context.Context, ref string, eventID int64) (RawResponse, error) {
	return c.DoJSON(ctx, http.MethodDelete, "/api/v1/tasks/"+url.PathEscape(ref)+"/comments/"+strconv.FormatInt(eventID, 10), nil, nil)
}

func (c *Client) QueryTaskEvents(ctx context.Context, ref string, after int64, category string, limit int) ([]Event, RawResponse, error) {
	req := map[string]any{
		"after": after,
	}
	if category != "" {
		req["category"] = category
	}
	if limit > 0 {
		req["limit"] = limit
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/events/query", req, nil)
	if err != nil {
		return nil, raw, err
	}
	var out struct {
		Events []Event `json:"events"`
	}
	if err := decodeInto(raw, &out); err != nil {
		return nil, raw, err
	}
	return out.Events, raw, nil
}

func (c *Client) WaitTaskEvents(ctx context.Context, ref string, after int64, timeoutMS *int64) (WaitResult, RawResponse, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		timeout := defaultWaitTimeout + waitTimeoutGrace
		if timeoutMS != nil {
			if *timeoutMS <= 0 {
				timeout = defaultRequestTimeout
			} else {
				effective := time.Duration(*timeoutMS) * time.Millisecond
				if effective > maxWaitTimeout {
					effective = maxWaitTimeout
				}
				timeout = effective + waitTimeoutGrace
			}
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	req := map[string]any{
		"after": after,
	}
	if timeoutMS != nil {
		req["timeout_ms"] = *timeoutMS
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/wait", req, nil)
	if err != nil {
		return WaitResult{}, raw, err
	}
	var out WaitResult
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) AddTaskLabels(ctx context.Context, ref string, labels []string, idempotencyKey string) ([]Label, RawResponse, error) {
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/labels", map[string]any{
		"labels": labels,
	}, headers)
	if err != nil {
		return nil, raw, err
	}
	var out struct {
		Labels []Label `json:"labels"`
	}
	if err := decodeInto(raw, &out); err != nil {
		return nil, raw, err
	}
	return out.Labels, raw, nil
}

func (c *Client) RemoveTaskLabel(ctx context.Context, ref, label string) (RawResponse, error) {
	return c.DoJSON(ctx, http.MethodDelete, "/api/v1/tasks/"+url.PathEscape(ref)+"/labels/"+url.PathEscape(label), nil, nil)
}

func (c *Client) AddDependency(ctx context.Context, ref, dependsOn, idempotencyKey string) (DependenciesView, RawResponse, error) {
	headers := map[string]string{}
	if idempotencyKey != "" {
		headers["Idempotency-Key"] = idempotencyKey
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/tasks/"+url.PathEscape(ref)+"/dependencies", map[string]any{
		"depends_on": dependsOn,
	}, headers)
	if err != nil {
		return DependenciesView{}, raw, err
	}
	var out DependenciesView
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) RemoveDependency(ctx context.Context, ref, other string) (RawResponse, error) {
	return c.DoJSON(ctx, http.MethodDelete, "/api/v1/tasks/"+url.PathEscape(ref)+"/dependencies/"+url.PathEscape(other), nil, nil)
}

func (c *Client) UpsertExternalRef(ctx context.Context, in UpsertExternalRefInput) (ExternalRef, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/external-refs", in, nil)
	if err != nil {
		return ExternalRef{}, raw, err
	}
	var out ExternalRef
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) LookupExternalRef(ctx context.Context, provider, externalID, entityType string) (ExternalRef, RawResponse, error) {
	req := map[string]any{
		"provider":    provider,
		"external_id": externalID,
	}
	if entityType != "" {
		req["entity_type"] = entityType
	}
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/external-refs/lookup", req, nil)
	if err != nil {
		return ExternalRef{}, raw, err
	}
	var out ExternalRef
	return out, raw, decodeInto(raw, &out)
}

func (c *Client) ListExternalRefs(ctx context.Context, entityType, entityID string) ([]ExternalRef, RawResponse, error) {
	raw, err := c.DoJSON(ctx, http.MethodPost, "/api/v1/external-refs/query", map[string]any{
		"entity_type": entityType,
		"entity_id":   entityID,
	}, nil)
	if err != nil {
		return nil, raw, err
	}
	var out struct {
		ExternalRefs []ExternalRef `json:"external_refs"`
	}
	if err := decodeInto(raw, &out); err != nil {
		return nil, raw, err
	}
	return out.ExternalRefs, raw, nil
}

func (c *Client) DeleteExternalRef(ctx context.Context, entityType, entityID, provider, externalID string) (RawResponse, error) {
	return c.DoJSON(ctx, http.MethodDelete, "/api/v1/external-refs", map[string]any{
		"entity_type": entityType,
		"entity_id":   entityID,
		"provider":    provider,
		"external_id": externalID,
	}, nil)
}

// WaitExitCode returns the Convene CLI exit code for a wait call:
// 0 on event, 2 on timeout, 1 on error.
func WaitExitCode(res WaitResult, err error) int {
	if err != nil {
		return 1
	}
	switch res.Reason {
	case "event":
		return 0
	case "timeout":
		return 2
	default:
		return 1
	}
}

// IsConflictError reports whether err is an HTTP 412 version conflict.
func IsConflictError(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusPreconditionFailed
}
