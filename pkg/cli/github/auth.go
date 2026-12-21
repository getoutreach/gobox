// Copyright 2022 Outreach Corporation. All Rights Reserved.

// Description: Implements consistent ways to get Auth across
// platforms.

package github

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/getoutreach/gobox/pkg/cfg"
	"github.com/getoutreach/gobox/pkg/exec"
	"github.com/pkg/errors"
	"go.yaml.in/yaml/v3"
)

// githubKey is the standard host used for github.com
// in the gh config.
const githubKey = "github.com"

// skipValidateAuthEnv is the variable that stops a TokenSource without
// WithInteractive from running 'gh auth status' and 'gh auth login'.
const skipValidateAuthEnv = "GOBOX_SKIP_VALIDATE_AUTH"

// authAccessor is a function that returns a github token if
// available via this method.
type authAccessor func(ctx context.Context) (cfg.SecretData, error)

// GetToken returns a github access token from the machine. It is
// NewTokenSource().Token with a background context.
func GetToken() (cfg.SecretData, error) {
	return NewTokenSource().Token(context.Background())
}

// TokenSource finds a github access token on the machine. A TokenSource
// is safe for use by many goroutines, and keeps the path to gh after it
// finds it.
type TokenSource struct {
	// ex finds and runs the mise and gh commands.
	ex exec.Exec

	// interactive is the value of WithInteractive, or nil if it was not
	// set.
	interactive *bool

	// mu guards ghPath.
	mu sync.Mutex

	// ghPath is the path to gh, once it is found.
	ghPath string
}

// TokenSourceOption is a functional option for configuring a
// [TokenSource].
type TokenSourceOption func(*TokenSource)

// WithExec sets the [exec.Exec] that finds and runs the mise and gh
// commands. The default is [exec.NewRealExec]. Tests pass a fake from
// package github.com/getoutreach/gobox/pkg/exec/execstub.
func WithExec(ex exec.Exec) TokenSourceOption {
	return func(ts *TokenSource) {
		ts.ex = ex
	}
}

// WithInteractive sets whether gh may check its login and ask the user to
// log in, with 'gh auth status' and 'gh auth login', when it gives no
// token. A program that must not wait for input, such as a CI job, passes
// false. If the option is not set, the value is true unless the variable
// GOBOX_SKIP_VALIDATE_AUTH is "true", which Token reads each time that it
// runs.
func WithInteractive(interactive bool) TokenSourceOption {
	return func(ts *TokenSource) {
		ts.interactive = &interactive
	}
}

// NewTokenSource returns a [TokenSource] for the machine.
func NewTokenSource(opts ...TokenSourceOption) *TokenSource {
	ts := &TokenSource{ex: exec.NewRealExec()}
	for _, opt := range opts {
		opt(ts)
	}
	return ts
}

// Token returns a github access token from the machine: from the
// environment, from ~/.outreach/github.token, or from the gh CLI. The
// commands that it runs stop when ctx is done.
func (ts *TokenSource) Token(ctx context.Context) (cfg.SecretData, error) {
	accessors := []authAccessor{
		envToken,
		outreachDirToken,
		ts.ghAuthToken,

		// Deprecated: Use ghAuthToken in the future. Leaving to ensure that
		// potentially non standard formats of the gh config are still supported.
		ts.ghLegacyToken,
	}

	errs := make([]error, 0)
	for _, accessor := range accessors {
		token, err := accessor(ctx)
		if err == nil {
			return token, nil
		}

		errs = append(errs, err)
	}

	return "", fmt.Errorf("%w: %v", errTokenNotFound, errs)
}

// isInteractive returns the value of WithInteractive, or else the value
// that the environment gives.
func (ts *TokenSource) isInteractive() bool {
	if ts.interactive != nil {
		return *ts.interactive
	}
	return os.Getenv(skipValidateAuthEnv) != "true"
}

// outreachDirToken reads a token from the legacy ~/.outreach/github.token
// path.
func outreachDirToken(_ context.Context) (cfg.SecretData, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "failed to get user home directory")
	}

	contents, err := os.ReadFile(filepath.Join(homeDir, ".outreach", "github.token"))
	if err != nil {
		return "", errors.Wrap(err, "failed to read token from ~/.outreach/github.token")
	}

	return cfg.SecretData(strings.TrimSpace(string(contents))), nil
}

// envToken reads a Github token from GITHUB_TOKEN or
// OUTREACH_GITHUB_TOKEN.
func envToken(_ context.Context) (cfg.SecretData, error) {
	envVars := []string{"GITHUB_TOKEN", "OUTREACH_GITHUB_TOKEN"}
	for _, envVar := range envVars {
		if v := os.Getenv(envVar); v != "" {
			return cfg.SecretData(v), nil
		}
	}

	return "", fmt.Errorf("%w: %v", errEnvTokenNotRead, envVars)
}

