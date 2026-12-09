package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		args           []string
		wantErr        bool
		wantStdout     string
		wantStderrPart string
	}{
		{
			name:       "version flag prints version to stdout",
			args:       []string{"-version"},
			wantStdout: "(devel)\n",
		},
		{
			name:           "default invocation logs to stderr",
			args:           nil,
			wantStderrPart: "sublinear initialized",
		},
		{
			name:    "unknown flag returns error",
			args:    []string{"-unknown-flag"},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer
			err := run(t.Context(), tc.args, &stdout, &stderr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("run(%v) error = %v, wantErr = %v", tc.args, err, tc.wantErr)
			}
			if tc.wantStdout != "" && stdout.String() != tc.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tc.wantStdout)
			}
			if tc.wantStderrPart != "" && !strings.Contains(stderr.String(), tc.wantStderrPart) {
				t.Errorf("stderr = %q, want substring %q", stderr.String(), tc.wantStderrPart)
			}
		})
	}
}
