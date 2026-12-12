package main

import (
	"context"
	"strings"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

const checkTimeout = 5 * time.Second

func checkEngine(ctx context.Context, socket string) error {
	return checkEngineWithTimeout(ctx, socket, checkTimeout)
}

func checkEngineWithTimeout(ctx context.Context, socket string, timeout time.Duration) error {
	client := &engineproto.Client{
		Path:    socket,
		Timeout: timeout,
	}
	if _, err := client.List(ctx); err != nil {
		return singleLineError{err: err}
	}
	return nil
}

type singleLineError struct {
	err error
}

func (e singleLineError) Error() string {
	return strings.Join(strings.Fields(e.err.Error()), " ")
}

func (e singleLineError) Unwrap() error {
	return e.err
}
