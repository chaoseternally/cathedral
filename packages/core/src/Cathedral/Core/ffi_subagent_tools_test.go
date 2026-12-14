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
