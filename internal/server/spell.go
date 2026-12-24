package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Spell entry and command shapes mirroring the JSON surface of the spell CLI
// described in docs/design.md. Spellbook data always comes from the binary;
// the server only decodes it.

// ToolInfo is one installed tool from `spell list --json`. EntryCount
// duplicates Entries for templates and is not serialized.
type ToolInfo struct {
	Tool       string   `json:"tool"`
	Name       string   `json:"name"`
	Version    string   `json:"version"`
	Entries    int      `json:"entries"`
	EntryCount int      `json:"-"`
	Bootstrap  bool     `json:"bootstrap"`
	Installed  bool     `json:"installed"`
	Summary    string   `json:"summary"`
	Aliases    []string `json:"aliases,omitempty"`
	SourceRef  string   `json:"source_ref,omitempty"`
}

// ID returns the stable tool identifier (the tool pack ID).
func (t ToolInfo) ID() string { return t.Tool }

// SearchHit is one result from `spell --json -n N "query"`. Tool is the
// canonical tool ID, ToolName the binary display name.
type SearchHit struct {
	EntryID  string   `json:"entry_id"`
	Tool     string   `json:"tool"`
	ToolName string   `json:"tool_name,omitempty"`
	Path     []string `json:"path,omitempty"`
	Summary  string   `json:"summary"`
	Score    float64  `json:"score"`
}

// APISearchHit is the public /api/search hit shape, which adds display fields.
type APISearchHit struct {
	EntryID  string   `json:"entry_id"`
	Tool     string   `json:"tool"`
	ToolName string   `json:"tool_name"`
	Path     []string `json:"path"`
	Command  string   `json:"command"`
	Summary  string   `json:"summary"`
	Score    float64  `json:"score"`
	URL      string   `json:"url"`
}

// Flag is a command-line option of a spellbook entry.
type Flag struct {
	Name        string `json:"name"`
	Short       string `json:"short,omitempty"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
	Repeatable  bool   `json:"repeatable,omitempty"`
	Global      bool   `json:"global,omitempty"`
	SingleDash  bool   `json:"single_dash,omitempty"`
}

// Arg is a positional argument of a spellbook entry.
type Arg struct {
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Default     string `json:"default,omitempty"`
	Variadic    bool   `json:"variadic,omitempty"`
}

// Example is a documented usage example for a spellbook entry.
type Example struct {
	Command     string `json:"command"`
	Description string `json:"description,omitempty"`
}

// Entry is the full spellbook entry returned by `spell <tool> <path...> --json`.
type Entry struct {
	ID          string    `json:"id"`
	Tool        string    `json:"tool"`
	Path        []string  `json:"path,omitempty"`
	Summary     string    `json:"summary"`
	Intent      string    `json:"intent,omitempty"`
	Explanation string    `json:"explanation,omitempty"`
	Synopsis    string    `json:"synopsis,omitempty"`
	Usage       []string  `json:"usage,omitempty"`
	Args        []Arg     `json:"args,omitempty"`
	Flags       []Flag    `json:"flags,omitempty"`
	Examples    []Example `json:"examples,omitempty"`
	Related     []string  `json:"related,omitempty"`
	RiskHints   []string  `json:"risk_hints,omitempty"`
	SourceRef   string    `json:"source_ref,omitempty"`
}

// EntrySummary is the lighter entry shape embedded in tool detail payloads.
type EntrySummary struct {
	ID          string    `json:"id"`
	Tool        string    `json:"tool"`
	Path        []string  `json:"path,omitempty"`
	Summary     string    `json:"summary"`
	Explanation string    `json:"explanation,omitempty"`
	Synopsis    string    `json:"synopsis,omitempty"`
	Args        []Arg     `json:"args,omitempty"`
	Flags       []Flag    `json:"flags,omitempty"`
	Examples    []Example `json:"examples,omitempty"`
	RiskHints   []string  `json:"risk_hints,omitempty"`
}

// ToolGroup is one command-path group in a tool detail payload.
type ToolGroup struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// ToolDetail is the payload of `spell tool <tool> --json`. The tool overview
// from the CLI embeds full Entry objects; decoding into EntrySummary keeps the
// fields the server renders and API exposes.
type ToolDetail struct {
	Tool    ToolInfo       `json:"tool"`
	Groups  []ToolGroup    `json:"groups"`
	Entries []EntrySummary `json:"entries"`
}

// Completion is one suggestion from `spell complete --json`.
type Completion struct {
	Text        string `json:"text"`
	Append      string `json:"append"`
	Display     string `json:"display"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	EntryID     string `json:"entry_id"`
}

