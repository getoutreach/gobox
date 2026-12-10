package aws

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/getoutreach/gobox/pkg/box"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"gotest.tools/v3/assert"
	"gotest.tools/v3/assert/cmp"
)

func Test_assumedToRole(t *testing.T) {
	type args struct {
		assumedRole string
	}
	tests := []struct {
		name string
		args args
		want string
	}{
		{
			name: "should properly parse principal_arn",
			args: args{
				assumedRole: "arn:aws:sts::182192988802:assumed-role/okta_eng_readonly_role/jared.allard@outreach.io",
			},
			want: "arn:aws:iam::182192988802:role/okta_eng_readonly_role",
		},
		{
			name: "should ignore invalid input",
			args: args{
				assumedRole: "hello world",
			},
			want: "hello world",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := assumedToRole(tt.args.assumedRole); got != tt.want { //nolint:scopelint
				t.Errorf("assumedToRole() = %v, want %v", got, tt.want) //nolint:scopelint
			}
		})
	}
}

func Test_needsRefresh(t *testing.T) {
	type args struct {
		copts *CredentialOptions
	}
	tests := []struct {
		name                string
		args                args
		wantNeedsNewCreds   bool
		credentialsContents string
		wantReason          string
	}{
		{
			name: "should refresh when file doesn't exist",
			args: args{copts: &CredentialOptions{
				FileName: "i/do/not/exist",
			}},
			wantNeedsNewCreds: true,
			wantReason:        "Credential file failed to load: open i/do/not/exist: no such file or directory",
		},
		{
			name:                "should refresh when file exists but is empty",
			credentialsContents: "[default]",
			wantNeedsNewCreds:   true,
			wantReason:          "No existing credentials",
		},
		{
			name: "should refresh when file has expired credentials",

			credentialsContents: `[default]
aws_access_key_id        = ACCESSKEY
aws_secret_access_key    = SECRETKEY
x_security_token_expires = 2006-01-02T15:04:05+07:00`,
			wantNeedsNewCreds: true,
			wantReason:        "Credentials are expired",
		},
		{
			name:                "should not refresh when credentials are still valid",
			credentialsContents: "[default]\nx_security_token_expires = " + time.Now().Add(20*time.Minute).Format(time.RFC3339),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.args.copts == nil {
				tt.args.copts = &CredentialOptions{}
			}
			tt.args.copts.Profile = "default"

			// Fake ~/.aws/credentials when specified
			if tt.credentialsContents != "" {
				tmpFile, err := os.CreateTemp("", "test-aws-credentials")
				assert.NilError(t, err, "failed to create temp file")
				defer tmpFile.Close()
				defer os.Remove(tmpFile.Name())

				_, err = tmpFile.WriteString(tt.credentialsContents)
				assert.NilError(t, err, "failed to write credentials contents to temp file")
				tt.args.copts.FileName = tmpFile.Name()

				fmt.Printf("==== Wrote %s as aws credentials fake ====\n", tmpFile.Name())
				fmt.Println(tt.credentialsContents)
				fmt.Println("==== End ====")
			}

			gotNeedsNewCreds, gotReason := needsRefresh(tt.args.copts)
			if gotNeedsNewCreds != tt.wantNeedsNewCreds {
				t.Errorf("needsRefresh() gotNeedsNewCreds = %v, want %v", gotNeedsNewCreds, tt.wantNeedsNewCreds)
			}
			if gotReason != tt.wantReason {
				t.Errorf("needsRefresh() gotReason = %v, want %v", gotReason, tt.wantReason)
			}
		})
	}
}

