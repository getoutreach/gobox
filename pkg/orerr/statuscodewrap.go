// Copyright 2022 Outreach Corporation. All Rights Reserved.

// Description: Implements custom error for StatusCodeWrapper

package orerr

import (
	"errors"

	"github.com/getoutreach/gobox/pkg/statuscodes"
)

type StatusCodeWrapper struct { //nolint:errname // Why: renaming an exported type breaks public API
	wrappedErr error
	code       statuscodes.StatusCode
}

func (w *StatusCodeWrapper) Error() string {
	return "StatusCode: " + w.code.String() + ", Wrapped: " + w.wrappedErr.Error()
}

func (w *StatusCodeWrapper) StatusCode() statuscodes.StatusCode {
	return w.code
}

func (w *StatusCodeWrapper) StatusCategory() statuscodes.StatusCategory {
	return w.code.Category()
}

func (w *StatusCodeWrapper) Unwrap() error {
	return w.wrappedErr
}

// Is implements the `errors.Is` interface to check whether an error is wrapped by `StatusCodeWrapper`.
func (w *StatusCodeWrapper) Is(target error) bool {
	_, ok := target.(*StatusCodeWrapper)
	return ok
}

func NewErrorStatus(errToWrap error, errCode statuscodes.StatusCode) error {
	return &StatusCodeWrapper{wrappedErr: errToWrap, code: errCode}
}

func IsErrorStatusCode(err error, code statuscodes.StatusCode) bool {
	if scw, ok := errors.AsType[*StatusCodeWrapper](err); ok {
		return scw.code == code
	}
	return false
}

func IsErrorStatusCategory(err error, category statuscodes.StatusCategory) bool {
	if scw, ok := errors.AsType[*StatusCodeWrapper](err); ok {
		return scw.StatusCategory() == category
	}
	return false
}

func ExtractErrorStatusCode(err error) statuscodes.StatusCode {
	if scw, ok := errors.AsType[*StatusCodeWrapper](err); ok {
		return scw.StatusCode()
	}
	return statuscodes.InternalServerError
}

func ExtractErrorStatusCategory(err error) statuscodes.StatusCategory {
	if scw, ok := errors.AsType[*StatusCodeWrapper](err); ok {
		return scw.StatusCategory()
	}
	return statuscodes.CategoryServerError
}
