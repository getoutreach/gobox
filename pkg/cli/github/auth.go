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

	"github.com/getoutreach/gobox/pkg/cfg"
	"github.com/getoutreach/gobox/pkg/exec"
	"github.com/pkg/errors"
	"go.yaml.in/yaml/v3"
)

// githubKey is the standard host used for github.com
// in the gh config.
const githubKey = "github.com"

// authAccessor is a function that returns a github token if
// available via this method.
type authAccessor func() (cfg.SecretData, error)

// GetToken returns a github access token from the machine.
func GetToken() (cfg.SecretData, error) {
	return GetTokenWith(exec.NewRealExec())
}

// GetTokenWith is [GetToken] with the [exec.Exec] that finds and runs the
// mise and gh commands given. Tests pass a fake from package
// github.com/getoutreach/gobox/pkg/exec/execstub.
func GetTokenWith(ex exec.Exec) (cfg.SecretData, error) {
	gh := &ghCLI{ex: ex}
	accessors := []authAccessor{
		envToken,
		outreachDirToken,
		gh.authToken,

		// Deprecated: Use ghCLI.authToken in the future. Leaving to ensure that
		// potentially non standard formats of the gh config are still supported.
		gh.legacyToken,
	}

	errs := make([]error, 0)
	for _, accessor := range accessors {
		token, err := accessor()
		if err == nil {
			return token, nil
		}

		errs = append(errs, err)
	}

	return "", fmt.Errorf("%w: %v", errTokenNotFound, errs)
}

// outreachDirToken reads a token from the legacy ~/.outreach/github.token
// path.
func outreachDirToken() (cfg.SecretData, error) {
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
func envToken() (cfg.SecretData, error) {
	envVars := []string{"GITHUB_TOKEN", "OUTREACH_GITHUB_TOKEN"}
	for _, envVar := range envVars {
		if v := os.Getenv(envVar); v != "" {
			return cfg.SecretData(v), nil
		}
	}

	return "", fmt.Errorf("%w: %v", errEnvTokenNotRead, envVars)
}

// ghCLI runs the gh CLI with an [exec.Exec].
type ghCLI struct {
	// ex finds and runs the commands.
	ex exec.Exec

	// path is the path to gh, once it is found.
	path string
}

// authToken is a helper function to get the token from the gh CLI
// using the 'gh auth token' command.
func (g *ghCLI) authToken() (cfg.SecretData, error) {
	cmd, err := g.cmd("auth", "token")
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

// legacyToken gets a token from gh, or informs the user how to setup
// a github token via gh, or install gh if not found.
func (g *ghCLI) legacyToken() (cfg.SecretData, error) {
	// Mostly just for tests that fake the value
	if os.Getenv("GOBOX_SKIP_VALIDATE_AUTH") != "true" {
		cmd, err := g.cmd("auth", "status")
		if err != nil {
			return "", err
		}
		if _, err := cmd.CombinedOutput(); err != nil {
			cmd, err := g.cmd("auth", "login")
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

// cmd is a helper function to create a `exec.Cmd` for the `gh` CLI.
// If `mise` exists, it will grab the `gh` path from `mise which`.
func (g *ghCLI) cmd(args ...string) (*exec.Cmd, error) {
	if g.path == "" {
		path, err := g.find()
		if err != nil {
			return nil, err
		}
		g.path = path
	}
	return g.ex.CommandContext(context.Background(), g.path, args...), nil
}

// find returns the path to gh: the one from `mise which gh` if mise
// exists, or else the one on the PATH.
func (g *ghCLI) find() (string, error) {
	if misePath, err := g.ex.LookPath("mise"); err == nil && misePath != "" {
		out, err := g.ex.CommandContext(context.Background(), misePath, "which", "gh").CombinedOutput()
		if err != nil {
			return "", errors.Wrap(err, "failed to find 'gh' CLI via 'mise which gh'")
		}
		if path := strings.TrimSpace(string(out)); path != "" {
			return path, nil
		}
	}

	path, err := g.ex.LookPath("gh")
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
