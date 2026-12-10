// Copyright 2022 Outreach Corporation. All Rights Reserved.

// Description: This file is the bulk of the package

// Package aws contains helpers for working with AWS in CLIs
package aws

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/getoutreach/gobox/pkg/box"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"github.com/versent/saml2aws/v2/pkg/awsconfig"
)

// CredentialOptions configures what credentials are provided.
type CredentialOptions struct {
	// Log is a logger to be used for informational logging.
	// if not supplied no output aside from prompting will be displayed
	Log logrus.FieldLogger

	// Role to assume for the user
	Role string

	// Profile to use
	Profile string

	// FileName is the name of the file to use for storing
	// AWS credentials. Defaults to `~/.aws/credentials`.
	FileName string
}

// DefaultCredentialOptions uses the default role and profile
// for accessing AWS.
func DefaultCredentialOptions() *CredentialOptions {
	return DefaultCredentialOptionsWithLog(logrus.New())
}

// DefaultCredentialOptionsWithLog uses the default role and profile
// for accessing AWS.
func DefaultCredentialOptionsWithLog(log logrus.FieldLogger) *CredentialOptions {
	b, err := box.LoadBox()
	if err != nil {
		log.WithError(err).Error("Could not load box config")
		return nil
	}

	return &CredentialOptions{
		Role:    b.AWS.DefaultRole,
		Profile: b.AWS.DefaultProfile,
		Log:     log,
	}
}

// chooseRoleInteractively determines whether the credential tool
// needs to choose an IAM role interactively.
func (c *CredentialOptions) chooseRoleInteractively() bool {
	return c.Role == ""
}

// vRE is the regular expression used to determine the okta-aws-cli
// version being executed.
var vRE = regexp.MustCompile(`okta-aws-cli version (\d+)`)

type CredentialsOutput string

// Possible CredentialsOutput values.
const (
	// OutputCredentialProviderV1 is the value used to specify that the
	// CLI used needs to output credential provider compliant JSON, in
	// the forked version of okta-aws-cli v1.
	//nolint:gosec // Why: These aren't credentials.
	OutputCredentialProviderV1 CredentialsOutput = "credential-provider"

	// OutputCredentialProvider is the value used to specify that the
	// CLI used needs to output credential provider compliant JSON, in
	// okta-aws-cli v2 and later.
	OutputCredentialProvider CredentialsOutput = "process-credentials"
)

// AuthorizeCredentialsOptions are optional arguments for the
// AuthorizeCredentials function.
type AuthorizeCredentialsOptions struct {
	// If DryRun is true, do not run the command, just print out what
	// the command would be.
	DryRun bool
	// If Force is true, always overwrite the existing AWS credentials.
	Force bool
	// If MFA is not empty and the Output type is credential provider,
	// set the MFA type when the selected authorization tool supports it.
	MFA string
	// If Output is not empty, print the specified format to STDOUT
	// instead of writing to the AWS credentials file.
	Output CredentialsOutput

	// Debug is whether to enable debug logging.
	Debug bool

	// DebugAPICalls is whether to specifically enable debug logging
	// for API calls. This is not dependent on the Debug flag.
	DebugAPICalls bool
}

// assumedToRole takes an assumed-role arn and converts it to the
// arn of the role that was assumed.
func assumedToRole(assumedRole string) string {
	spl := strings.Split(assumedRole, "/")
	if len(spl) != 3 {
		return assumedRole
	}

	spl[0] = strings.Replace(strings.Replace(spl[0], "assumed-role", "role", 1), "sts", "iam", 1)
	return strings.Join(spl[:2], "/")
}

// needsRefresh determines if AWS authentication needs to be refreshed
// or setup.
func needsRefresh(copts *CredentialOptions) (needsNewCreds bool, reason string) {
	if creds, err := awsconfig.NewSharedCredentials(copts.Profile, copts.FileName).Load(); err == nil {
		// Check, via the principal_arn, if the creds match the role we want
		if creds.PrincipalARN != "" && assumedToRole(creds.PrincipalARN) != copts.Role {
			return true, "Refreshing AWS credentials due to existing credentials using a different role"
		}

		// If our have no expiration date, it's probably not set. So, attempt to refresh.
		if creds.Expires.IsZero() {
			return true, "No existing credentials"
		}

		// Attempt to refresh the aws credentials via the credential provider
		// if they can expire. If they can refresh within 10 minutes of
		// the expiration period or if they are expired.
		if time.Now().Add(10 * time.Minute).After(creds.Expires) {
			return true, "Credentials are expired"
		}
	} else {
		// Failed to load the config, so attempt to refresh
		return true, fmt.Sprintf("Credential file failed to load: %v", err)
	}

	// Default to creds being valid
	return false, ""
}

