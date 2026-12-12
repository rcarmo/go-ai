package durable

import (
	"fmt"
	"reflect"
	"testing"
)

func TestV1100ToolArgumentVersionGate(t *testing.T) {
	for _, tc := range []struct {
		revision  int
		phase     string
		qualified bool
	}{
		{2, "execute", false}, {3, "execute", true}, {3, "parked", false},
		{4, "execute", true}, {4, "parked", true}, {5, "execute", true},
		{5, "parked", true}, {5, "call", false}, {6, "execute", false},
	} {
		t.Run(fmt.Sprintf("v%d/%s", tc.revision, tc.phase), func(t *testing.T) {
			state := fmt.Sprintf(`"version":%d,"state":{"checkpoint":{"phase":%q,"arguments":{"x":"\ud800"}}}`, tc.revision, tc.phase)
			witnesses := map[reflect.Type]string{
				reflect.TypeFor[TaskRecord](): fmt.Sprintf(`{"kind":"pi.tool",%s}`, state),
				reflect.TypeFor[Task]():       fmt.Sprintf(`{"kind":"pi.tool","execution":{"tag":%q,"native":{%s}}}`, nativeTaskTag, state),
			}
			for typ, raw := range witnesses {
				field, qualified, err := canonicalToolArgumentsRaw([]byte(raw), 0, typ)
				if err != nil || qualified != tc.qualified || (qualified && string(field.raw) != `{"x":"\ud800"}`) {
					t.Fatalf("%s: arguments=%q qualified=%v err=%v", typ, field.raw, qualified, err)
				}
			}
		})
	}
}
