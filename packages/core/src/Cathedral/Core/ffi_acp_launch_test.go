package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestACPLauchShortMapping(t *testing.T) {
	cases := map[string]string{
		"agy-acp":         "agy",
		"agy":             "agy",
		"antigravity-acp": "agy",
		"antigravity":     "agy",
		"codex-acp":       "codex",
		"codex":           "codex",
		"opencode-acp":    "opencode",
		"opencode":        "opencode",
		"  AGY-ACP ":      "agy",
		"unknown":         "unknown",
		"":                "",
	}
	for provider, want := range cases {
		if got := acpLaunchShort(provider); got != want {
			t.Errorf("acpLaunchShort(%q) = %q, want %q", provider, got, want)
		}
	}
	cmdKey, argsKey, envKey := acpLaunchSettingKeys("agy-acp")
	if cmdKey != "acp_launch_agy_command" || argsKey != "acp_launch_agy_args_text" || envKey != "acp_launch_agy_env_text" {
		t.Fatalf("setting keys = %q, %q, %q", cmdKey, argsKey, envKey)
	}
	if got := acpProviderFullID("agy"); got != "agy-acp" {
		t.Fatalf("acpProviderFullID(agy) = %q, want agy-acp", got)
	}
	if got := acpProviderFullID("antigravity-acp"); got != "agy-acp" {
		t.Fatalf("acpProviderFullID(antigravity-acp) = %q, want agy-acp", got)
	}
}

func TestResolveACPLaunchWithOverrideMergeAndScrub(t *testing.T) {
	echoBin, err := exec.LookPath("echo")
	if err != nil {
		t.Skipf("echo not found in PATH: %v", err)
	}
	ov := acpLaunchOverride{
		command: echoBin,
		args:    []string{"hello", "--flag"},
		hasArgs: true,
		env: map[string]string{
			"GEMINI_API_KEY": "secret",
			"GOOGLE_API_KEY": "secret2",
			"FOO":            "y",
		},
	}
	spec, err := resolveACPLaunchWithOverride("agy-acp", "/tmp", ov)
	if err != nil {
		t.Fatalf("resolveACPLaunchWithOverride: %v", err)
	}
	if spec.bin != echoBin {
		t.Fatalf("spec.bin = %q, want %q", spec.bin, echoBin)
	}
	if spec.cmdDir != "/tmp" {
		t.Fatalf("spec.cmdDir = %q, want /tmp", spec.cmdDir)
	}
	if len(spec.args) != 2 || spec.args[0] != "hello" || spec.args[1] != "--flag" {
		t.Fatalf("spec.args = %v, want override args", spec.args)
	}
	if spec.provider != "agy-acp" {
		t.Fatalf("spec.provider = %q, want agy-acp", spec.provider)
	}
	hasFoo := false
	for _, kv := range spec.env {
		if strings.HasPrefix(kv, "GEMINI_API_KEY=") || strings.HasPrefix(kv, "GOOGLE_API_KEY=") {
			t.Fatalf("agy scrub must win over override env, got %q in %v", kv, spec.env)
		}
		if kv == "FOO=y" {
			hasFoo = true
		}
	}
	if !hasFoo {
		t.Fatalf("spec.env = %v, want FOO=y merged in", spec.env)
	}

	// A command with whitespace is rejected before any PATH lookup.
	if _, err := resolveACPLaunchWithOverride("agy-acp", "/tmp", acpLaunchOverride{command: "echo hi"}); err == nil {
		t.Fatal("whitespace command must fail")
	}
	// An unknown command fails with the not-found wording.
	if _, err := resolveACPLaunchWithOverride("agy-acp", "/tmp", acpLaunchOverride{command: "cathedral-no-such-binary-acp-launch"}); err == nil ||
		!strings.Contains(err.Error(), "not found") {
		t.Fatalf("unknown command error = %v, want not found", err)
	}
	// Without an override command a failed stock launch still errors.
	if _, err := resolveACPLaunchWithOverride("totally-unknown", "/tmp", acpLaunchOverride{}); err == nil {
		t.Fatal("unsupported provider without override must fail")
	}
}

