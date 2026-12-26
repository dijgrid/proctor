package checks

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	got, err := Parse("\ufeff# comment\r\n\r\nlint: go vet ./...\r\n  test :  echo a:b # kept \n")
	want := []Check{{"lint", "go vet ./..."}, {"test", "echo a:b # kept"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
}

func TestParseErrors(t *testing.T) {
	for text, want := range map[string]string{
		"npm test":             "line 1: expected",
		"\ntest:":              "line 2: expected",
		"my test: x":           `check name "my test"`,
		"a: x\nb: y\na: z":     `"a" is already defined on line 1`,
		"../up: x":             "check name",
		"# only a comment\n\n": "has no checks",
	} {
		if _, err := Parse(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v; want an error with %q", text, err, want)
		}
	}
	if _, err := Parse(Starter); !errors.Is(err, ErrNone) {
		t.Errorf("the starter file should have no checks, got %v", err)
	}
}
