package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/zadarma/zadarma-cli/internal/client"
)

func TestResolveSIPCredentialsAreSeparateAndFlagOverridesEnv(t *testing.T) {
	t.Setenv("ZADARMA_SIP_USER", "env-user")
	t.Setenv("ZADARMA_SIP_PASSWORD", "env-password")
	user, password := resolveSIPCredentials("flag-user", "")
	if user != "flag-user" || password != "env-password" {
		t.Fatalf("resolved SIP credentials = %q, %q", user, password)
	}
}

func TestSkillExportMatchesCanonicalDocument(t *testing.T) {
	want, err := os.ReadFile("../../SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := newSkillCmd()
	cmd.SetArgs([]string{})
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) || !strings.HasPrefix(out.String(), "---\nname: zadarma-cli\ndescription: ") {
		t.Fatal("skill export differs from standalone SKILL.md")
	}
}

func TestDoctor(t *testing.T) {
	oldOutput := outputFormat
	outputFormat = "json"
	t.Cleanup(func() { outputFormat = oldOutput })
	for _, tc := range []struct {
		name, key, secret, status string
		args                      []string
		probeErr                  error
		calls, code               int
	}{
		{name: "missing credentials", status: "failed", args: []string{"--online"}, code: 1},
		{name: "configured", key: "test-key", secret: "test-secret", status: "skipped"},
		{name: "dry run", status: "skipped", args: []string{"--online", "--dry-run"}},
		{name: "online", key: "test-key", secret: "test-secret", status: "passed", args: []string{"--online"}, calls: 1},
		{name: "redacted provider failure", key: "test-key", secret: "test-secret", status: "failed", args: []string{"--online"}, calls: 1, code: 3, probeErr: client.WrapError(client.ErrorProvider, errors.New("test-secret in provider response"))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ZADARMA_API_KEY", tc.key)
			t.Setenv("ZADARMA_API_SECRET", tc.secret)
			var out, stderr bytes.Buffer
			calls := 0
			cmd := newDoctorCmd(func(ctx context.Context, key, secret string) error {
				calls++
				if _, ok := ctx.Deadline(); !ok || key != tc.key || secret != tc.secret {
					t.Fatal("probe did not get bounded context and credentials")
				}
				return tc.probeErr
			})
			cmd.Flags().Bool("dry-run", false, "")
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetArgs(append([]string{}, tc.args...))
			cmd.SetOut(&out)
			code := 0
			if err := cmd.Execute(); err != nil {
				code = writeCLIError(&stderr, outputFormat, err)
			}
			if calls != tc.calls || code != tc.code || !strings.Contains(out.String(), `"status":"`+tc.status+`"`) {
				t.Fatalf("calls=%d exit=%d stdout=%s stderr=%s", calls, code, &out, &stderr)
			}
			for _, secret := range []string{"test-key", "test-secret", "provider response"} {
				if strings.Contains(out.String()+stderr.String(), secret) {
					t.Fatal("diagnostics leak private input or provider output")
				}
			}
		})
	}
}