func Test_oktaAWSCLIArgs(t *testing.T) {
	tests := []struct {
		name          string
		goos          string
		output        CredentialsOutput
		isCLIVersion1 bool
		want          []string
		notWant       []string
	}{
		{
			name: "write credentials",
			goos: "linux",
			want: []string{
				"--write-aws-credentials", "--expiry-aws-variables", "--short-user-agent",
				"--profile default", "--aws-iam-role arn:aws:iam::123456789012:role/test",
			},
			notWant: []string{"--format", "--aws-iam-idp"},
		},
		{
			name: "write credentials on windows",
			goos: "windows",
			want: []string{"--write-aws-credentials", "--short-user-agent"},
		},
		{
			name:    "write credentials on darwin",
			goos:    "darwin",
			want:    []string{"--write-aws-credentials"},
			notWant: []string{"--short-user-agent"},
		},
		{
			name:    "write credentials on freebsd",
			goos:    "freebsd",
			want:    []string{"--write-aws-credentials"},
			notWant: []string{"--short-user-agent"},
		},
		{
			name:          "write credentials with okta-aws-cli v1",
			goos:          "linux",
			isCLIVersion1: true,
			want:          []string{"--write-aws-credentials", "--expiry-aws-variables"},
			notWant:       []string{"--short-user-agent", "--format", "--aws-iam-idp"},
		},
		{
			name:   "credential provider",
			goos:   "linux",
			output: OutputCredentialProvider,
			want: []string{
				"--format process-credentials", "--short-user-agent",
				"--aws-iam-idp arn:aws:iam::123456789012:saml-provider/okta",
			},
			notWant: []string{"--write-aws-credentials", "--expiry-aws-variables"},
		},
		{
			name:    "credential provider on darwin",
			goos:    "darwin",
			output:  OutputCredentialProvider,
			want:    []string{"--format process-credentials"},
			notWant: []string{"--short-user-agent"},
		},
		{
			name:          "credential provider with okta-aws-cli v1",
			goos:          "linux",
			output:        OutputCredentialProviderV1,
			isCLIVersion1: true,
			want:          []string{"--format credential-provider"},
			notWant:       []string{"--short-user-agent", "--aws-iam-idp", "--write-aws-credentials"},
		},
	}

	b := &box.Config{AWS: box.AWSConfig{DefaultIAMIdPARN: "arn:aws:iam::123456789012:saml-provider/okta"}}
	copts := &CredentialOptions{Profile: "default", Role: "arn:aws:iam::123456789012:role/test"}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acopts := &AuthorizeCredentialsOptions{Output: tt.output}

			args := strings.Join(oktaAWSCLIArgs(b, copts, acopts, tt.isCLIVersion1, tt.goos), " ")
			for _, want := range tt.want {
				assert.Assert(t, cmp.Contains(args, want))
			}
			for _, notWant := range tt.notWant {
				assert.Assert(t, !strings.Contains(args, notWant), "unexpected %q in %q", notWant, args)
			}
		})
	}
}

