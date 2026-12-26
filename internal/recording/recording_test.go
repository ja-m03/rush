package recording

import (
	"strings"
	"testing"
)

func TestPrivateThingsAreFound(t *testing.T) {
	t.Parallel()
	fill := strings.Repeat(`{"clock":"client","text":"Mara asks: C-07?\n"},`, 200)
	for _, bad := range []string{`C:\\Projects\\x`, `d:\Users\somebody`, "/home/somebody/rush", "/Users/somebody", "Postgres://rush@127.0.0.1/rush", "postgresql://x", "redis://127.0.0.1", `"sessionToken":"x"`, "PASSWORD=x", "Bearer abc", "somebody@example.com"} {
		if private([]byte(fill+bad+fill)) == nil {
			t.Errorf("%s was not noticed", bad)
		}
	}
	for _, fine := range []string{"", "@", "a:", `:\`, "2 @ once", `https://rush.example/contracts`, "sha256:abc"} {
		if found := private([]byte(fill + fine + fill)); found != nil {
			t.Errorf("%q was taken for %q", fine, found)
		}
	}
}
