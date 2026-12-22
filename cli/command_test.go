package cli

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestPromptWithError(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    bool
		wantErr bool
	}{
		{name: "eof on closed stdin is an error, not a no", input: "", want: false, wantErr: true},
		{name: "bare enter selects the default no", input: "\n", want: false},
		{name: "explicit no", input: "n\n", want: false},
		{name: "explicit yes", input: "y\n", want: true},
		{name: "explicit capital yes", input: "Y\n", want: true},
		{name: "yes without trailing newline", input: "y", want: true},
		{name: "no without trailing newline", input: "n", want: false},
	}

	orig := stdin
	defer func() { stdin = orig }()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stdin = strings.NewReader(tt.input)
			got, err := PromptWithError("continue")
			if tt.wantErr && !errors.Is(err, io.EOF) {
				t.Fatalf("expected EOF error, got %v", err)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
			if got != tt.want {
				t.Fatalf("expected %v, got %v", tt.want, got)
			}
		})
	}
}

func TestPromptTreatsEOFAsNo(t *testing.T) {
	orig := stdin
	defer func() { stdin = orig }()

	stdin = strings.NewReader("")
	if Prompt("delete everything") {
		t.Fatal("expected EOF to be treated as no")
	}
}
