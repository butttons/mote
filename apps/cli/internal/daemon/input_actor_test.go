package daemon

import (
	"reflect"
	"testing"
)

func TestInputActorArgs(t *testing.T) {
	if got := inputActorArgs(map[string]any{"type": "tap"}); !reflect.DeepEqual(got, []string{"agent"}) {
		t.Fatalf("default = %v", got)
	}
	got := inputActorArgs(map[string]any{"actor": "human", "clientLabel": " iOS · Safari ", "clientId": "abc"})
	if !reflect.DeepEqual(got, []string{"human", "iOS · Safari", "abc"}) {
		t.Fatalf("human = %v", got)
	}
	if got := inputActorArgs(map[string]any{"actor": "system"}); !reflect.DeepEqual(got, []string{"agent"}) {
		t.Fatalf("only human may be self-declared, got %v", got)
	}
}