// CastProposal is one validated command proposal from `spell cast --json`.
// RiskHints is always serialized as an array so the web client sees a stable
// shape.
type CastProposal struct {
	Argv        []string `json:"argv"`
	Explanation string   `json:"explanation"`
	EntryID     string   `json:"entry_id"`
	Tool        string   `json:"tool"`
	RiskHints   []string `json:"risk_hints"`
	Destructive bool     `json:"destructive"`
}

// CastResult is the payload of `spell cast --json "<goal>"`. Proposals is
// always an array (possibly empty).
type CastResult struct {
	Goal      string         `json:"goal"`
	Proposals []CastProposal `json:"proposals"`
	Note      string         `json:"note"`
	Retrieved int            `json:"retrieved"`
	Model     string         `json:"model"`
}

// ExecFunc runs a spell command described by argv (without the binary) and
// returns stdout. The default executor starts the spell binary directly as an
// argv subprocess, never through a shell. Tests replace it with a fake.
type ExecFunc func(ctx context.Context, env []string, args ...string) ([]byte, error)

// Runner invokes the spell CLI. All spellbook data flows through it.
type Runner struct {
	// Bin is the spell binary path.
	Bin string
	// PacksDir is exported to the child as SPELL_PACKS_DIR.
	PacksDir string
	// Packs lists the pack IDs ensured at startup.
	Packs []string
	// CastEnv holds extra environment variables (provider settings) set only
	// for `spell cast` invocations.
	CastEnv []string
	// BaseEnv, when non-nil, is the parent environment the child receives.
	// When nil os.Environ() is used. Tests set it to isolate children.
	BaseEnv []string
	// Exec executes one spell invocation. When nil the real binary is used.
	Exec ExecFunc
	// Logf receives pack setup progress and non-fatal diagnostics.
	Logf func(format string, args ...any)
	// maxOutput bounds captured stdout per invocation.
	maxOutput int
}

const maxSpellOutput = 16 << 20 // 16 MiB cap on spell stdout

// NewRunner builds a Runner for the given binary and packs directory.
func NewRunner(bin, packsDir string, packs []string, castEnv []string, logf func(string, ...any)) *Runner {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Runner{
		Bin:       bin,
		PacksDir:  packsDir,
		Packs:     packs,
		CastEnv:   castEnv,
		Logf:      logf,
		maxOutput: maxSpellOutput,
	}
}

