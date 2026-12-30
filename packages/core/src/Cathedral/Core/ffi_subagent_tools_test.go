package main

import (
	"context"
	"testing"
)

func builtInToolNamesFor(ctx context.Context) map[string]bool {
	names := map[string]bool{}
	for _, tool := range builtInOpenAIToolsFor(ctx) {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		names[name] = true
	}
	return names
}

func TestSubagentRolePolicyFiltersOfferedTools(t *testing.T) {
	ctx := context.WithValue(context.Background(), subagentContextKey{}, &subagentRuntime{
		taskID: "sub_1",
		overrides: map[string]string{
			"fs_write": "deny",
			"shell":    "ask",
		},
	})
	names := builtInToolNamesFor(ctx)
	for _, hidden := range []string{"write", "edit", "shell", "subagent_spawn"} {
		if names[hidden] {
			t.Fatalf("subagent must not be offered %q (offered %v)", hidden, names)
		}
	}
	for _, kept := range []string{"read", "glob", "grep", "web_fetch"} {
		if !names[kept] {
			t.Fatalf("subagent must still be offered %q (offered %v)", kept, names)
		}
	}

	allowed := context.WithValue(context.Background(), subagentContextKey{}, &subagentRuntime{
		taskID:    "sub_2",
		overrides: map[string]string{"fs_write": "allow"},
	})
	allowedNames := builtInToolNamesFor(allowed)
	for _, kept := range []string{"write", "edit"} {
		if !allowedNames[kept] {
			t.Fatalf("explicitly allowed effect must offer %q (offered %v)", kept, allowedNames)
		}
	}
}

func TestPolicyProfileHidesDeniedTools(t *testing.T) {
	pol := policyProfile{
		FsRead:   "allow",
		FsWrite:  "ask",
		Shell:    "ask",
		Net:      "deny",
		Mcp:      "deny",
		Subagent: "deny",
	}
	names := map[string]bool{}
	for _, tool := range builtInOpenAIToolsForPolicy(context.Background(), pol) {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		names[name] = true
	}
	for _, hidden := range []string{"web_fetch", "subagent_spawn", "subagent_wait", "subagent_status", "subagent_cancel"} {
		if names[hidden] {
			t.Fatalf("denied effect must not offer %q (offered %v)", hidden, names)
		}
	}
	for _, kept := range []string{"read", "write", "edit", "glob", "grep", "shell"} {
		if !names[kept] {
			t.Fatalf("allow/ask effect must still offer %q (offered %v)", kept, names)
		}
	}

	// Subagents also inherit base policy denies and asks (ask -> deny).
	subCtx := context.WithValue(context.Background(), subagentContextKey{}, &subagentRuntime{
		taskID:    "sub_pol",
		overrides: map[string]string{},
	})
	subNames := map[string]bool{}
	for _, tool := range builtInOpenAIToolsForPolicy(subCtx, pol) {
		fn, _ := tool["function"].(map[string]any)
		name, _ := fn["name"].(string)
		subNames[name] = true
	}
	for _, hidden := range []string{"web_fetch", "write", "edit", "shell", "subagent_spawn"} {
		if subNames[hidden] {
			t.Fatalf("subagent must not be offered %q under base policy (offered %v)", hidden, subNames)
		}
	}
	for _, kept := range []string{"read", "glob", "grep"} {
		if !subNames[kept] {
			t.Fatalf("subagent must still be offered %q (offered %v)", kept, subNames)
		}
	}
}
