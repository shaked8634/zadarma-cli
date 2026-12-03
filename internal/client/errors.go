package client

import "fmt"

type ErrorKind string

const (
	ErrorUsage     ErrorKind = "usage"
	ErrorRuntime   ErrorKind = "runtime"
	ErrorProvider  ErrorKind = "provider"
	ErrorRateLimit ErrorKind = "rate_limit"
)

// SourceError carries the failure source across command boundaries without parsing messages.
type SourceError struct {
	Kind ErrorKind
	Err  error
}

func (e *SourceError) Error() string { return e.Err.Error() }
func (e *SourceError) Unwrap() error { return e.Err }

func WrapError(kind ErrorKind, err error) error {
	if err == nil {
		return nil
	}
	return &SourceError{Kind: kind, Err: err}
}

func ProviderErrorf(format string, args ...any) error {
	return WrapError(ErrorProvider, fmt.Errorf(format, args...))
}
