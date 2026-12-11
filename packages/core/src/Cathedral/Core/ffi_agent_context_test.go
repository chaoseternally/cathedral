package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCathedralBasePromptLeadsAndSurvivesStripping(t *testing.T) {
	if !strings.HasPrefix(cathedralBasePrompt, "You are an agent running inside Cathedral.") {
		t.Fatalf("base prompt text drifted: %.40q", cathedralBasePrompt)
	}
	ensured := withCathedralBasePrompt("hook replacement only")
	if !strings.HasPrefix(ensured, cathedralBasePrompt) {
		t.Fatalf("base prompt must lead: %.80q", ensured)
	}
	if strings.Count(ensured, cathedralBasePrompt) != 1 {
		t.Fatalf("base prompt must appear once: %q", ensured)
	}
	moved := withCathedralBasePrompt("tail\n\n" + cathedralBasePrompt)
	if !strings.HasPrefix(moved, cathedralBasePrompt) || strings.Count(moved, cathedralBasePrompt) != 1 {
		t.Fatalf("moved base prompt must be restored to the front once: %.80q", moved)
	}
	if got := withCathedralBasePrompt(ensured); got != ensured {
		t.Fatalf("withCathedralBasePrompt must be idempotent")
	}
	joined := joinPromptLayers("", "ROLE", "  ", "PROJECT")
	if !strings.HasPrefix(joined, cathedralBasePrompt+"\n\nROLE\n\nPROJECT") {
		t.Fatalf("joinPromptLayers order wrong: %.120q", joined)
	}
}

func TestUseSkillLoadsRequestedSkillOnly(t *testing.T) {
	ws := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeSkill := func(dir, frontmatterName, body string) {
		skillDir := filepath.Join(ws, ".cathedral", "skills", dir)
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatalf("mkdir skill: %v", err)
		}
		content := "---\nname: " + frontmatterName + "\ndescription: Does " + frontmatterName + "\n---\n" + body
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatalf("write skill: %v", err)
		}
	}
	writeSkill("plan-x", "plan-x", "PLAN-BODY-SECRET")
	writeSkill("audit-x", "audit-x", "AUDIT-BODY-SECRET")

	// The catalog carries names + descriptions, never bodies.
	catalog := skillCatalogSection(discoverSkills(ws))
	if !strings.Contains(catalog, "- plan-x: Does plan-x") || !strings.Contains(catalog, "- audit-x: Does audit-x") {
		t.Fatalf("catalog missing entries: %q", catalog)
	}
	if strings.Contains(catalog, "PLAN-BODY-SECRET") || strings.Contains(catalog, "AUDIT-BODY-SECRET") {
		t.Fatalf("catalog leaked a skill body: %q", catalog)
	}

	// use_skill over the Go/MCP builtin path returns the requested body.
	d := &cathedralDaemon{workspaceDir: ws}
	out, err, handled := d.runBuiltinToolGo(context.Background(), ws, "use_skill", map[string]string{"name": "audit-x"})
	if !handled || err != nil || !strings.Contains(out, "AUDIT-BODY-SECRET") {
		t.Fatalf("use_skill audit-x: out=%q err=%v handled=%v", out, err, handled)
	}
	if strings.Contains(out, "PLAN-BODY-SECRET") {
		t.Fatalf("use_skill returned another skill's body: %q", out)
	}
	if _, err, handled := d.runBuiltinToolGo(context.Background(), ws, "use_skill", map[string]string{"name": "missing-x"}); !handled || err == nil {
		t.Fatalf("use_skill missing must error, handled=%v err=%v", handled, err)
	}
	if _, err, handled := d.runBuiltinToolGo(context.Background(), ws, "use_skill", map[string]string{"name": "../escape"}); !handled || err == nil {
		t.Fatalf("use_skill traversal must error, handled=%v err=%v", handled, err)
	}
}
