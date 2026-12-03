package quickjs

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"
)

func TestV170DeterministicHostTimezoneAndOrdinaryClock(t *testing.T) {
	old, hadOld := os.LookupEnv("TZ")
	if err := os.Setenv("TZ", "Asia/Kolkata"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if hadOld {
			_ = os.Setenv("TZ", old)
		} else {
			_ = os.Unsetenv("TZ")
		}
	})
	engine, err := NewEngine(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close(context.Background())
	const ordinary = `return [new Date(0).getHours(),new Date(0).getTimezoneOffset(),typeof WeakRef,typeof FinalizationRegistry]`
	got := engine.Execute(context.Background(), ordinary, Options{})
	if got.Error != nil || string(got.Value) != `[5,-330,"function","function"]` {
		t.Fatalf("ordinary host environment=%s error=%+v", got.Value, got.Error)
	}
	deterministic := engine.Execute(context.Background(), ordinary, Options{Deterministic: true, StartedAt: 1768471200000, Seed: 1})
	if deterministic.Error != nil || string(deterministic.Value) != `[0,0,"undefined","undefined"]` {
		t.Fatalf("deterministic host environment=%s error=%+v", deterministic.Value, deterministic.Error)
	}

	before := time.Now().UnixMilli()
	first := engine.Execute(context.Background(), `return [Date.now(),Math.random()]`, Options{})
	second := engine.Execute(context.Background(), `return [Date.now(),Math.random()]`, Options{})
	if first.Error != nil || second.Error != nil || string(first.Value) == string(second.Value) {
		t.Fatalf("ordinary clock/random first=%s second=%s errors=%v/%v", first.Value, second.Value, first.Error, second.Error)
	}
	var values [2]float64
	if err := json.Unmarshal(first.Value, &values); err != nil {
		t.Fatal(err)
	}
	if values[0] < float64(before) || values[0] > float64(time.Now().UnixMilli()) {
		t.Fatalf("ordinary clock outside host interval: %v", values)
	}
}
