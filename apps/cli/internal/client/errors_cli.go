package client

import (
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	ExitOK          = 0
	ExitError       = 1
	ExitNotFound    = 2
	ExitTimeout     = 3
	ExitUnreachable = 4
)

type APIRequestError struct {
	Status  int
	Code    string
	Message string
	Details any
}

func (e *APIRequestError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

type UnreachableError struct {
	Message string
}

func (e *UnreachableError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func ExitCodeForError(err error) int {
	if err == nil {
		return ExitOK
	}
	var apiErr *APIRequestError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case "SELECTOR_NOT_FOUND", "REF_NOT_FOUND", "ELEMENT_NOT_FOUND":
			return ExitNotFound
		case "WAIT_TIMEOUT":
			return ExitTimeout
		case "UNAUTHORIZED", "FORBIDDEN":
			return ExitUnreachable
		}
		if apiErr.Status == 408 || apiErr.Status == 504 {
			return ExitTimeout
		}
		if apiErr.Status == 401 || apiErr.Status == 403 {
			return ExitUnreachable
		}
		return ExitError
	}
	var unreachable *UnreachableError
	if errors.As(err, &unreachable) {
		return ExitUnreachable
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "cannot reach mote daemon") || strings.Contains(lower, "no hosts configured") {
		return ExitUnreachable
	}
	return ExitError
}

func FailError(w io.Writer, err error) int {
	if err == nil {
		err = fmt.Errorf("unknown error")
	}
	fmt.Fprintf(w, "Error: %v\n", err)
	return ExitCodeForError(err)
}
