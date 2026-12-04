package command

import "testing"

func TestParseGoDirective(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    version
		wantErr bool
	}{
		{name: "standard", input: "module things\n\ngo 1.27.0\n", want: version{1, 27, 0}},
		{name: "two part", input: "go 1.26\n", want: version{1, 26, 0}},
		{name: "missing", input: "module things\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseGoDirective(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

func TestParseGoVersionOutput(t *testing.T) {
	got, err := parseGoVersionOutput("go version go1.27.4 darwin/arm64")
	if err != nil || got != (version{1, 27, 4}) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := parseGoVersionOutput("bad"); err == nil {
		t.Fatal("expected error")
	}
}

func TestNodeSatisfies(t *testing.T) {
	tests := []struct {
		current     string
		requirement string
		want        bool
		wantErr     bool
	}{
		{current: "v22.12.0", requirement: ">=20.19.0", want: true},
		{current: "v20.19.0", requirement: ">=20.19.0", want: true},
		{current: "v20.18.9", requirement: ">=20.19.0", want: false},
		{current: "v20.5.0", requirement: "20 || >=22.12.0", want: true},
		{current: "v21.0.0", requirement: "20 || >=22.12.0", want: false},
		{current: "v22.12.1", requirement: "20 || >=22.12.0", want: true},
		{current: "v22.12.0", requirement: " nonsense ", wantErr: true},
	}
	for _, tt := range tests {
		got, err := nodeSatisfies(tt.current, tt.requirement)
		if tt.wantErr {
			if err == nil {
				t.Errorf("%q in %q: expected error", tt.current, tt.requirement)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("%q in %q: got %v, %v; want %v", tt.current, tt.requirement, got, err, tt.want)
		}
	}
}
