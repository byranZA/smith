package cli

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/byranZA/smith/internal/agent"
)

// signInWarnings returns the lines of stderr that speak of a sign-in.
func signInWarnings(stderr string) []string {
	var lines []string
	for line := range strings.Lines(stderr) {
		if strings.HasPrefix(line, "smith: warning:") && strings.Contains(line, "sign-in") {
			lines = append(lines, strings.TrimSuffix(line, "\n"))
		}
	}
	return lines
}

func TestLoopRunWarnsOfAClaudeLoginEndingSoon(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		stdout string
		code   int
		want   []string
	}{
		"3 days":     {stdout: `{"authMethod":"claude.ai","loginExpiresAt":"2026-12-09T12:00:00Z"}`, want: []string{"smith: warning: claude's sign-in ends soon (9 Dec); renew it with `smith machine auth <box> claude`"}},
		"9 days":     {stdout: `{"authMethod":"claude.ai","loginExpiresAt":"2026-12-15T12:00:00Z"}`, want: []string{"smith: warning: claude's sign-in ends soon (15 Dec); renew it with `smith machine auth <box> claude`"}},
		"10 days":    {stdout: `{"authMethod":"claude.ai","loginExpiresAt":"2026-12-16T12:00:00Z"}`},
		"30 days":    {stdout: `{"authMethod":"claude.ai","loginExpiresAt":"2027-01-05T12:00:00Z"}`},
		"oauth env":  {stdout: `{"authMethod":"oauth_token"}`},
		"api key":    {stdout: `{"authMethod":"api_key"}`},
		"unreadable": {stdout: `garbage`, code: 7},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gh := &fakeTracker{issues: map[string]string{"42": specJSON(43), "43": taskJSON(43, "OPEN", "ready-for-agent")}}
			claude := &fakeAgent{gh: gh}
			var asked []string
			w := loopWiring{gh: gh, launcher: claude, lookPath: onPath, now: func() time.Time { return now },
				signIn: func(_ context.Context, cmd agent.Command) (string, int) {
					asked = append(asked, cmd.Name)
					return tc.stdout, tc.code
				}}

			_, stderr, code := runLoopRun(t, w, "42", "--agent", "claude")

			got := signInWarnings(stderr)
			if code != 0 || !slices.Equal(claude.handed, []string{"43"}) || !slices.Equal(got, tc.want) {
				t.Errorf("exit %d, handed %v, warnings %q; want 0, #43 handed, warnings %q", code, claude.handed, got, tc.want)
			}
			if !slices.Equal(asked, []string{"claude"}) {
				t.Errorf("asked %v; want claude's status alone", asked)
			}
		})
	}
}
