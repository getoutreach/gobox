// Copyright 2022 Outreach Corporation. All Rights Reserved.

// Description: This file contains config related helpers for
// CLIs and pkg/config.

package cli

import (
	"fmt"
	"os"
	"strconv"

	"github.com/getoutreach/gobox/pkg/cfg"
	"github.com/getoutreach/gobox/pkg/cli/logfile"
	"github.com/getoutreach/gobox/pkg/trace"
	"github.com/pkg/errors"
	"github.com/sirupsen/logrus"
	"go.yaml.in/yaml/v3"
)

// Config configures the CLI integration provided by gobox.
type Config struct {
	// Telemetry is the configuration for telemetry for the CLI
	Telemetry TelemetryConfig

	// Logger is the logger to use for logging
	Logger logrus.FieldLogger
}

// TelemetryConfig is the configuration for telemetry for the CLI.
type TelemetryConfig struct {
	// Disabled intentionally turns off all telemetry for the CLI, regardless of
	// UseDelibird, Otel, or a mounted trace.yaml.
	//
	// This framework normally overrides the mounted trace.yaml with a synthesized
	// config that always enables OpenTelemetry tracing. CLIs that should not emit
	// telemetry (for example, cron jobs built with stencil-golang) should set this
	// instead of relying on trace.yaml, since that file is otherwise ignored here
	// and setting `OpenTelemetry.Enabled: false` in it has no effect. Takes
	// priority over UseDelibird.
	Disabled bool

	// UseDelibird enables the delibird integration, which logs all output to a
	// file as frames (writes to the terminal) as well as records traces.
	//
	// These files will not be automatically uploaded, a daemon must be running on
	// the user's local machine to upload them. For Outreach, this is uploaded by the
	// orc 'delibird' daemon. For other users, these are kept locally.
	UseDelibird bool

	// Otel is the configuration for telemetry when delibird is not in use.
	Otel TelemetryOtelConfig
}

// useDelibird reports whether delibird-based telemetry should be used.
// Disabled always takes priority over UseDelibird.
func (t TelemetryConfig) useDelibird() bool {
	return !t.Disabled && t.UseDelibird
}

// TelemetryOtelConfig is the configuration for telemetry when delibird is not in use.
type TelemetryOtelConfig struct {
	// Debug enables debug logging for telemetry.
	Debug bool
}

// overrideConfigLoaders fakes certain parts of the config that usually get pulled
// in via mechanisms that don't make sense to use in CLIs.
func overrideConfigLoaders(conf *Config) {
	fallbackConfigReader := cfg.DefaultReader()
	cfg.SetDefaultReader(func(fileName string) ([]byte, error) {
		// try to use fake file first
		if fileName == "trace.yaml" {
			var traceConfig *trace.Config
			switch {
			case conf.Telemetry.Disabled:
				// Report every tracer as off so gobox never attempts to connect
				// anywhere, instead of hardcoding OpenTelemetry on below.
				traceConfig = &trace.Config{}
			case conf.Telemetry.useDelibird():
				portStr := os.Getenv(logfile.TracePortEnvironmentVariable)
				if portStr == "" {
					return nil, fmt.Errorf("%w, but %s not set", errDelibirdEnabled, logfile.TracePortEnvironmentVariable)
				}

				port, err := strconv.Atoi(portStr)
				if err != nil {
					return nil, errors.Wrap(err, "failed to parse trace port")
				}

				traceConfig = &trace.Config{
					LogFile: trace.LogFile{
						Enabled: true,
						Port:    port,
					},
				}
			default:
				traceConfig = &trace.Config{
					Enabled:       true,
					Debug:         conf.Telemetry.Otel.Debug,
					SamplePercent: 100,
				}
			}

			b, err := yaml.Marshal(&traceConfig)
			if err != nil {
				panic(err)
			}

			return b, nil
		}

		// otherwise fallback to default
		return fallbackConfigReader(fileName)
	})
}

var (
	errSecretNotFound  = errors.New("failed to find secret")
	errDelibirdEnabled = errors.New("delibird enabled")
)
