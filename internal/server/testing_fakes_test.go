package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// fakeSpell is an in-memory ExecFunc that emulates the spell CLI JSON
// surface from docs/design.md. It records every invocation so tests can
// assert on argv and environment.
type fakeSpell struct {
	tools       []ToolInfo
	details     map[string]ToolDetail
	entries     map[string]Entry
	searchHits  []SearchHit
	completions []Completion
	castResult  CastResult
	castErr     error
	listErr     error
	searchErr   error
	detailErr   error
	entryErr    error
	completeErr error

	calls    [][]string
	envs     [][]string
	failAdd  bool
	listJSON []byte
}

func newFakeSpell() *fakeSpell {
	return &fakeSpell{
		details: make(map[string]ToolDetail),
		entries: make(map[string]Entry),
	}
}

func (f *fakeSpell) addTool(t ToolInfo, entries ...EntrySummary) {
	t.normalize()
	f.tools = append(f.tools, t)
	groups := []ToolGroup{}
	seen := map[string]int{}
	for _, e := range entries {
		grp := ""
		if len(e.Path) > 0 {
			grp = e.Path[0]
		}
		if _, ok := seen[grp]; !ok {
			groups = append(groups, ToolGroup{Name: grp})
		}
		seen[grp]++
	}
	for i := range groups {
		groups[i].Count = seen[groups[i].Name]
	}
	f.details[t.Tool] = ToolDetail{Tool: t, Groups: groups, Entries: entries}
}

func (f *fakeSpell) addEntry(e Entry) {
	f.entries[e.ID] = e
}

func (f *fakeSpell) exec(_ context.Context, env []string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	f.envs = append(f.envs, append([]string(nil), env...))
	if len(args) == 0 {
		return nil, fmt.Errorf("no args")
	}
	if args[0] == "add" {
		if f.failAdd {
			return nil, fmt.Errorf("add failed")
		}
		return []byte("  git          bootstrap\n  gh           installed\n"), nil
	}
	if args[0] == "list" && len(args) == 2 && args[1] == "--json" {
		if f.listErr != nil {
			return nil, f.listErr
		}
		if f.listJSON != nil {
			return f.listJSON, nil
		}
		return json.Marshal(f.tools)
	}
	if args[0] == "tool" && len(args) == 3 && args[2] == "--json" {
		if f.detailErr != nil {
			return nil, f.detailErr
		}
		d, ok := f.details[args[1]]
		if !ok {
			return nil, fmt.Errorf("tool %q is not installed", args[1])
		}
		return json.Marshal(d)
	}
	if args[0] == "complete" {
		if f.completeErr != nil {
			return nil, f.completeErr
		}
		return json.Marshal(f.completions)
	}
	if args[0] == "cast" && len(args) >= 3 && args[1] == "--json" {
		if f.castErr != nil {
			return nil, f.castErr
		}
		return json.Marshal(f.castResult)
	}
	if args[0] == "--json" {
		if f.searchErr != nil {
			return nil, f.searchErr
		}
		return json.Marshal(f.searchHits)
	}
	// Entry by path: <tool> <path...> --json
	if len(args) >= 2 && args[len(args)-1] == "--json" {
		if f.entryErr != nil {
			return nil, f.entryErr
		}
		path := strings.Join(args[1:len(args)-1], " ")
		for _, e := range f.entries {
			if e.Tool == args[0] && strings.Join(e.Path, " ") == path {
				return json.Marshal(e)
			}
		}
		return nil, fmt.Errorf("entry not found: %s %s", args[0], path)
	}
	return nil, fmt.Errorf("unexpected spell invocation: %v", args)
}

// fixture returns a fake spellbook with git and docker tools.
func fixture() *fakeSpell {
	f := newFakeSpell()
	git := ToolInfo{
		Tool: "git", Name: "git", Version: "2.47.0", Entries: 3, Bootstrap: true,
		Summary: "Distributed version control", Aliases: []string{"g"},
	}
	f.addTool(git,
		EntrySummary{ID: "git:commit", Tool: "git", Path: []string{"commit"}, Summary: "Record changes", Explanation: "Create a commit", Flags: []Flag{{Name: "amend", Description: "Amend the previous commit"}, {Name: "message", Short: "m", Type: "string", Description: "Commit message"}}},
		EntrySummary{ID: "git:push", Tool: "git", Path: []string{"push"}, Summary: "Update remote refs", Explanation: "Push commits", RiskHints: []string{"remote"}},
		EntrySummary{ID: "git:log", Tool: "git", Path: []string{"log"}, Summary: "Show commit logs", Explanation: "List history"},
	)
	docker := ToolInfo{
		Tool: "docker", Name: "docker", Version: "27.0.0", Entries: 1, Installed: true,
		Summary: "Container engine",
	}
	f.addTool(docker,
		EntrySummary{ID: "docker:run", Tool: "docker", Path: []string{"run"}, Summary: "Run a container", Explanation: "Create and start a container"},
	)
	// Uninstalled non-bootstrap tool in list output must be hidden from
	// /api/tools.
	f.tools = append(f.tools, ToolInfo{Tool: "aws", Name: "aws", Installed: false, Summary: "Cloud"})

	f.addEntry(Entry{
		ID: "git:commit", Tool: "git", Path: []string{"commit"}, Summary: "Record changes", Explanation: "Create a commit",
		Synopsis: "git commit [options]", Usage: []string{"git commit -m <message>"},
		Args: []Arg{{Name: "pathspec", Description: "Files to commit"}},
		Flags: []Flag{
			{Name: "amend", Description: "Amend the previous commit"},
			{Name: "message", Short: "m", Type: "string", Description: "Commit message"},
		},
		Examples:  []Example{{Command: "git commit -m 'initial'", Description: "First commit"}},
		Related:   []string{"git:push"},
		RiskHints: []string{"history"},
		SourceRef: "git-commit(1)",
	})
	f.addEntry(Entry{ID: "git:push", Tool: "git", Path: []string{"push"}, Summary: "Update remote refs", Explanation: "Push commits", RiskHints: []string{"remote"}})
	f.addEntry(Entry{ID: "git:log", Tool: "git", Path: []string{"log"}, Summary: "Show commit logs"})
	f.searchHits = []SearchHit{
		{EntryID: "git:commit", Tool: "git", Path: []string{"commit"}, Summary: "Record changes", Score: 12.5},
		{EntryID: "git:push", Tool: "git", Path: []string{"push"}, Summary: "Update remote refs", Score: 4.2},
	}
	f.completions = []Completion{
		{Text: "commit", Append: "mit", Display: "commit", Description: "Record changes", Kind: "command", EntryID: "git:commit"},
	}
	f.castResult = CastResult{
		Goal: "undo last commit",
		Proposals: []CastProposal{
			{Argv: []string{"git", "commit", "--amend", "--no-edit"}, Explanation: "Amend the last commit", EntryID: "git:commit", Tool: "git"},
		},
		Note:      "validated",
		Retrieved: 1,
		Model:     "deepseek-v4.1-flash:free",
	}
	return f
}