func TestACPLauchOverrideParsing(t *testing.T) {
	store := newCheckpointTestStore(t)
	if _, err := store.db.Exec("CREATE TABLE IF NOT EXISTS settings ( key TEXT PRIMARY KEY, value TEXT NOT NULL )"); err != nil {
		t.Fatalf("ddl: %v", err)
	}
	cmdKey, argsKey, envKey := acpLaunchSettingKeys("agy-acp")
	for key, value := range map[string]string{
		cmdKey:  "  /bin/echo  ",
		argsKey: "acp\n\n--flag\n  spaced arg  \n",
		envKey:  "# comment\nFOO=bar\nINVALIDLINE\n=orphan\nEMPTY=\nBAZ=a=b\r\n",
	} {
		if err := store.setSetting(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	d := &cathedralDaemon{store: store}
	ov := d.acpLaunchOverride("agy-acp")
	if ov.command != "/bin/echo" {
		t.Fatalf("command = %q, want trimmed /bin/echo", ov.command)
	}
	if !ov.hasArgs || len(ov.args) != 3 || ov.args[0] != "acp" || ov.args[1] != "--flag" || ov.args[2] != "spaced arg" {
		t.Fatalf("args = %v (hasArgs %v), want [acp --flag spaced arg]", ov.args, ov.hasArgs)
	}
	if ov.env["FOO"] != "bar" || ov.env["BAZ"] != "a=b" {
		t.Fatalf("env = %v, want FOO=bar and BAZ=a=b", ov.env)
	}
	if v, ok := ov.env["EMPTY"]; !ok || v != "" {
		t.Fatalf("env[EMPTY] = %q present %v, want present empty", v, ok)
	}
	if _, ok := ov.env[""]; ok {
		t.Fatalf("env must not carry the orphan empty key: %v", ov.env)
	}
	if len(ov.env) != 3 {
		t.Fatalf("env = %v, want exactly FOO, EMPTY, BAZ", ov.env)
	}

	// A provider with nothing stored resolves to an empty override, and a
	// nil daemon is safe everywhere.
	if got := d.acpLaunchOverride("codex-acp"); got.command != "" || got.hasArgs || len(got.env) != 0 {
		t.Fatalf("empty override = %+v, want zero value", got)
	}
	var nilDaemon *cathedralDaemon
	if got := nilDaemon.acpLaunchOverride("agy-acp"); got.command != "" || got.hasArgs {
		t.Fatalf("nil daemon override = %+v, want zero value", got)
	}
	if got := nilDaemon.acpProviderAvailableFor("agy-acp"); got != acpProviderAvailable("agy-acp") {
		t.Fatalf("nil daemon availability = %v, want stock %v", got, acpProviderAvailable("agy-acp"))
	}
}

func TestACPAuthHintWrap(t *testing.T) {
	hint := acpAuthHintFor("agy-acp")
	if hint == "" {
		t.Fatal("agy hint must be non-empty")
	}
	if acpAuthHintFor("codex-acp") == "" || acpAuthHintFor("opencode-acp") == "" || acpAuthHintFor("unknown") != "" {
		t.Fatal("hint coverage: want agy/codex/opencode hints, none for unknown")
	}
	err := errors.New("401 auth required")
	wrapped := withACPAuthHint("agy-acp", err)
	if wrapped == nil || !strings.Contains(wrapped.Error(), hint) {
		t.Fatalf("wrapped = %v, want hint appended", wrapped)
	}
	if n := strings.Count(wrapped.Error(), hint); n != 1 {
		t.Fatalf("hint appears %d times, want exactly 1: %q", n, wrapped.Error())
	}
	again := withACPAuthHint("agy-acp", wrapped)
	if n := strings.Count(again.Error(), hint); n != 1 {
		t.Fatalf("re-wrapped hint appears %d times, want exactly 1: %q", n, again.Error())
	}
	if got := withACPAuthHint("agy-acp", errors.New("boom")); got == nil || got.Error() != "boom" {
		t.Fatalf("non-auth error = %v, want unchanged boom", got)
	}
	if got := withACPAuthHint("agy-acp", nil); got != nil {
		t.Fatalf("nil error = %v, want nil", got)
	}
}

func TestACPAuthCache(t *testing.T) {
	d := &cathedralDaemon{}
	// Nothing recorded and no force: unknown, and no probe is launched.
	if entry := d.checkACPAuth(context.Background(), "agy-acp", false); entry.State != "unknown" {
		t.Fatalf("unprobed state = %q, want unknown", entry.State)
	}
	d.recordACPAuth("agy-acp", errors.New("401 auth required"))
	entry := d.checkACPAuth(context.Background(), "agy-acp", false)
	if entry.State != "auth_required" {
		t.Fatalf("state = %q, want auth_required", entry.State)
	}
	if entry.Hint != acpAuthHintFor("agy-acp") {
		t.Fatalf("hint = %q, want %q", entry.Hint, acpAuthHintFor("agy-acp"))
	}
	if entry.At.IsZero() {
		t.Fatal("recorded entry must carry a timestamp")
	}
	// A non-auth failure is not an auth conclusion and keeps the cache.
	d.recordACPAuth("agy-acp", errors.New("boom"))
	if entry := d.checkACPAuth(context.Background(), "agy-acp", false); entry.State != "auth_required" {
		t.Fatalf("state after non-auth error = %q, want auth_required kept", entry.State)
	}
	// Success records "ok" under the same provider.
	d.recordACPAuth("agy-acp", nil)
	if entry := d.checkACPAuth(context.Background(), "agy-acp", false); entry.State != "ok" || entry.Hint != "" {
		t.Fatalf("ok entry = %+v, want state ok with no hint", entry)
	}
	// Short and full ids share one cache slot.
	d.recordACPAuth("agy", errors.New("authentication required"))
	if entry := d.checkACPAuth(context.Background(), "agy-acp", false); entry.State != "auth_required" {
		t.Fatalf("short/full cache state = %q, want auth_required", entry.State)
	}
	d.clearACPAuth("agy-acp")
	if _, ok := d.acpAuthCached("agy-acp"); ok {
		t.Fatal("cleared entry must be gone")
	}
	if entry := d.checkACPAuth(context.Background(), "agy-acp", false); entry.State != "unknown" {
		t.Fatalf("state after clear = %q, want unknown", entry.State)
	}
}