// ghAuthToken is a helper function to get the token from the gh CLI
// using the 'gh auth token' command.
func (ts *TokenSource) ghAuthToken(ctx context.Context) (cfg.SecretData, error) {
	cmd, err := ts.ghCmd(ctx, "auth", "token")
	if err != nil {
		return "", err
	}
	b, err := cmd.CombinedOutput()
	if err != nil {
		return "", errors.Wrapf(err, "failed to get token via gh CLI (try 'gh auth login?'): %s", string(b))
	}

	// Return the token, removing whitespace
	return cfg.SecretData(strings.TrimSpace(string(b))), nil
}

// ghLegacyToken gets a token from gh, or informs the user how to setup
// a github token via gh, or install gh if not found.
func (ts *TokenSource) ghLegacyToken(ctx context.Context) (cfg.SecretData, error) {
	// Skipped by programs that must not wait for input, and by tests that
	// fake the value
	if ts.isInteractive() {
		cmd, err := ts.ghCmd(ctx, "auth", "status")
		if err != nil {
			return "", err
		}
		if _, err := cmd.CombinedOutput(); err != nil {
			cmd, err := ts.ghCmd(ctx, "auth", "login")
			if err != nil {
				return "", err
			}
			cmd.Stderr = os.Stderr
			cmd.Stdout = os.Stdout
			cmd.Stdin = os.Stdin
			if err := cmd.Run(); err != nil {
				return "", errors.Wrap(err, "failed to login via gh CLI")
			}
		}
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Wrap(err, "failed to get user home directory")
	}

	ghAuthPath := filepath.Join(homeDir, ".config", "gh", "hosts.yml")
	f, err := os.Open(ghAuthPath)
	if err != nil {
		return "", errors.Wrap(err, "failed to read gh auth configuration, try running 'gh auth login'")
	}
	defer f.Close()

	var conf map[string]any
	err = yaml.NewDecoder(f).Decode(&conf)
	if err != nil {
		return "", errors.Wrap(err, "failed to parse gh auth configuration")
	}

	if _, ok := conf[githubKey]; !ok {
		return "", fmt.Errorf("%w '%s' in gh auth config, try running 'gh auth login'", errHostNotFound, githubKey)
	}

	realConf, ok := conf[githubKey].(map[string]any)
	if !ok {
		return "", fmt.Errorf("%w for %s host, got %v", errExpectedMap, githubKey, reflect.ValueOf(conf[githubKey]).String())
	}

	tokenInf, ok := realConf["oauth_token"]
	if !ok {
		return "", errors.New("failed to find oauth_token in gh auth config, try running 'gh auth login'")
	}

	token, ok := tokenInf.(string)
	if !ok {
		return "", fmt.Errorf("%w, got %s", errExpectedString, reflect.ValueOf(token).String())
	}

	return cfg.SecretData(token), nil
}

// ghCmd is a helper function to create a `exec.Cmd` for the `gh` CLI.
// If `mise` exists, it will grab the `gh` path from `mise which`.
func (ts *TokenSource) ghCmd(ctx context.Context, args ...string) (*exec.Cmd, error) {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.ghPath == "" {
		path, err := ts.findGh(ctx)
		if err != nil {
			return nil, err
		}
		ts.ghPath = path
	}
	return ts.ex.CommandContext(ctx, ts.ghPath, args...), nil
}

// findGh returns the path to gh: the one from `mise which gh` if mise
// exists, or else the one on the PATH.
func (ts *TokenSource) findGh(ctx context.Context) (string, error) {
	if misePath, err := ts.ex.LookPath("mise"); err == nil && misePath != "" {
		out, err := ts.ex.CommandContext(ctx, misePath, "which", "gh").CombinedOutput()
		if err != nil {
			return "", errors.Wrap(err, "failed to find 'gh' CLI via 'mise which gh'")
		}
		if path := strings.TrimSpace(string(out)); path != "" {
			return path, nil
		}
	}

	path, err := ts.ex.LookPath("gh")
	if err != nil || path == "" {
		return "", errors.New("failed to find 'gh' CLI")
	}
	return path, nil
}

var (
	errTokenNotFound   = errors.New("failed to find github token")
	errEnvTokenNotRead = errors.New("failed to read token from env vars")
	errHostNotFound    = errors.New("failed to find host")
	errExpectedMap     = errors.New("expected map[string]interface{}")
	errExpectedString  = errors.New("expected string for oauth_token")
)
