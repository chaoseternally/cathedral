package main

import (
	"strings"

	"flick.app/flickrt"
)

// ffiBroadcastContextCompacted emits the same WS event the built-in
// compaction path emits. The row and the branch check are Flick's
// (Storage.Messages.persist_plugin_compaction); the covered count is the
// prefix length it returned.
func ffiBroadcastContextCompacted(_ *flickrt.Fiber, daemonVal, dataVal flickrt.Value) flickrt.Value {
	rec := flickrt.AsRecord(dataVal)
	sessionVal := rec.Get("session_id")
	countVal := rec.Get("compacted_count")
	autoVal := rec.Get("auto")
	summaryVal := rec.Get("summary")
	coveredVal := rec.Get("covered_through_id")
	takeDaemon(daemonVal).broadcastCompacted(flickrt.AsString(sessionVal), int(flickrt.AsInt(countVal)), flickrt.AsBool(autoVal), strings.TrimSpace(flickrt.AsString(summaryVal)), flickrt.AsString(coveredVal))
	return flickrt.Unit
}
