package github_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/getoutreach/gobox/pkg/cli/github"
	"github.com/getoutreach/gobox/pkg/exec"
	"github.com/getoutreach/gobox/pkg/exec/execstub"
	"gotest.tools/v3/assert"
)

func setupEnv(t *testing.T) string {
	t.Helper()
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("OUTREACH_GITHUB_TOKEN", "")
	return tempDir
}

func Test_GetToken_outreachDirToken(t *testing.T) {
	home := setupEnv(t)

	dummyValue := "i wanna be the very best"

	oToken := filepath.Join(home, ".outreach", "github.token")
	assert.NilError(t, os.MkdirAll(filepath.Dir(oToken), 0o755),
		"expected mkdir setup to succeed")
	assert.NilError(t, os.WriteFile(oToken, []byte(dummyValue), 0o755),
		"expected writing token setup to succeed")

	token, err := github.GetToken()
	assert.NilError(t, err, "expected GetToken() to succeed")
	assert.Equal(t, string(token), dummyValue, "expected set token to be returned by GetToken()")
}

func Test_GetToken_ghCLIToken(t *testing.T) {
	home := setupEnv(t)

	t.Setenv("GOBOX_SKIP_VALIDATE_AUTH", "true")

	dummyValue := "like no one ever was"
	fakeYAML := "github.com:\n  user: jaredallard\n  oauth_token: " + dummyValue

	oToken := filepath.Join(home, ".config", "gh", "hosts.yml")
	assert.NilError(t, os.MkdirAll(filepath.Dir(oToken), 0o755),
		"expected mkdir setup to succeed")
	assert.NilError(t, os.WriteFile(oToken, []byte(fakeYAML), 0o755),
		"expected writing token setup to succeed")

	token, err := github.GetToken()
	assert.NilError(t, err, "expected GetToken() to succeed")
	assert.Equal(t, string(token), dummyValue, "expected set token to be returned by GetToken()")
}

func Test_GetToken_envToken(t *testing.T) {
	setupEnv(t)

	dummyValue := "to catch them is my real test"

	t.Setenv("GITHUB_TOKEN", dummyValue)

	token, err := github.GetToken()

	assert.NilError(t, err, "expected GetToken() to succeed")
	assert.Equal(t, string(token), dummyValue, "expected set token to be returned by GetToken()")
}

// notFound is the error of LookPath for a missing executable.
func notFound(name string) error {
	return &exec.Error{Name: name, Err: exec.ErrNotFound}
}

// writeHostsYAML writes the gh configuration of a login, in home.
func writeHostsYAML(t *testing.T, home, token string) {
	t.Helper()

	path := filepath.Join(home, ".config", "gh", "hosts.yml")
	assert.NilError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	assert.NilError(t, os.WriteFile(path, []byte("github.com:\n  oauth_token: "+token+"\n"), 0o600))
}

func Test_TokenSource_noCommandForEnvToken(t *testing.T) {
	setupEnv(t)
	t.Setenv("GITHUB_TOKEN", "from the environment")

	// No command and no lookup is registered, so each one fails the test.
	token, err := github.NewTokenSource(github.WithExec(execstub.NewStubs(t))).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "from the environment")
}

func Test_TokenSource_ghFromMise(t *testing.T) {
	setupEnv(t)

	stubs := execstub.NewStubs(t, execstub.InOrder())
	stubs.RegisterLookPath("mise", "/bin/mise")
	stubs.Register(execstub.Exact("/bin/mise", "which", "gh"), execstub.Result{Stdout: "/mise/gh\n"})
	stubs.Register(execstub.Exact("/mise/gh", "auth", "token"), execstub.Result{Stdout: "ghp_from_gh\n"})

	token, err := github.NewTokenSource(github.WithExec(stubs)).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "ghp_from_gh")
}

func Test_TokenSource_ghFromPath(t *testing.T) {
	setupEnv(t)

	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPathError("mise", notFound("mise"))
	stubs.RegisterLookPath("gh", "/usr/bin/gh")
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "token"), execstub.Result{Stdout: "ghp_from_path\n"})

	token, err := github.NewTokenSource(github.WithExec(stubs)).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "ghp_from_path")
}

func Test_TokenSource_miseWithoutGh(t *testing.T) {
	setupEnv(t)

	// A mise that prints no path falls back to the PATH.
	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPath("mise", "/bin/mise")
	stubs.RegisterLookPath("gh", "/usr/bin/gh")
	stubs.Register(execstub.Exact("/bin/mise", "which", "gh"), execstub.Result{})
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "token"), execstub.Result{Stdout: "ghp_from_path\n"})

	token, err := github.NewTokenSource(github.WithExec(stubs)).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "ghp_from_path")
}

func Test_TokenSource_miseFails(t *testing.T) {
	setupEnv(t)

	// A failed 'mise which gh' does not fall back to the PATH.
	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPath("mise", "/bin/mise")
	stubs.RegisterAnyTimes(execstub.Exact("/bin/mise", "which", "gh"), execstub.Result{ExitCode: 1, Stderr: "no gh"})

	_, err := github.NewTokenSource(github.WithExec(stubs)).Token(t.Context())
	assert.ErrorContains(t, err, "failed to find 'gh' CLI via 'mise which gh'")
}