// AuthorizeCredentials generates AWS credentials and either writes them
// to the AWS credentials file, or outputs credential provider JSON to STDOUT.
func AuthorizeCredentials(ctx context.Context, copts *CredentialOptions, acopts *AuthorizeCredentialsOptions) error {
	needsNewCreds, reason := needsRefresh(copts)
	if needsNewCreds || acopts.Force { // Refresh the credentials
		b, err := box.LoadBox()
		if err != nil {
			return errors.Wrap(err, "could not load refresh credential config")
		}
		switch b.AWS.RefreshMethod {
		case "okta-aws-cli", "":
			if err := refreshCredsViaOktaAWSCLI(ctx, copts, acopts, b, reason); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w '%s'", errUnknownRefreshMethod, b.AWS.RefreshMethod)
		}
	}

	return nil
}

// EnsureValidCredentials ensures that the current AWS credentials are valid
// and if they can expire it is attempted to rotate them when they are expired
// via the CLI tool specified in the box configuration.
func EnsureValidCredentials(ctx context.Context, copts *CredentialOptions) error {
	if _, ok := os.LookupEnv("CI"); ok {
		return nil
	}

	if copts == nil {
		copts = DefaultCredentialOptions()
	}

	if os.Getenv("AWS_ACCESS_KEY_ID") != "" {
		copts.Log.Warnln("Skipping AWS credentials refresh check, AWS_ACCESS_KEY_ID is set")
		return nil
	}

	return AuthorizeCredentials(ctx, copts, &AuthorizeCredentialsOptions{})
}

// refreshCredsViaOktaAWSCLI refreshes the AWS credentials in the AWS
// credentials file via the okta-aws-cli CLI tool.
func refreshCredsViaOktaAWSCLI(
	ctx context.Context,
	copts *CredentialOptions,
	acopts *AuthorizeCredentialsOptions,
	b *box.Config,
	reason string,
) error {
	useCredentialProviderOutput := acopts.usesCredentialProviderOutput()
	cliExists := true
	if copts == nil {
		copts = DefaultCredentialOptions()
	}

	if !acopts.DryRun || useCredentialProviderOutput {
		if _, err := exec.LookPath("okta-aws-cli"); err != nil {
			if !acopts.DryRun {
				return errors.New("failed to find okta-aws-cli in PATH")
			}

			if copts.Log != nil {
				copts.Log.Warnln("Cannot find okta-aws-cli in PATH but in dry run mode")
			}
			cliExists = false
		}
	}

	if copts.Log != nil {
		copts.Log.WithField("reason", reason).Info("Obtaining AWS credentials via Okta")
	}

	if acopts.DryRun && !useCredentialProviderOutput {
		// The lookup above is skipped in this case, so check quietly to keep
		// dry run working when okta-aws-cli is not installed.
		_, lookErr := exec.LookPath("okta-aws-cli")
		cliExists = lookErr == nil
	}

	isCLIVersion1, err := isOktaAwsCliVersion1(ctx, cliExists)
	if err != nil {
		return errors.Wrap(err, "could not determine okta-aws-cli version")
	}

	args := oktaAWSCLIArgs(b, copts, acopts, isCLIVersion1, runtime.GOOS)

	if acopts.DryRun {
		copts.Log.Infof("Dry Run: okta-aws-cli %s", strings.Join(args, " "))
	} else {
		err := runOktaAwsCLI(ctx, args...)
		if err != nil {
			return errors.Wrap(err, "failed to refresh AWS credentials via okta-aws-cli")
		}
	}

	return nil
}

// usesCredentialProviderOutput returns true if the credentials are printed
// in the credential provider format, instead of written to the AWS
// credentials file.
func (a *AuthorizeCredentialsOptions) usesCredentialProviderOutput() bool {
	return a.Output == OutputCredentialProvider || a.Output == OutputCredentialProviderV1
}

