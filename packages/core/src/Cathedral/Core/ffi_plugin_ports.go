package main

import (
	"strings"
	"time"

	"flick.app/flickrt"
)

// ffiPersistPluginCompaction persists a summary produced by an overriding
// compactor plugin and emits the same WS event as the built-in path. Branch
// membership is re-checked here so a plugin cannot cover an unrelated id.
func ffiPersistPluginCompaction(_ *flickrt.Fiber, daemonVal, sessionVal, coveredVal, summaryVal, autoVal flickrt.Value) flickrt.Value {
	d := takeDaemon(daemonVal)
	sessionID := strings.TrimSpace(flickrt.AsString(sessionVal))
	covered := strings.TrimSpace(flickrt.AsString(coveredVal))
	summary := flickrt.AsString(summaryVal)
	auto := flickrt.AsBool(autoVal)
	if covered == "" {
		return flickrt.Err("covered_until_id is required")
	}
	if strings.TrimSpace(summary) == "" {
		return flickrt.Err("summary is required")
	}
	sess, err := d.store.getSession(sessionID)
	if err != nil {
		return flickrt.Err(err.Error())
	}
	if sess == nil {
		return flickrt.Err("session not found")
	}
	chain := d.activeBranchMessages(sessionID, sess.ActiveHeadID)
	index := -1
	for i, message := range chain {
		if message.ID == covered {
			index = i
			break
		}
	}
	if index < 0 {
		return flickrt.Err("covered_until_id is not on the active branch")
	}
	rec := compactionRecord{
		ID:               newID("cmp"),
		SessionID:        sessionID,
		CoveredThroughID: covered,
		Summary:          summary,
		CreatedAt:        time.Now().UTC().Format(time.RFC3339),
	}
	if err := d.store.insertCompaction(rec); err != nil {
		return flickrt.Err(err.Error())
	}
	_ = d.store.clearSessionUsage(sessionID)
	d.hub.broadcast(map[string]any{
		"type":               "context_compacted",
		"session_id":         sessionID,
		"compacted_count":    index + 1,
		"auto":               auto,
		"summary":            strings.TrimSpace(summary),
		"covered_through_id": covered,
	})
	return flickrt.Ok(flickrt.Unit)
}
