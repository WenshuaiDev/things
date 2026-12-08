package main

import (
	"bytes"
	"testing"

	"github.com/WenshuaiDev/things/internal/kernel/buildinfo"
)

func TestVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"version"}, &out, &errOut)
	info := buildinfo.Current()
	want := "platform " + info.Version + "\ncommit " + info.Commit + "\n"
	if code != 0 || out.String() != want || errOut.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), errOut.String())
	}
}

func TestInvalidCommand(t *testing.T) {
	for _, args := range [][]string{nil, {"other"}, {"version", "extra"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 2 || out.Len() != 0 || errOut.Len() == 0 {
			t.Errorf("args %q: exit %d, stdout %q, stderr %q", args, code, out.String(), errOut.String())
		}
	}
}
