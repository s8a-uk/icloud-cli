package apperr

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Exit codes form part of the public CLI contract.
const (
	ExitOK          = 0
	ExitInternal    = 1
	ExitUsage       = 2
	ExitNotFound    = 3
	ExitAuth        = 4
	ExitRejected    = 5
	ExitRateLimited = 6
	ExitNetwork     = 7
	ExitServer      = 8
	ExitIntegrity   = 9
	ExitInterrupted = 130
)

// Error is a structured CLI error with a stable code and exit status.
type Error struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	HTTPStatus int    `json:"http_status,omitempty"`
	Retryable  bool   `json:"retryable"`
	Hint       string `json:"hint,omitempty"`
	ExitCode   int    `json:"-"`
	Err        error  `json:"-"`
}

func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Envelope wraps an Error for JSON stderr output.
type Envelope struct {
	Error *Error `json:"error"`
}

// MarshalJSONLine returns a single-line JSON error envelope.
func (e *Error) MarshalJSONLine() string {
	b, err := json.Marshal(Envelope{Error: e})
	if err != nil {
		return fmt.Sprintf(`{"error":{"code":%q,"message":%q,"retryable":false}}`, e.Code, e.Message)
	}
	return string(b)
}

// As extracts an *Error from err, wrapping unknown errors as internal errors.
func As(err error) *Error {
	if err == nil {
		return nil
	}
	var ae *Error
	if errors.As(err, &ae) {
		return ae
	}
	return Internal(err)
}

func Usage(code, msg string) *Error {
	return &Error{Code: code, Message: msg, ExitCode: ExitUsage}
}

func NotFound(code, msg string) *Error {
	return &Error{Code: code, Message: msg, ExitCode: ExitNotFound}
}

func Auth(code, msg string, httpStatus int) *Error {
	return &Error{Code: code, Message: msg, HTTPStatus: httpStatus, ExitCode: ExitAuth}
}

func Rejected(code, msg string, httpStatus int) *Error {
	return &Error{Code: code, Message: msg, HTTPStatus: httpStatus, ExitCode: ExitRejected}
}

func RateLimited(msg string, httpStatus int) *Error {
	return &Error{Code: "rate_limited", Message: msg, HTTPStatus: httpStatus, Retryable: true, ExitCode: ExitRateLimited}
}

func Network(msg string, err error) *Error {
	return &Error{Code: "network_error", Message: msg, Retryable: true, ExitCode: ExitNetwork, Err: err}
}

func Server(msg string, httpStatus int) *Error {
	return &Error{Code: "server_error", Message: msg, HTTPStatus: httpStatus, Retryable: true, ExitCode: ExitServer}
}

func Integrity(code, msg string, err error) *Error {
	return &Error{Code: code, Message: msg, ExitCode: ExitIntegrity, Err: err}
}

func Internal(err error) *Error {
	msg := "internal error"
	if err != nil {
		msg = err.Error()
	}
	return &Error{Code: "internal_error", Message: msg, ExitCode: ExitInternal, Err: err}
}

func (e *Error) WithHint(hint string) *Error {
	cp := *e
	cp.Hint = hint
	return &cp
}