func Test_TokenSource_noGh(t *testing.T) {
	setupEnv(t)

	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPathError("mise", notFound("mise"))
	stubs.RegisterLookPathError("gh", notFound("gh"))

	_, err := github.NewTokenSource(github.WithExec(stubs)).Token(t.Context())
	assert.ErrorContains(t, err, "failed to find github token")
	assert.ErrorContains(t, err, "failed to find 'gh' CLI")
}

func Test_TokenSource_ghLogin(t *testing.T) {
	home := setupEnv(t)
	t.Setenv("GOBOX_SKIP_VALIDATE_AUTH", "")

	stubs := execstub.NewStubs(t, execstub.InOrder())
	stubs.RegisterLookPathError("mise", notFound("mise"))
	stubs.RegisterLookPath("gh", "/usr/bin/gh")
	// 'gh auth token' fails, so the legacy accessor checks the login, logs
	// in, and reads the token that gh wrote to its configuration.
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "token"), execstub.Result{ExitCode: 1})
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "status"), execstub.Result{ExitCode: 1})
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "login"), execstub.Result{
		Func: func(context.Context, *exec.Cmd, io.Reader, io.Writer, io.Writer) error {
			writeHostsYAML(t, home, "ghp_from_login")
			return nil
		},
	})

	token, err := github.NewTokenSource(github.WithExec(stubs)).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "ghp_from_login")
}

func Test_TokenSource_skipValidateAuth(t *testing.T) {
	home := setupEnv(t)
	t.Setenv("GOBOX_SKIP_VALIDATE_AUTH", "true")
	writeHostsYAML(t, home, "ghp_from_config")

	// With the validation skipped, neither 'gh auth status' nor
	// 'gh auth login' runs: each would fail the test.
	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPathError("mise", notFound("mise"))
	stubs.RegisterLookPath("gh", "/usr/bin/gh")
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "token"), execstub.Result{ExitCode: 1})

	token, err := github.NewTokenSource(github.WithExec(stubs)).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "ghp_from_config")
}

func Test_TokenSource_cancelledContext(t *testing.T) {
	setupEnv(t)

	// The commands get the context of the caller, so a cancelled context
	// stops them.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPath("mise", "/bin/mise")
	stubs.RegisterAnyTimes(execstub.Exact("/bin/mise", "which", "gh"), execstub.Result{Stdout: "/mise/gh\n"})

	_, err := github.NewTokenSource(github.WithExec(stubs)).Token(ctx)
	assert.ErrorContains(t, err, "context canceled")
}

func Test_TokenSource_remembersGhPath(t *testing.T) {
	setupEnv(t)

	// The first call finds gh with 'mise which gh'. The stub for that
	// command answers one command, so a second run fails the test.
	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPath("mise", "/bin/mise")
	stubs.Register(execstub.Exact("/bin/mise", "which", "gh"), execstub.Result{Stdout: "/mise/gh\n"})
	stubs.Register(execstub.Exact("/mise/gh", "auth", "token"), execstub.Result{Stdout: "ghp_first\n"})
	stubs.Register(execstub.Exact("/mise/gh", "auth", "token"), execstub.Result{Stdout: "ghp_second\n"})

	ts := github.NewTokenSource(github.WithExec(stubs))
	for _, want := range []string{"ghp_first", "ghp_second"} {
		token, err := ts.Token(t.Context())
		assert.NilError(t, err)
		assert.Equal(t, string(token), want)
	}
}

func Test_TokenSource_withInteractiveFalse(t *testing.T) {
	home := setupEnv(t)
	// The default would be interactive.
	t.Setenv("GOBOX_SKIP_VALIDATE_AUTH", "")
	writeHostsYAML(t, home, "ghp_from_config")

	// Neither 'gh auth status' nor 'gh auth login' runs: each would fail the test.
	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPathError("mise", notFound("mise"))
	stubs.RegisterLookPath("gh", "/usr/bin/gh")
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "token"), execstub.Result{ExitCode: 1})

	token, err := github.NewTokenSource(github.WithExec(stubs), github.WithInteractive(false)).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "ghp_from_config")
}

func Test_TokenSource_withInteractiveTrue(t *testing.T) {
	home := setupEnv(t)
	// The option wins over the variable.
	t.Setenv("GOBOX_SKIP_VALIDATE_AUTH", "true")
	writeHostsYAML(t, home, "ghp_from_config")

	stubs := execstub.NewStubs(t)
	stubs.RegisterLookPathError("mise", notFound("mise"))
	stubs.RegisterLookPath("gh", "/usr/bin/gh")
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "token"), execstub.Result{ExitCode: 1})
	stubs.Register(execstub.Exact("/usr/bin/gh", "auth", "status"), execstub.Result{})

	token, err := github.NewTokenSource(github.WithExec(stubs), github.WithInteractive(true)).Token(t.Context())
	assert.NilError(t, err)
	assert.Equal(t, string(token), "ghp_from_config")
}