func Test_refreshCredsViaOktaAWSCLI(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		log, hook := logtest.NewNullLogger()
		copts := DefaultCredentialOptions()
		copts.Log = log

		b := &box.Config{
			AWS: box.AWSConfig{
				Okta: box.OktaConfig{
					FederationAppID: "0oFedExample",
					OIDCClientID:    "0oExample",
					OrgDomain:       "example.okta.com",
				},
			},
		}

		acopts := &AuthorizeCredentialsOptions{
			DryRun: true,
		}

		err := refreshCredsViaOktaAWSCLI(t.Context(), copts, acopts, b, "")
		assert.NilError(t, err)
		assert.Equal(t, len(hook.Entries), 2)
		msg := hook.LastEntry().Message
		assert.Assert(t, strings.HasPrefix(msg, "Dry Run: okta-aws-cli"))
		assert.Assert(t, cmp.Contains(msg, "--aws-iam-role "))
		assert.Assert(t, cmp.Contains(msg, "--write-aws-credentials"))
		assert.Assert(t, cmp.Contains(msg, "--expiry-aws-variables"))
		assert.Assert(t, cmp.Contains(msg, "--org-domain example.okta.com"))
		assert.Assert(t, cmp.Contains(msg, "--oidc-client-id 0oExample"))
		assert.Assert(t, cmp.Contains(msg, "--aws-acct-fed-app-id 0oFedExample"))
		assert.Assert(t, !strings.Contains(msg, "--aws-session-duration"))
	})

	t.Run("session duration", func(t *testing.T) {
		log, hook := logtest.NewNullLogger()
		copts := DefaultCredentialOptions()
		copts.Log = log

		b := &box.Config{
			AWS: box.AWSConfig{
				Okta: box.OktaConfig{
					FederationAppID: "0oFedExample",
					OIDCClientID:    "0oExample",
					OrgDomain:       "example.okta.com",
					SessionDuration: 1234,
				},
			},
		}

		acopts := &AuthorizeCredentialsOptions{
			DryRun: true,
		}

		err := refreshCredsViaOktaAWSCLI(t.Context(), copts, acopts, b, "")
		assert.NilError(t, err)
		assert.Equal(t, len(hook.Entries), 2)
		msg := hook.LastEntry().Message
		assert.Assert(t, strings.HasPrefix(msg, "Dry Run: okta-aws-cli"))
		assert.Assert(t, cmp.Contains(msg, "--aws-session-duration 1234"))
	})

	t.Run("interactive role selection", func(t *testing.T) {
		log, hook := logtest.NewNullLogger()
		copts := DefaultCredentialOptions()
		copts.Role = ""
		copts.Log = log

		b := &box.Config{}

		acopts := &AuthorizeCredentialsOptions{
			DryRun: true,
		}

		err := refreshCredsViaOktaAWSCLI(t.Context(), copts, acopts, b, "")
		assert.NilError(t, err)
		assert.Equal(t, len(hook.Entries), 2)
		msg := hook.LastEntry().Message
		assert.Assert(t, strings.HasPrefix(msg, "Dry Run: okta-aws-cli"))
		assert.Assert(t, !strings.Contains(msg, "--aws-iam-role "))
	})

	t.Run("credential provider format", func(t *testing.T) {
		log, hook := logtest.NewNullLogger()
		copts := DefaultCredentialOptions()
		copts.Log = log

		b := &box.Config{
			AWS: box.AWSConfig{
				DefaultIAMIdPARN: "arn:aws:iam::123456789012:saml-provider/okta",
			},
		}

		acopts := &AuthorizeCredentialsOptions{
			DryRun: true,
			Output: OutputCredentialProvider,
		}

		err := refreshCredsViaOktaAWSCLI(t.Context(), copts, acopts, b, "")
		assert.NilError(t, err)
		expectedEntryCount := 2
		if os.Getenv("CI") != "" {
			// extra log for missing okta-aws-cli since it's not installed by CI
			expectedEntryCount = 3
		}
		assert.Equal(t, len(hook.Entries), expectedEntryCount)
		msg := hook.LastEntry().Message
		assert.Assert(t, strings.HasPrefix(msg, "Dry Run: okta-aws-cli"))
		assert.Assert(t, !strings.Contains(msg, "--write-aws-credentials"))
		assert.Assert(t, !strings.Contains(msg, "--expiry-aws-variables"))
		assert.Assert(t, cmp.Contains(msg, "--format process-credentials"))
		assert.Assert(t, cmp.Contains(msg, "--aws-iam-idp arn:aws:iam::123456789012:saml-provider/okta"))
	})

	t.Run("debug", func(t *testing.T) {
		log, hook := logtest.NewNullLogger()
		copts := DefaultCredentialOptions()
		copts.Role = ""
		copts.Log = log

		b := &box.Config{}

		acopts := &AuthorizeCredentialsOptions{
			Debug:  true,
			DryRun: true,
		}

		err := refreshCredsViaOktaAWSCLI(t.Context(), copts, acopts, b, "")
		assert.NilError(t, err)
		assert.Equal(t, len(hook.Entries), 2)
		msg := hook.LastEntry().Message
		assert.Assert(t, strings.HasPrefix(msg, "Dry Run: okta-aws-cli"))
		assert.Assert(t, strings.Contains(msg, "--debug"))
		assert.Assert(t, !strings.Contains(msg, "--debug-api-calls"))
	})

	t.Run("debug API calls", func(t *testing.T) {
		log, hook := logtest.NewNullLogger()
		copts := DefaultCredentialOptions()
		copts.Role = ""
		copts.Log = log

		b := &box.Config{}

		acopts := &AuthorizeCredentialsOptions{
			DebugAPICalls: true,
			DryRun:        true,
		}

		err := refreshCredsViaOktaAWSCLI(t.Context(), copts, acopts, b, "")
		assert.NilError(t, err)
		assert.Equal(t, len(hook.Entries), 2)
		msg := hook.LastEntry().Message
		assert.Assert(t, strings.HasPrefix(msg, "Dry Run: okta-aws-cli"))
		assert.Assert(t, strings.Contains(msg, "--debug-api-calls"))
	})
}

func Test_oktaAwsCliVersionOutputMatchesV1(t *testing.T) {
	isV1, err := oktaAwsCliVersionOutputMatchesV1([]byte("\nokta-aws-cli version 1.2.1\n"))
	assert.NilError(t, err)
	assert.Assert(t, isV1)
}

func Test_oktaAwsCliVersionOutputDoesntMatchV2Beta(t *testing.T) {
	isV1, err := oktaAwsCliVersionOutputMatchesV1([]byte("\nokta-aws-cli version 2.0.0-beta.5\n"))
	assert.NilError(t, err)
	assert.Assert(t, !isV1)
}

func Test_oktaAwsCliVersionOutputDoesntMatchV10(t *testing.T) {
	isV1, err := oktaAwsCliVersionOutputMatchesV1([]byte("\nokta-aws-cli version 10.2.3\n"))
	assert.NilError(t, err)
	assert.Assert(t, !isV1)
}

func Test_oktaAwsCliVersionOutputErrorsWithUnknownOutput(t *testing.T) {
	_, err := oktaAwsCliVersionOutputMatchesV1([]byte("\nError: unknown flag: --version\n"))
	assert.ErrorContains(t, err, "unknown version format")
}

func Test_credentialProviderFormat(t *testing.T) {
	assert.Equal(t, credentialProviderFormat(true), OutputCredentialProviderV1)
	assert.Equal(t, credentialProviderFormat(false), OutputCredentialProvider)
}
