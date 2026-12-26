package ui

import (
	"reflect"
	"testing"
	"time"
)

func TestTail(t *testing.T) {
	lines, hidden := Tail("one\ntwo\r\n10%\r50%\rdone\n\x1b[31mred\x1b[0m\n\n", 3)
	if want := []string{"two", "done", "red"}; !reflect.DeepEqual(lines, want) || hidden != 1 {
		t.Errorf("got %q and %d hidden", lines, hidden)
	}
	if lines, _ := Tail(" \n", 3); lines != nil {
		t.Errorf("blank output gave %q", lines)
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0:                        "0.0s",
		1240 * time.Millisecond:  "1.2s",
		9990 * time.Millisecond:  "10s",
		59900 * time.Millisecond: "1m00s",
		125 * time.Second:        "2m05s",
	} {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%v) = %q; want %q", d, got, want)
		}
	}
}
