package jsonvalue

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestASnapshotIsNotChangedByLaterWrites(t *testing.T) {
	message := map[string]any{"role": "user"}
	copied := Snapshot(message)
	message["role"] = "changed"
	if got := Plain(copied); !reflect.DeepEqual(got, map[string]any{"role": "user"}) {
		t.Errorf("snapshot = %v", got)
	}
}

type panics struct{}

func (panics) MarshalJSON() ([]byte, error) { panic("broken") }

func TestAValueThatCannotBeSerializedNeverBreaksTheCaller(t *testing.T) {
	for _, v := range []any{make(chan int), func() {}, panics{}} {
		if got, ok := Plain(Snapshot(v)).(string); !ok || !strings.Contains(got, "not serializable") {
			t.Errorf("%T became %q", v, got)
		}
	}
}

func TestDeepNestingIsCutOff(t *testing.T) {
	// MongoDB refuses a document with more than 100 levels, and with it the span.
	v := Plain(json.RawMessage(strings.Repeat("[", 200) + strings.Repeat("]", 200)))
	levels := 0
	for {
		list, ok := v.([]any)
		if !ok {
			break
		}
		v = list[0]
		levels++
	}
	if v != "<max depth>" || levels > 30 {
		t.Errorf("%d levels are kept, and end in %v", levels, v)
	}
}
