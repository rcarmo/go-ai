package durable

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTaskStateMarshalRejectsAggregateOversizedRecord(t *testing.T) {
	piece := strings.Repeat("x", 360<<10)
	state := TaskState{
		Status:     "sleeping",
		Checkpoint: JSON{"checkpoint": piece},
		Signals:    []SignalKey{{Signal: piece, Key: piece}},
	}
	_, err := json.Marshal(state)
	if err == nil || !strings.Contains(err.Error(), "encoded JSON byte limit") {
		t.Fatalf("aggregate-oversized task state: %v", err)
	}
}
