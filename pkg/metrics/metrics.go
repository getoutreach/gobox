// Copyright 2022 Outreach Corporation. All Rights Reserved.

// Description: Implements the outreach metrics API

// Package metrics implements the outreach metrics API
//
// This consists of the Count and Latency functions
package metrics

import (
	"github.com/getoutreach/gobox/pkg/orerr"
	"github.com/getoutreach/gobox/pkg/statuscodes"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// CallKind is the type of call that was made. This is meant to differentiate
// between calls that are made to internal services vs calls that are made to
// 3rd party (external) services.
type CallKind string

const (
	// CallKindInternal is a call that was made to an internal service.
	// "internal" represents a service that is within the same organization.
	CallKindInternal CallKind = "internal"

	// CallKindExternal is a call that was made to an external service.
	// "external" represents a service that is outside of the organization, such
	// as a 3rd party service.
	CallKindExternal CallKind = "external"
)

type ReportLatencyOptions struct {
	// Kind is the type of call that was made
	Kind CallKind
}

type ReportLatencyOption func(*ReportLatencyOptions)

// WithExternalCall reports that this call was an external call.
func WithExternalCall() ReportLatencyOption {
	return func(opt *ReportLatencyOptions) {
		opt.Kind = CallKindExternal
	}
}

// WithCallKind sets the kind of call this was.
func WithCallKind(ck CallKind) ReportLatencyOption {
	return func(opt *ReportLatencyOptions) {
		opt.Kind = ck
	}
}

// latencyBuckets extends prometheus.DefBuckets: request latency spreads a bit past
// its 10s ceiling often enough that requests past it collapse into one +Inf bucket
// and read as an exact 10s P99.
var latencyBuckets = []float64{ //nolint:gochecknoglobals // Why: shared by all latency histograms below
	.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 15, 20, 30, 45, 60, // same as prometheus.DefBuckets, plus tail buckets
}

// callLatencyLabels returns the label names shared by all latency histograms below.
func callLatencyLabels() []string {
	return []string{"target", "call", "statuscode", "statuscategory", "kind"}
}

// httpCallLatency registers the http_request_handled metric for reporting latency of
// HTTP requests, in seconds.
var httpCallLatency = promauto.NewHistogramVec( //nolint:gochecknoglobals // Why: cleaner to use everywhere
	prometheus.HistogramOpts{
		Name:    "http_request_handled",
		Help:    "The latency of the HTTP request, in seconds",
		Buckets: latencyBuckets,
	},
	callLatencyLabels(),
)

// ReportHTTPLatency reports the http_request_handled metric for a request.
func ReportHTTPLatency(appName, callName string, latencySeconds float64, err error, options ...ReportLatencyOption) {
	opt := &ReportLatencyOptions{
		Kind: CallKindInternal, // Default to Internal, can be overridden with passed in options.
	}

	for _, f := range options {
		f(opt)
	}

	statusCode := statuscodes.OK
	if err != nil {
		// If it's not a StatusCodeWrapper, it will come back with UnknownError, which is fine.
		statusCode = orerr.ExtractErrorStatusCode(err)
	}

	httpCallLatency.WithLabelValues(appName, callName, statusCode.String(),
		statusCode.Category().String(), string(opt.Kind)).Observe(latencySeconds)
}

// grpcCallLatency registers the grpc_request_handled metric for reporting latency of
// gRPC requests, in seconds.
var grpcCallLatency = promauto.NewHistogramVec( //nolint:gochecknoglobals // Why: cleaner to use everywhere
	prometheus.HistogramOpts{
		Name:    "grpc_request_handled",
		Help:    "The latency of the gRPC request, in seconds",
		Buckets: latencyBuckets,
	},
	callLatencyLabels(),
)

// ReportGRPCLatency reports the grpc_request_handled metric for a request.
func ReportGRPCLatency(appName, callName string, latencySeconds float64, err error, options ...ReportLatencyOption) {
	opt := &ReportLatencyOptions{
		Kind: CallKindInternal, // Default to Internal, can be overridden with passed in options.
	}

	for _, f := range options {
		f(opt)
	}

	statusCode := statuscodes.OK
	if err != nil {
		// If it's not a StatusCodeWrapper, it will come back with UnknownError, which is fine.
		statusCode = orerr.ExtractErrorStatusCode(err)
	}

	grpcCallLatency.WithLabelValues(appName, callName, statusCode.String(),
		statusCode.Category().String(), string(opt.Kind)).Observe(latencySeconds)
}

// outboundCallLatency registers the outbound_call_seconds metric for reporting latency
// of outbound requests, in seconds.
var outboundCallLatency = promauto.NewHistogramVec( //nolint:gochecknoglobals // Why: cleaner to use everywhre
	prometheus.HistogramOpts{
		Name:    "outbound_call_seconds",
		Help:    "The latency of the outbound request, in seconds",
		Buckets: latencyBuckets,
	},
	callLatencyLabels(),
)

// ReportOutboundLatency reports the outbound_call_seconds metric for a request.
func ReportOutboundLatency(appName, callName string, latencySeconds float64, err error, options ...ReportLatencyOption) {
	opt := &ReportLatencyOptions{
		Kind: CallKindInternal, // Default to Internal, can be overridden with passed in options.
	}

	for _, f := range options {
		f(opt)
	}

	statusCode := statuscodes.OK
	if err != nil {
		// If it's not a StatusCodeWrapper, it will come back with UnknownError, which is fine.
		statusCode = orerr.ExtractErrorStatusCode(err)
	}

	outboundCallLatency.WithLabelValues(appName, callName, statusCode.String(),
		statusCode.Category().String(), string(opt.Kind)).Observe(latencySeconds)
}
