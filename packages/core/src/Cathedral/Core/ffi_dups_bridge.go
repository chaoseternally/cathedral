package main

import (
	"encoding/json"
	"errors"

	"flick.app/flickrt"
)

func ffiDupsBridgeLinked(_ *flickrt.Fiber, probeVal flickrt.Value) flickrt.Value {
	return probeVal
}

type dupsCallResult struct {
	OK      bool   `json:"ok"`
	Value   string `json:"value"`
	Updated string `json:"updated"`
	Error   string `json:"error"`
}

func parseDupsResult(raw string) (dupsCallResult, error) {
	var res dupsCallResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		return dupsCallResult{}, err
	}
	return res, nil
}

func callHandoffTokenCapDups(raw string) int {
	return int(F_Cathedral_Core_DupsBridge__handoff_token_cap(flickBridgeFiber(), raw))
}

func callRenderPortableHandoffDups(sessionID, summary, messagesJSON string, tokenCap int) string {
	return F_Cathedral_Core_DupsBridge__render_portable_handoff(
		flickBridgeFiber(),
		sessionID,
		summary,
		messagesJSON,
		int32(tokenCap),
	)
}

func callPluginAssetPathDups(root, rel string) (string, error) {
	res, err := parseDupsResult(F_Cathedral_Core_DupsBridge__plugin_asset_path_json(
		flickBridgeFiber(),
		root,
		rel,
	))
	if err != nil {
		return "", err
	}
	if !res.OK {
		return "", errors.New(res.Error)
	}
	return res.Value, nil
}

func callInstructionsEnabledDups(setting, env string) bool {
	return F_Cathedral_Core_DupsBridge__instructions_enabled(flickBridgeFiber(), setting, env)
}

func callInstructionsSectionDups(workspace, setting, env string) string {
	return F_Cathedral_Core_DupsBridge__instructions_section(
		flickBridgeFiber(),
		workspace,
		setting,
		env,
	)
}

func callInstructionsCandidatesDups(workspace string) []string {
	raw := F_Cathedral_Core_DupsBridge__instructions_candidates_json(flickBridgeFiber(), workspace)
	var paths []string
	if err := json.Unmarshal([]byte(raw), &paths); err != nil {
		return nil
	}
	return paths
}

func callProjectSystemPromptDups(storeHandle, workspace string) string {
	return F_Cathedral_Core_DupsBridge__project_system_prompt(
		flickBridgeFiber(),
		storeHandle,
		workspace,
	)
}

func callSessionSourceWorkspaceDups(storeHandle, sessionID string) string {
	return F_Cathedral_Core_DupsBridge__session_source_workspace(
		flickBridgeFiber(),
		storeHandle,
		sessionID,
	)
}

func callReadWindowTextDups(text string, offset, limit int) string {
	return F_Cathedral_Core_DupsBridge__read_window_text(
		flickBridgeFiber(),
		text,
		int32(offset),
		int32(limit),
	)
}

func callWorkspaceToolDupsIn(ws, sandboxDir, tool string, args map[string]string) (string, error) {
	encoded, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	res, err := parseDupsResult(F_Cathedral_Core_DupsBridge__workspace_tool_with_sandbox_json(
		flickBridgeFiber(),
		ws,
		sandboxDir,
		tool,
		string(encoded),
	))
	if err != nil {
		return "", err
	}
	if !res.OK {
		return "", errors.New(res.Error)
	}
	return res.Value, nil
}

func callWorkspaceToolDups(ws, tool string, args map[string]string) (string, error) {
	return callWorkspaceToolDupsIn(ws, "", tool, args)
}

type dupsEditOutcome struct {
	Updated string
	Snippet string
	Label   string
}

func callEditTextDups(original, oldText, newText string, replaceAll bool) (dupsEditOutcome, error) {
	raw := F_Cathedral_Core_DupsBridge__edit_text_json(
		flickBridgeFiber(),
		original,
		oldText,
		newText,
		replaceAll,
	)
	var parsed struct {
		dupsCallResult
		Label string `json:"label"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return dupsEditOutcome{}, err
	}
	if !parsed.OK {
		return dupsEditOutcome{}, errors.New(parsed.Error)
	}
	return dupsEditOutcome{Updated: parsed.Updated, Snippet: parsed.Value, Label: parsed.Label}, nil
}

func callEditArgsDups(original string, args map[string]string) (dupsEditOutcome, error) {
	encoded, err := json.Marshal(args)
	if err != nil {
		return dupsEditOutcome{}, err
	}
	raw := F_Cathedral_Core_DupsBridge__edit_args_json(
		flickBridgeFiber(),
		original,
		string(encoded),
	)
	var parsed struct {
		dupsCallResult
		Label string `json:"label"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return dupsEditOutcome{}, err
	}
	if !parsed.OK {
		return dupsEditOutcome{}, errors.New(parsed.Error)
	}
	return dupsEditOutcome{Updated: parsed.Updated, Snippet: parsed.Value, Label: parsed.Label}, nil
}

func callLoadSkillContentDups(home, workspace, name string) (string, error) {
	res, err := parseDupsResult(F_Cathedral_Core_DupsBridge__load_skill_content_json(
		flickBridgeFiber(),
		home,
		workspace,
		name,
	))
	if err != nil {
		return "", err
	}
	if !res.OK {
		return "", errors.New(res.Error)
	}
	return res.Value, nil
}

type dupsSessionPageMeta struct {
	Title     string `json:"title"`
	SessionID string `json:"session_id"`
	Workspace string `json:"workspace"`
	Summary   string `json:"summary"`
}

func callFormatSessionPageDups(
	title, sessionID, workspace, summary string,
	entries any,
	args map[string]string,
) string {
	metaJSON, _ := json.Marshal(dupsSessionPageMeta{
		Title:     title,
		SessionID: sessionID,
		Workspace: workspace,
		Summary:   summary,
	})
	entriesJSON, _ := json.Marshal(entries)
	argsJSON, _ := json.Marshal(args)
	return F_Cathedral_Core_DupsBridge__format_session_page_json(
		flickBridgeFiber(),
		string(metaJSON),
		string(entriesJSON),
		string(argsJSON),
	)
}

// flickHandleFor returns the registry handle of a live Go object, creating one
// lazily for objects constructed outside ffiOpenStore/ffiCreateDaemon (tests).
func flickHandleFor(value any) string {
	handle := ""
	handleRegistry.Range(func(key, raw any) bool {
		id, _ := key.(string)
		switch target := value.(type) {
		case *cathedralDaemon:
			if existing, ok := raw.(*cathedralDaemon); ok && existing == target {
				handle = id
				return false
			}
		case *sqliteStore:
			if existing, ok := raw.(*sqliteStore); ok && existing == target {
				handle = id
				return false
			}
		}
		return true
	})
	if handle != "" {
		return handle
	}
	return putHandle(value)
}

func flickDaemonHandle(d *cathedralDaemon) string {
	if d == nil {
		return ""
	}
	return flickHandleFor(d)
}

func flickStoreHandle(s *sqliteStore) string {
	if s == nil {
		return ""
	}
	return flickHandleFor(s)
}