// baseEnv returns the parent environment with SPELL_PACKS_DIR set to the
// configured packs directory. Parent SPELL_PACKS_DIR is replaced, not
// duplicated, and provider cast variables are stripped from the base
// environment so only cast invocations receive them (from server config).
func (r *Runner) baseEnv() []string {
	parent := r.BaseEnv
	if parent == nil {
		parent = os.Environ()
	}
	var env []string
	for _, kv := range parent {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch key {
		case "SPELL_PACKS_DIR", "TOKENHARBOR_API_KEY", "SPELL_LLM_BASE_URL",
			"SPELL_LLM_MODEL", "SPELL_LLM_FALLBACK_MODEL", "SPELL_LLM_API_KEY",
			"SPELL_CAST_MODE", "SPELL_CAST_SERVER_URL", "SPELL_CAST_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	if r.PacksDir != "" {
		env = append(env, "SPELL_PACKS_DIR="+r.PacksDir)
	}
	return env
}

// exec runs one spell invocation. The child environment always has
// SPELL_PACKS_DIR set; for cast the caller passes provider variables in
// extraEnv. Parent TOKENHARBOR_API_KEY / SPELL_LLM_* variables are stripped
// from the base environment so the server's config is the only source.
func (r *Runner) exec(ctx context.Context, extraEnv []string, args ...string) ([]byte, error) {
	env := r.baseEnv()
	if isCastInvocation(args) {
		env = append(env, extraEnv...)
	}
	if r.Exec != nil {
		return r.Exec(ctx, env, args...)
	}
	return defaultExec(ctx, r.Bin, env, nil, args, r.outputLimit())
}

func isCastInvocation(args []string) bool {
	return len(args) > 0 && args[0] == "cast"
}

func (r *Runner) outputLimit() int {
	if r.maxOutput > 0 {
		return r.maxOutput
	}
	return maxSpellOutput
}

// defaultExec runs bin with args directly (no shell) using a bounded stdout
// buffer, returning an error that includes a short stderr excerpt.
func defaultExec(ctx context.Context, bin string, baseEnv, extraEnv, args []string, limit int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = append(baseEnv, extraEnv...)
	cmd.WaitDelay = 2 * time.Second
	var stdout limitedBuffer
	stdout.limit = limit
	var stderr limitedBuffer
	stderr.limit = 4096
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("spell %s timed out", strings.Join(args, " "))
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("spell %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

// limitedBuffer captures at most limit bytes and silently discards the rest.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	if rem := b.limit - b.buf.Len(); rem > 0 {
		if len(p) > rem {
			b.buf.Write(p[:rem])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) Bytes() []byte { return b.buf.Bytes() }
func (b *limitedBuffer) String() string {
	return b.buf.String()
}

// EnsurePacks runs `spell add <packs>` once at startup. It tolerates the
// "bootstrap" and "up-to-date" outcomes reported by the CLI and returns a
// descriptive error only when the command fails outright.
func (r *Runner) EnsurePacks(ctx context.Context) error {
	if len(r.PacksDir) == 0 {
		return errors.New("spell packs directory is not configured")
	}
	if err := os.MkdirAll(r.PacksDir, 0o700); err != nil {
		return fmt.Errorf("create packs directory: %w", err)
	}
	if len(r.packArgs()) == 0 {
		r.Logf("no spell packs configured; skipping pack setup")
		return nil
	}
	args := append([]string{"add"}, r.packArgs()...)
	out, err := r.exec(ctx, nil, args...)
	if err != nil {
		return fmt.Errorf("ensure packs: %w", err)
	}
	// The CLI reports per-pack status lines (installed, up-to-date,
	// bootstrap). Any output here is informational; a real failure exits
	// non-zero and is reported above.
	r.Logf("packs ensured (%s): %s", strings.Join(r.packArgs(), ","), oneLine(string(out)))
	return nil
}

func (r *Runner) packArgs() []string {
	// Pass one argument per pack ID for portability across flag parsers.
	var out []string
	for _, p := range r.Packs {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}

// decodeJSON decodes a spell JSON payload. An empty payload is treated as an
// empty list for array commands by the callers that allow it.
func decodeJSON(data []byte, dst any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("spell returned empty output")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("parse spell JSON: %w", err)
	}
	return nil
}

// normalize fills derived fields after decoding.
func (t *ToolInfo) normalize() {
	t.EntryCount = t.Entries
	if t.Name == "" {
		t.Name = t.Tool
	}
}

// ListTools runs `spell list --json`.
func (r *Runner) ListTools(ctx context.Context, timeout time.Duration) ([]ToolInfo, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := r.exec(cctx, nil, "list", "--json")
	if err != nil {
		return nil, err
	}
	var tools []ToolInfo
	if err := decodeJSON(out, &tools); err != nil {
		return nil, err
	}
	for i := range tools {
		tools[i].normalize()
	}
	return tools, nil
}

// InstalledTools returns tools that are available for browsing: installed
// packs plus bootstrap packs, which are embedded in the spell binary and
// report installed=false with bootstrap=true in `spell list --json` yet are
// always available. The CLI order is preserved.
func (r *Runner) InstalledTools(ctx context.Context, timeout time.Duration) ([]ToolInfo, error) {
	tools, err := r.ListTools(ctx, timeout)
	if err != nil {
		return nil, err
	}
	out := make([]ToolInfo, 0, len(tools))
	for _, t := range tools {
		if t.Installed || t.Bootstrap {
			out = append(out, t)
		}
	}
	return out, nil
}

// Search runs `spell --json -n N [-t tool] "query"`.
func (r *Runner) Search(ctx context.Context, timeout time.Duration, query string, limit int, tool string) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 10
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{"--json", "-n", fmt.Sprintf("%d", limit)}
	if strings.TrimSpace(tool) != "" {
		args = append(args, "-t", tool)
	}
	args = append(args, query)
	out, err := r.exec(cctx, nil, args...)
	if err != nil {
		return nil, err
	}
	var hits []SearchHit
	if err := decodeJSON(out, &hits); err != nil {
		return nil, err
	}
	return hits, nil
}

// EntryByPath runs `spell <tool> <path...> --json`.
func (r *Runner) EntryByPath(ctx context.Context, timeout time.Duration, tool string, path []string) (*Entry, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := []string{tool}
	args = append(args, path...)
	args = append(args, "--json")
	out, err := r.exec(cctx, nil, args...)
	if err != nil {
		return nil, err
	}
	var entry Entry
	if err := decodeJSON(out, &entry); err != nil {
		return nil, err
	}
	return &entry, nil
}

// toolInfoWire decodes the tool object embedded in `spell tool --json`, which
// uses "id" for the tool identifier rather than the "tool" key used by
// `spell list --json`.
type toolInfoWire struct {
	ToolInfo
	ID string `json:"id"`
}

// ToolDetail runs `spell tool <tool> --json`.
func (r *Runner) ToolDetail(ctx context.Context, timeout time.Duration, tool string) (*ToolDetail, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := r.exec(cctx, nil, "tool", tool, "--json")
	if err != nil {
		return nil, err
	}
	var wire struct {
		Tool    toolInfoWire   `json:"tool"`
		Groups  []ToolGroup    `json:"groups"`
		Entries []EntrySummary `json:"entries"`
	}
	if err := decodeJSON(out, &wire); err != nil {
		return nil, err
	}
	toolInfo := wire.Tool.ToolInfo
	if toolInfo.Tool == "" {
		toolInfo.Tool = wire.Tool.ID
	}
	// `spell tool --json` reports the command count as entry_count and omits
	// the entries field, so derive it from the embedded list when absent.
	if toolInfo.Entries == 0 {
		toolInfo.Entries = len(wire.Entries)
	}
	toolInfo.normalize()
	return &ToolDetail{Tool: toolInfo, Groups: wire.Groups, Entries: wire.Entries}, nil
}

// Complete runs `spell complete --line L --cursor C --json`.
func (r *Runner) Complete(ctx context.Context, timeout time.Duration, line string, cursor int) ([]Completion, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := r.exec(cctx, nil, "complete", "--line", line, "--cursor", fmt.Sprintf("%d", cursor), "--json")
	if err != nil {
		return nil, err
	}
	var suggestions []Completion
	if err := decodeJSON(out, &suggestions); err != nil {
		return nil, err
	}
	return suggestions, nil
}

// Cast runs `spell cast --json "<goal>"` with the provider environment set.
func (r *Runner) Cast(ctx context.Context, timeout time.Duration, goal string) (*CastResult, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := r.exec(cctx, r.CastEnv, "cast", "--json", goal)
	if err != nil {
		return nil, err
	}
	var result CastResult
	if err := decodeJSON(out, &result); err != nil {
		return nil, err
	}
	if result.Proposals == nil {
		result.Proposals = []CastProposal{}
	}
	return &result, nil
}

// PacksPath returns the packs directory under dataDir.
func PacksPath(dataDir string) string {
	return filepath.Join(dataDir, "packs")
}
