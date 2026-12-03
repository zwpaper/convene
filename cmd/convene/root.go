package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zwpaper/convene/internal/broker"
	"github.com/zwpaper/convene/internal/identity"
	"github.com/zwpaper/convene/internal/service"
	"github.com/zwpaper/convene/internal/store"
)

type cliOptions struct {
	db         string
	cwd        string
	jsonOutput bool
	output     string
	jsonHint   bool
}

func defaultCLIOptions() cliOptions {
	return cliOptions{
		db:     strings.TrimSpace(os.Getenv("CONVENE_DB")),
		cwd:    strings.TrimSpace(os.Getenv("CONVENE_CWD")),
		output: "text",
	}
}

func registerGlobalFlags(fs *flag.FlagSet, opts *cliOptions) {
	fs.StringVar(&opts.db, "db", opts.db, "SQLite database file path (env CONVENE_DB)")
	fs.StringVar(&opts.cwd, "cwd", opts.cwd, "Working directory for .convene/convene.db discovery (env CONVENE_CWD)")
	fs.BoolVar(&opts.jsonOutput, "json", opts.jsonOutput, "Shorthand for --output json")
	fs.StringVar(&opts.output, "output", opts.output, "Output format: text or json")
}

func hasJSONFlag(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a == "--json" || a == "-json" {
			return true
		}
		if strings.HasPrefix(a, "--json=") || strings.HasPrefix(a, "-json=") {
			_, val, _ := strings.Cut(a, "=")
			if b, err := strconv.ParseBool(strings.TrimSpace(val)); err == nil && b {
				return true
			}
		}
		if strings.HasPrefix(a, "--output=") || strings.HasPrefix(a, "-output=") {
			_, val, _ := strings.Cut(a, "=")
			if strings.TrimSpace(val) == "json" {
				return true
			}
		}
		if a == "--output" || a == "-output" {
			if i+1 < len(args) && strings.TrimSpace(args[i+1]) == "json" {
				return true
			}
		}
	}
	return false
}

func isJSONErrorMode(opts *cliOptions) bool {
	return opts != nil && (opts.output == "json" || opts.jsonOutput || opts.jsonHint)
}

func writeCLIErrorJSON(code, msg string, stderr io.Writer) int {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]string{
		"code":  code,
		"error": msg,
	})
	_, _ = io.Copy(stderr, &buf)
	return 2
}

func writeUsageError(msg string, opts *cliOptions, stderr io.Writer) int {
	if isJSONErrorMode(opts) {
		return writeCLIErrorJSON("usage_error", msg, stderr)
	}
	fmt.Fprintf(stderr, "error: %s\n", msg)
	return 2
}

func writeFlagError(msg string, opts *cliOptions, stderr io.Writer) int {
	if isJSONErrorMode(opts) {
		return writeCLIErrorJSON("flag_error", msg, stderr)
	}
	fmt.Fprintf(stderr, "error: %s\n", msg)
	return 2
}

func validateOutputFlag(opts *cliOptions, stderr io.Writer) bool {
	if opts.output != "text" && opts.output != "json" {
		writeUsageError(fmt.Sprintf("invalid --output %q (expected text or json)", opts.output), opts, stderr)
		return false
	}
	if opts.jsonOutput {
		opts.output = "json"
	}
	return true
}

func resolveWorkingDir(cwd string) (string, error) {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("CONVENE_CWD"))
	}
	if dir == "" {
		return os.Getwd()
	}
	return filepath.Abs(dir)
}