// oktaAWSCLIArgs returns the okta-aws-cli arguments that refresh the AWS
// credentials. isCLIVersion1 is true if the installed okta-aws-cli is
// major version 1. goos is the operating system of the current process, as
// a runtime.GOOS value.
func oktaAWSCLIArgs(
	b *box.Config,
	copts *CredentialOptions,
	acopts *AuthorizeCredentialsOptions,
	isCLIVersion1 bool,
	goos string,
) []string {
	args := []string{
		"--open-browser",
		"--cache-access-token",
		"--profile",
		copts.Profile,
		"--org-domain",
		b.AWS.Okta.OrgDomain,
		"--oidc-client-id",
		b.AWS.Okta.OIDCClientID,
		"--aws-acct-fed-app-id",
		b.AWS.Okta.FederationAppID,
	}

	if b.AWS.Okta.SessionDuration > 0 {
		args = append(args, "--aws-session-duration", strconv.FormatUint(uint64(b.AWS.Okta.SessionDuration), 10))
	}

	if !copts.chooseRoleInteractively() {
		args = append(args, "--aws-iam-role", copts.Role)
	}

	if acopts.usesCredentialProviderOutput() {
		if !isCLIVersion1 {
			args = append(args, "--aws-iam-idp", b.AWS.DefaultIAMIdPARN)
		}
		args = append(args, "--format", string(credentialProviderFormat(isCLIVersion1)))
	} else {
		args = append(args, "--write-aws-credentials", "--expiry-aws-variables")
	}

	// Okta rejects the default user agent on Linux and Windows with an
	// "assurance requirements" error, so send the short one there. The flag
	// was added in okta-aws-cli 2.4.0. Skip it for v1.
	if !isCLIVersion1 && (goos == "linux" || goos == "windows") {
		args = append(args, "--short-user-agent")
	}

	if acopts.Debug {
		args = append(args, "--debug")
	}

	if acopts.DebugAPICalls {
		args = append(args, "--debug-api-calls")
	}

	return args
}

// oktaAwsCLICmd is a convenience function that creates an exec.Cmd
// instance for okta-aws-cli.
func oktaAwsCLICmd(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "okta-aws-cli", args...)
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd
}

// runOktaAwsCLI is a wrapper for running okta-aws-cli via exec.CommandContext,
// passing through stdin/stdout/stderr, and setting the appropriate
// environment variables.
func runOktaAwsCLI(ctx context.Context, args ...string) error {
	cmd := oktaAwsCLICmd(ctx, args...)
	cmd.Stdout = os.Stdout
	// Prefer using the CLI flags over the environment variables,
	// which are likely more up-to-date.
	oEnv := cmd.Environ()
	env := make([]string, 0, len(oEnv))
	for _, v := range oEnv {
		if !strings.HasPrefix(v, "OKTA_") {
			env = append(env, v)
		}
	}

	cmd.Env = env
	return cmd.Run()
}

// isOktaAwsCliVersion1 determines what major version of okta-aws-cli
// is installed. If the CLI is not installed and in dry run mode,
// return false (not v1).
func isOktaAwsCliVersion1(ctx context.Context, cliExists bool) (bool, error) {
	if !cliExists {
		// Assumes that we're in dry run mode
		return false, nil
	}

	cmd := oktaAwsCLICmd(ctx, "--version")
	output, err := cmd.Output()
	if err != nil {
		return false, errors.Wrap(err, "could not read version output")
	}

	return oktaAwsCliVersionOutputMatchesV1(output)
}

// oktaAwsCliVersionOutputMatchesV1 determines whether the
// `okta-aws-cli --version` output is for major version 1.
func oktaAwsCliVersionOutputMatchesV1(output []byte) (bool, error) {
	matches := vRE.FindSubmatch(output)
	if matches == nil {
		return false, errors.Errorf("unknown version format: '%s'", output)
	}

	if len(matches) < 2 {
		return false, errors.New("cannot find version in output")
	}

	majorVersion := matches[1]

	return string(majorVersion) == "1", nil
}

// credentialProviderFormat is the value of `--format` that corresponds
// to the credential provider format, depending on the okta-aws-cli
// major version.
func credentialProviderFormat(isCLIVersion1 bool) CredentialsOutput {
	if isCLIVersion1 {
		return OutputCredentialProviderV1
	}

	return OutputCredentialProvider
}

var errUnknownRefreshMethod = errors.New("unknown AWS refresh method")
