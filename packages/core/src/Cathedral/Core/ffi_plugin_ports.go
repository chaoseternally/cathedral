package main

import (
	"strings"

	"flick.app/flickrt"
)

// ffiBroadcastContextCompacted emits the same WS event the built-in
// compaction path emits. The row and the branch check are Flick's
// (Storage.Messages.persist_plugin_compaction); the covered count is the
// prefix length it returned.
func ffiBroadcastContextCompacted(_ *flickrt.Fiber, daemonVal, sessionVal, countVal, autoVal, summaryVal, coveredVal flickrt.Value) flickrt.Value {
	takeDaemon(daemonVal).hub.broadcast(map[string]any{
		"type":               "context_compacted",
		"session_id":         flickrt.AsString(sessionVal),
		"compacted_count":    int(flickrt.AsInt(countVal)),
		"auto":               flickrt.AsBool(autoVal),
		"summary":            strings.TrimSpace(flickrt.AsString(summaryVal)),
		"covered_through_id": flickrt.AsString(coveredVal),
	})
	return flickrt.Unit
}