// resolveDBPath discovers the SQLite database path:
// 1. Explicit --db or CONVENE_DB wins.
// 2. Walk up parent directories from --cwd / CONVENE_CWD / os.Getwd() for .convene/convene.db.
// 3. Fall back to ~/.convene/convene.db.
func resolveDBPath(explicitDB, cwd string) (string, error) {
	if db := strings.TrimSpace(explicitDB); db != "" {
		return db, nil
	}
	if envDB := strings.TrimSpace(os.Getenv("CONVENE_DB")); envDB != "" {
		return envDB, nil
	}

	startDir, err := resolveWorkingDir(cwd)
	if err == nil {
		dir := filepath.Clean(startDir)
		for {
			candidate := filepath.Join(dir, ".convene", "convene.db")
			if info, statErr := os.Stat(candidate); statErr == nil && !info.IsDir() {
				return candidate, nil
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("cannot determine home directory for default database: %w", err)
	}
	return filepath.Join(home, ".convene", "convene.db"), nil
}

func resolveInitDBPath(explicitDB, cwd string) (string, error) {
	if db := strings.TrimSpace(explicitDB); db != "" {
		return db, nil
	}
	if envDB := strings.TrimSpace(os.Getenv("CONVENE_DB")); envDB != "" {
		return envDB, nil
	}
	workDir, err := resolveWorkingDir(cwd)
	if err != nil {
		return "", fmt.Errorf("resolve working directory: %w", err)
	}
	return filepath.Join(workDir, ".convene", "convene.db"), nil
}

type appContext struct {
	dbPath string
	store  *store.Store
	broker *broker.Broker
	svc    *service.Service
	caller identity.Caller
}

func (a *appContext) close() {
	if a != nil && a.store != nil {
		_ = a.store.Close()
	}
}

func openStoreAndMigrate(ctx context.Context, dbPath string) (*store.Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	if err := st.Migrate(ctx); err != nil {
		_ = st.Close()
		return nil, err
	}
	return st, nil
}

func openApp(ctx context.Context, opts *cliOptions) (*appContext, error) {
	dbPath, err := resolveDBPath(opts.db, opts.cwd)
	if err != nil {
		return nil, err
	}
	st, err := openStoreAndMigrate(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	caller, err := identity.ResolveLocalUser(ctx, st, "", "")
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	brk := broker.New()
	svc := service.New(st, brk)
	return &appContext{
		dbPath: dbPath,
		store:  st,
		broker: brk,
		svc:    svc,
		caller: caller,
	}, nil
}

func newSubFlagSet(name string, opts *cliOptions, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	registerGlobalFlags(fs, opts)
	return fs
}

func parseMixed(fs *flag.FlagSet, args []string, opts *cliOptions, stderr io.Writer) ([]string, int) {
	if hasJSONFlag(args) {
		opts.jsonHint = true
	}
	if isJSONErrorMode(opts) {
		fs.SetOutput(io.Discard)
		fs.Usage = func() {}
	}
	pos, err := parseInterspersedFlags(fs, args)
	if err != nil {
		if isJSONErrorMode(opts) {
			return nil, writeFlagError(err.Error(), opts, stderr)
		}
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
			if err := fs.Parse([]string{a}); err != nil {
				return nil, err
			}
			continue
		}
		_, isOptBool := f.Value.(*optBoolFlag)
		isBool := false
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			isBool = true
		}
		if hasEq {
			flagArgs = append(flagArgs, a)
		} else if isOptBool {
			if i+1 < len(args) && (!strings.HasPrefix(args[i+1], "-") || args[i+1] == "-") {
				// Fold any non-flag token into --flag=<next>: valid bools parse cleanly,
				// and invalid values (e.g. "bogus") are rejected by flag.FlagSet.Parse with exit 2.
				flagArgs = append(flagArgs, a+"="+args[i+1])
				i++
			} else {
				flagArgs = append(flagArgs, a)
			}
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
	if opts.output == "json" {
		payload := map[string]any{
			"error": err.Error(),
		}
		var vc *service.ErrVersionConflict
		if errors.As(err, &vc) {
			payload["code"] = "version_conflict"
			payload["expected"] = vc.Expected
			payload["actual"] = vc.Actual
			if vc.Current != nil {
				payload["current"] = vc.Current
			}
		} else if errors.Is(err, service.ErrNotFound) {
			payload["code"] = "not_found"
		} else if errors.Is(err, service.ErrValidation) {
			payload["code"] = "validation_error"
		} else if errors.Is(err, service.ErrConflict) {
			payload["code"] = "conflict"
		}
		b, _ := json.MarshalIndent(payload, "", "  ")
		fmt.Fprintln(stderr, string(b))
		return 1
	}

	var vc *service.ErrVersionConflict
	if errors.As(err, &vc) {
		if vc.Current != nil {
			fmt.Fprintf(stderr, "conflict (412): %s (current version=v%d status=%s title=%q)\n",
				vc.Error(), vc.Current.Version, vc.Current.Status, vc.Current.Title)
		} else {
			fmt.Fprintf(stderr, "conflict (412): %s\n", vc.Error())
		}
		fmt.Fprintf(stderr, "hint: retry with --if-match v%d\n", vc.Actual)
		return 1
	}

	fmt.Fprintf(stderr, "error: %v\n", err)
	return 1
}

func writeJSONValue(v any, stdout io.Writer) int {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "error: encode json: %v\n", err)
		return 1
	}
	_, _ = io.Copy(stdout, &buf)
	return 0
}

func buildCLIIdempotency(key, path string, payload any) *service.IdempotencyInput {
	k := strings.TrimSpace(key)
	if k == "" {
		return nil
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return &service.IdempotencyInput{
		Key:         k,
		Method:      "CLI",
		Path:        path,
		RequestHash: hex.EncodeToString(sum[:]),
	}
}

func resolveTaskVersion(ctx context.Context, svc *service.Service, ref, explicitIfMatch string) (*int64, error) {
	if strings.TrimSpace(explicitIfMatch) != "" {
		return service.ParseIfMatchValue(explicitIfMatch)
	}
	t, err := svc.GetTask(ctx, ref)
	if err != nil {
		return nil, err
	}
	v := t.Version
	return &v, nil
}

func resolveDeletedTaskVersion(ctx context.Context, st *store.Store, ref, explicitIfMatch string) (*int64, error) {
	if strings.TrimSpace(explicitIfMatch) != "" {
		return service.ParseIfMatchValue(explicitIfMatch)
	}
	parsed, err := service.ParseTaskRef(ref)
	if err != nil {
		return nil, err
	}
	rq := st.ReadQueries()
	if parsed.ID != "" {
		t, qErr := rq.GetTaskByIDIncludeDeleted(ctx, parsed.ID)
		if qErr != nil {
			v := int64(1)
			return &v, nil
		}
		v := t.Version
		return &v, nil
	}
	t, qErr := rq.GetTaskByNumberIncludeDeleted(ctx, parsed.Number)
	if qErr != nil {
		v := int64(1)
		return &v, nil
	}
	v := t.Version
	return &v, nil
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
